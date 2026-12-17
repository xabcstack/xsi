package handler

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/repo"

	"github.com/gorilla/websocket"
)

func TestLiveDurationSnapshotsAndInitializationCredit(t *testing.T) {
	for _, initial := range []float64{0, 15} {
		t.Run(fmt.Sprint(initial), func(t *testing.T) {
			s := &wsSession{proxy: &ProxyHandler{usageChan: make(chan Usage, 20)}, user: &models.User{ID: 2, OID: 1, Rates: 2, Factor: 3}, quota: &requestQuotaState{}, proxyStartTime: time.Now()}
			meter := newLiveUsageMeter(s, realtimeCallBinding{XModel: liveModel, YModel: liveModel}, 0)
			if err := meter.recordSeconds(initial); err != nil {
				t.Fatal(err)
			}
			for _, seconds := range []float64{0, 0.5, 12, 12, 10, 60.25, 90} {
				if err := meter.recordSeconds(seconds); err != nil {
					t.Fatal(err)
				}
			}
			if err := meter.observe("session.closed", []byte(`{"type":"session.closed","usage":{"seconds":90}}`)); err != nil {
				t.Fatal(err)
			}
			_ = meter.recordSeconds(120) // Frames arriving after finalization cannot bill again.
			model := AudioModel{Unit: "per_minute", Input: 0.05, Rates: 4, Call: 0.02}
			var total repo.UserStats
			var seconds, cost float64
			for len(s.proxy.usageChan) > 0 {
				u := <-s.proxy.usageChan
				seconds += u.PromptDetails["duration_seconds"]
				charge := calculateAudioCreditUsed(&u, model)
				cost += charge
				repo.ApplyUsageUpdate(&total, buildRequestUsageUpdate(&u, u.YModel, charge))
			}
			if seconds != 90 || math.Abs(cost-2.28) > 1e-9 || total.Requests != 1 || total.ModelUsage[liveModel].PromptDetails["duration_seconds"] != 90 {
				t.Fatalf("duration ledger: seconds=%v cost=%v stats=%+v", seconds, cost, total)
			}
		})
	}
}

func TestLiveDurationAcrossMidnightRetainsUsageWithoutSecondCallFee(t *testing.T) {
	usage := Usage{Date: "2026-09-12", continuationDate: "2026-09-11", Continuation: true, User: &models.User{ID: 1, Rates: 1, Factor: 1}, PromptDetails: map[string]float64{"duration_seconds": 60}}
	charge := calculateAudioCreditUsed(&usage, AudioModel{Input: 0.05, Rates: 1, Call: 5})
	update := buildRequestUsageUpdate(&usage, liveModel, charge)
	if update.Requests != 1 || charge != 0.05 {
		t.Fatalf("new day's voice stats or fee: %+v", update)
	}
}

func TestLivePricingCatalogPreservesDurationUnitAndMultipliers(t *testing.T) {
	model := AudioModel{Unit: "per_minute", Input: 0.05, Rates: 2}
	records := appendAudioPricingRecords(nil, nil, map[string]AudioModel{"voice": model}, 3, 4, 12)
	if len(records) != 1 || records[0].Unit != "per_minute" || math.Abs(records[0].Final["Input"].(float64)-1.2) > 1e-9 {
		t.Fatalf("duration catalog: %+v", records)
	}
}

func TestLiveSidebandBindingExpiryAndKeyRotation(t *testing.T) {
	env, user, key, _ := newLiveTestGateway(t, "https://api.openai.com")
	s := &wsSession{proxy: env.p, user: user}
	binding, err := s.bindLiveSession(realtimeCallBinding{UserID: user.ID, OwnerID: user.OID, XModel: liveModel, YModel: liveModel}, "live_opaque_prefix", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveLiveBinding(binding); err == nil {
		t.Fatal("binding overwrite accepted")
	}
	loaded, err := loadLiveBinding(binding.UpstreamCallID, user)
	if err != nil || !reflect.DeepEqual(loaded, binding) {
		t.Fatalf("binding: %+v %v", loaded, err)
	}
	other := *user
	other.OID++
	if _, err := loadLiveBinding(binding.UpstreamCallID, &other); err == nil {
		t.Fatal("cross-owner binding accepted")
	}
	if env.p.pinnedRealtimeKey(user, user.SecretKey, binding) == nil {
		t.Fatal("original provider key not available")
	}
	if err := env.db.Model(&models.Key{}).Where("id = ?", key.ID).Update("secret_key", "rotated-project-key").Error; err != nil {
		t.Fatal(err)
	}
	if env.p.pinnedRealtimeKey(user, user.SecretKey, binding) != nil {
		t.Fatal("rotated credential reused")
	}
	env.mini.FastForward(66 * time.Minute)
	if _, err := loadLiveBinding(binding.UpstreamCallID, user); err == nil {
		t.Fatal("expired binding accepted")
	}
}

func TestLiveBackendUpdatesCannotBypassModelPermissions(t *testing.T) {
	env, user, key, _ := newLiveTestGateway(t, "https://api.openai.com")
	user.AllowModels = models.AllowSet{liveModel: {}, "backend-alias": {}}
	user.ModelMapper["backend-alias"] = "gpt-5.6-luna"
	s := &wsSession{proxy: env.p, user: user, quota: newRequestQuotaState(user), r: httptest.NewRequest(http.MethodGet, liveSessionsPath, nil)}
	rt := &openAILiveRuntime{session: s, key: key, attached: true}
	for _, body := range []string{
		`{"type":"session.update","session":{"delegation":{"responses":{"model":"gpt-5.6-sol"}}}}`,
		`{"type":"session.start","session":{"model":"` + liveModel + `"}}`,
		`{"type":"session.input_audio.append","audio":"AAAA"}`,
	} {
		if out, err := rt.onClientMessage(websocket.TextMessage, []byte(body)); err == nil || out.Forward != nil {
			t.Fatalf("forbidden sideband command accepted: %s", body)
		}
	}
	out, err := rt.onClientMessage(websocket.TextMessage, []byte(`{"type":"session.update","event_id":"change","session":{"delegation":{"responses":{"model":"backend-alias","max_output_tokens":128}}}}`))
	if err != nil || out.Forward == nil {
		t.Fatalf("allowed alias update: %v", err)
	}
	if gjson.GetBytes(out.Forward.Payload, "session.delegation.responses.model").String() != "gpt-5.6-luna" || gjson.GetBytes(out.Forward.Payload, "event_id").String() != "change" {
		t.Fatalf("wrong update: %s", out.Forward.Payload)
	}
	if !s.liveBackendAllowed(user, "gpt-5.6-luna", 1) {
		t.Fatal("resolved allowed alias was rejected")
	}
	if err := conf.OwnerConfigs.UpdateConfig(user.OID, "PRICING", `{"ChatPricing":{"`+liveModel+`":{"InputText":1,"Rates":1}}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.admitLiveStart(map[string]interface{}{"model": liveModel}); err == nil {
		t.Fatal("ambiguous voice token pricing accepted")
	}
}

func TestLiveRejectsRotatedSessionKey(t *testing.T) {
	env, user, key, _ := newLiveTestGateway(t, "http://127.0.0.1")
	s := &wsSession{proxy: env.p, user: cloneUserState(user), quota: newRequestQuotaState(user), r: httptest.NewRequest(http.MethodGet, liveSessionsPath, nil)}
	rt := &openAILiveRuntime{session: s, key: key, attached: true}
	body := []byte(`{"type":"session.update","session":{"delegation":{"responses":{"model":"gpt-5.6-luna"}}}}`)
	if out, err := rt.onClientMessage(websocket.TextMessage, body); err != nil || out.Forward == nil {
		t.Fatalf("delegation before rotation: %v", err)
	}
	rotateTestKeyKeepingSuffix(t, env.p, s.user.SecretKey)
	if out, err := rt.onClientMessage(websocket.TextMessage, body); err == nil || out.Forward != nil {
		t.Fatal("old credential changed the delegated model after rotation")
	}
	if _, err := s.admitLiveStart(map[string]any{"model": liveModel}); err == nil {
		t.Fatal("old credential started a Live session after rotation")
	}
}

func TestLiveDeletedAccountDuringSettlement(t *testing.T) {
	env, user, key, _ := newLiveTestGateway(t, "http://127.0.0.1")
	s := &wsSession{
		proxy: env.p, user: cloneUserState(user), quota: newRequestQuotaState(user),
		r: httptest.NewRequest(http.MethodGet, liveSessionsPath, nil), proxyStartTime: time.Now(),
	}
	binding, err := s.admitLiveStart(map[string]any{"model": liveModel})
	if err != nil {
		t.Fatal(err)
	}
	meter := newLiveUsageMeter(s, binding, key.ID)
	if rec := env.performDelete(t, testSecretKey("root"), user.ID); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}

	// Usage for audio accepted before deletion can still arrive while the
	// session checks permission to start another turn.
	var worker sync.WaitGroup
	worker.Go(func() { env.p.usageShardWorker(env.p.usageChan) })
	defer func() { close(env.p.usageChan); worker.Wait() }()
	for seconds := 1; seconds <= 3; seconds++ {
		if err := meter.recordSeconds(float64(seconds)); err != nil {
			t.Fatal(err)
		}
		if current := s.currentLiveUser(); current.Status || len(current.CreditBalance) != 0 {
			t.Fatal("deleted account retained its session status or balance")
		}
	}
	if _, err := s.admitLiveStart(map[string]any{"model": liveModel}); err == nil {
		t.Fatal("deleted account admitted to Live")
	}
	rt := &openAILiveRuntime{session: s, key: key, meter: meter}
	body := []byte(`{"type":"session.update","session":{"delegation":{"responses":{"model":"gpt-5.6-luna"}}}}`)
	if out, err := rt.onClientMessage(websocket.TextMessage, body); err == nil || out.Forward != nil {
		t.Fatal("deleted account changed its delegated model")
	}
}

// Live tests use liveModel rather than a literal name, so a model rename only
// touches liveModel and pricing.json; this test keeps those two in step.
func TestLiveModelIsPricedPerMinute(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	if audio, ok := pricing.AudioPricing[liveModel]; !ok || audio.Unit != "per_minute" {
		t.Fatalf("pricing.json AudioPricing has no per_minute entry for %s; rename liveModel and its AudioPricing entry together", liveModel)
	}
	if _, ok := pricing.ChatPricing[liveModel]; ok {
		t.Fatalf("pricing.json lists %s in ChatPricing; Live voice is billed from AudioPricing only", liveModel)
	}
}
