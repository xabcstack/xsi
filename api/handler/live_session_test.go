package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

func newLiveTestGateway(t *testing.T, upstream string) (*handlerTestEnv, *models.User, *models.Key, *httptest.Server) {
	t.Helper()
	env := newHandlerTestEnv(t)
	loadTestPricing(t)
	user := env.createUser(t, testUserSeed{
		name: "live-user", email: "live@example.com", oid: 1, pid: 1, dna: ".1.", level: 1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: time.Now().Add(time.Hour)}},
	})
	user.ModelMapper["voice-alias"] = liveModel
	user = env.cacheUser(user)
	key := &models.Key{ID: 7001, OID: 1, Level: 1, Status: true, Provider: upstream + "/v1", SecretKey: "project-live-test-key", Config: models.ConfigMap{"provider_type": "openai-live"}}
	if err := env.db.Create(key).Error; err != nil {
		t.Fatal(err)
	}
	key.StampStoredCredentialFingerprint()
	if _, err := getProviderURL(key); err != nil {
		t.Fatal(err)
	}
	rr, err := xload.NewRoundRobin(key)
	if err != nil {
		t.Fatal(err)
	}
	env.p.ownerRoundRobins[1] = map[int]*xload.RoundRobin[models.Key]{1: rr}
	transport := conf.Transport.Clone()
	env.p.proxyPool = NewProxyPool(transport)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestUser := snapshotUserState(env.p, user.ID, user)
		if r.Header.Get("X-Test-User") == "other" {
			requestUser.ID++
		}
		env.p.handleProxyResponse(w, r, user.SecretKey, "Authorization", requestUser, 1, time.Now(), newRequestQuotaState(requestUser))
	}))
	t.Cleanup(func() {
		gateway.Close()
		env.p.closeWebSocketSessions()
		env.p.wsSessionsWG.Wait()
		transport.CloseIdleConnections()
	})
	return env, user, key, gateway
}

func liveTestDial(t *testing.T, base, path string) *websocket.Conn {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(base, "http")+path, http.Header{"Authorization": {"Bearer client-key"}})
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("dial: %v: %s", err, body)
		}
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	t.Cleanup(func() { conn.Close() })
	return conn
}

func liveTestRead(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	_, body, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func liveTestWait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Live operation timed out")
	}
}

func liveTestUsages(t *testing.T, p *ProxyHandler) []Usage {
	t.Helper()
	done := make(chan struct{})
	go func() { p.wsSessionsWG.Wait(); close(done) }()
	liveTestWait(t, done)
	var usages []Usage
	for {
		select {
		case usage := <-p.usageChan:
			usages = append(usages, usage)
		default:
			return usages
		}
	}
}

func TestLivePrimaryWSRoutesFirstFrameAndMeters(t *testing.T) {
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != liveSessionsPath || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer project-live-test-key" {
			t.Errorf("wrong upstream routing: %s", r.URL)
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, first, err := conn.ReadMessage()
		if err != nil {
			t.Error(err)
			return
		}
		received <- first
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.started","session":{"id":"live_ws_1","model":"`+liveModel+`"}}`))
		_, audio, err := conn.ReadMessage()
		if err != nil || gjson.GetBytes(audio, "type").String() != "session.input_audio.append" {
			t.Errorf("audio frame: %s, %v", audio, err)
			return
		}
		for _, event := range []string{
			`{"type":"session.output_audio.delta","delta":"AAABAA=="}`,
			`{"type":"session.usage.updated","usage":{"seconds":12}}`,
			`{"type":"session.usage.updated","usage":{"seconds":20}}`,
			`{"type":"session.usage.updated","usage":{"seconds":20}}`,
			`{"type":"response.event","event":{"type":"response.completed","response":{"id":"resp_backend","model":"gpt-5.6-luna","usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":40}},"output":[{"type":"web_search_call"}]}}}`,
			`{"type":"response.event","event":{"type":"response.completed","response":{"id":"resp_backend","model":"gpt-5.6-luna","usage":{"input_tokens":100,"output_tokens":20}}}}`,
			`{"type":"session.closed","usage":{"seconds":30},"reason":"close_requested"}`,
		} {
			if err := conn.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
				t.Error(err)
				return
			}
		}
	}))
	t.Cleanup(upstream.Close)
	env, user, _, gateway := newLiveTestGateway(t, upstream.URL)
	conn := liveTestDial(t, gateway.URL, "/v1/v1/live/sessions")
	start := `{"type":"session.start","event_id":"start_1","session":{
		"model":"voice-alias","instructions":"say hello","speech_eagerness":"low",
		"audio":{"output":{"voice":"tanyang"}},
		"delegation":{"type":"responses","responses":{"model":"gpt-5.6-luna"}}
	}}`
	if err := conn.WriteMessage(websocket.TextMessage, []byte(start)); err != nil {
		t.Fatal(err)
	}
	if got := gjson.GetBytes(liveTestRead(t, conn), "type").String(); got != "session.started" {
		t.Fatalf("first event %q", got)
	}
	first := <-received
	if gjson.GetBytes(first, "session.model").String() != liveModel ||
		gjson.GetBytes(first, "session.speech_eagerness").String() != "low" ||
		gjson.GetBytes(first, "session.audio.output.voice").String() != "tanyang" ||
		gjson.GetBytes(first, "event_id").String() != "start_1" {
		t.Fatalf("wrong first frame: %s", first)
	}
	if _, err := loadLiveBinding("live_ws_1", user); err != nil {
		t.Fatal(err)
	}
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.input_audio.append","audio":"AAAAAA=="}`))
	var types []string
	for {
		kind := gjson.GetBytes(liveTestRead(t, conn), "type").String()
		types = append(types, kind)
		if kind == "session.closed" {
			break
		}
	}
	wantTypes := []string{"session.output_audio.delta", "session.usage.updated", "session.usage.updated", "session.usage.updated", "response.event", "response.event", "session.closed"}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Fatalf("events reordered or dropped: %v", types)
	}
	usages := liveTestUsages(t, env.p)
	var seconds, cost float64
	var voiceRequests, backend int
	for _, u := range usages {
		if u.YModel == liveModel {
			seconds += u.PromptDetails["duration_seconds"]
			cost += calculateAudioCreditUsed(&u, AudioModel{Input: 0.05, Rates: 1})
			voiceRequests += buildRequestUsageUpdate(&u, u.YModel, 0).Requests
		} else {
			backend++
			if u.YModel != "gpt-5.6-luna" || u.Prompt != 100 || u.Completion != 20 || u.QueryN != 1 || u.PromptDetails["cached_tokens"] != 40 {
				t.Fatalf("wrong backend usage: %+v", u)
			}
		}
	}
	if seconds != 30 || math.Abs(cost-0.025) > 1e-9 || voiceRequests != 1 || backend != 1 {
		t.Fatalf("accounting seconds=%v cost=%v voice requests=%v backend=%v", seconds, cost, voiceRequests, backend)
	}
}

func TestLiveWebRTCObserverAndPinnedSideband(t *testing.T) {
	for _, attach := range []bool{false, true} {
		t.Run(fmt.Sprint(attach), func(t *testing.T) {
			finish := make(chan struct{})
			var connections atomic.Int32
			observed := make(chan struct{})
			sideband := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer project-live-test-key" {
					t.Error("provider credential not pinned")
				}
				switch r.URL.Path {
				case liveSessionsPath:
					body, _ := io.ReadAll(r.Body)
					if gjson.GetBytes(body, "session.model").String() != liveModel || gjson.GetBytes(body, "transport.sdp").String() != "v=0 offer" {
						t.Errorf("wrong WebRTC request: %s", body)
					}
					for _, v := range gjson.GetBytes(body, "session.client.data_channel.allowed_client_events").Array() {
						if v.String() == "session.update" {
							t.Error("frontend can bypass model ACL")
						}
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusCreated)
					_, _ = io.WriteString(w, `{"session":{"id":"live_webrtc_1","model":"`+liveModel+`"},"transport":{"type":"webrtc","sdp":"v=0 answer"},"extra":"keep"}`)
				case liveSessionsPath + "/live_webrtc_1/attach":
					conn, err := upgrader.Upgrade(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					if connections.Add(1) == 1 {
						close(observed)
					} else {
						close(sideband)
					}
					<-finish
					for _, event := range []string{`{"type":"session.usage.updated","usage":{"seconds":10}}`, `{"type":"session.usage.updated","usage":{"seconds":20}}`, `{"type":"session.closed","usage":{"seconds":90}}`} {
						_ = conn.WriteMessage(websocket.TextMessage, []byte(event))
					}
				case liveSessionsPath + "/live_webrtc_1/hangup":
					w.WriteHeader(200)
				default:
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			env, _, key, gateway := newLiveTestGateway(t, upstream.URL)
			t.Cleanup(func() {
				select {
				case <-finish:
				default:
					close(finish)
				}
			})
			resp, err := http.Post(gateway.URL+liveSessionsPath, "application/json", strings.NewReader(`{"session":{"model":"`+liveModel+`"},"transport":{"type":"webrtc","sdp":"v=0 offer"}}`))
			if err != nil {
				close(finish)
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 201 || gjson.GetBytes(body, "transport.sdp").String() != "v=0 answer" || gjson.GetBytes(body, "extra").String() != "keep" {
				close(finish)
				t.Fatalf("WebRTC response %d: %s", resp.StatusCode, body)
			}
			liveTestWait(t, observed)
			// Cross-user access must fail before dialing an upstream.
			_, denied, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(gateway.URL, "http")+liveSessionsPath+"/live_webrtc_1/attach", http.Header{"X-Test-User": {"other"}})
			if err == nil || denied == nil || denied.StatusCode != 404 {
				close(finish)
				t.Fatal("cross-user sideband was not denied")
			}
			denied.Body.Close()
			var client *websocket.Conn
			if attach {
				other := *key
				other.ID++
				other.SecretKey = "other-project"
				if err := env.db.Create(&other).Error; err != nil {
					close(finish)
					t.Fatal(err)
				}
				other.StampStoredCredentialFingerprint()
				rr, _ := xload.NewRoundRobin(&other, key)
				env.p.ownerRoundRobins[1][1] = rr
				client = liveTestDial(t, gateway.URL, liveSessionsPath+"/live_webrtc_1/attach")
				liveTestWait(t, sideband)
			}
			close(finish)
			if client != nil {
				for {
					if gjson.GetBytes(liveTestRead(t, client), "type").String() == "session.closed" {
						break
					}
				}
			}
			usages := liveTestUsages(t, env.p)
			var seconds float64
			var requests int
			for _, u := range usages {
				seconds += u.PromptDetails["duration_seconds"]
				requests += buildRequestUsageUpdate(&u, u.YModel, 0).Requests
			}
			if seconds != 90 || requests != 1 {
				t.Fatalf("WebRTC counted %v seconds, %v requests: %+v", seconds, requests, usages)
			}
		})
	}
}

func TestLiveWebRTCObserverFailureHangsUp(t *testing.T) {
	var hangups atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case liveSessionsPath:
			_, _ = io.WriteString(w, `{"session":{"id":"live_failed"},"transport":{"type":"webrtc","sdp":"answer"}}`)
		case liveSessionsPath + "/live_failed/attach":
			http.Error(w, "cannot observe", http.StatusBadGateway)
		case liveSessionsPath + "/live_failed/hangup":
			hangups.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	env, _, _, gateway := newLiveTestGateway(t, upstream.URL)
	resp, err := http.Post(gateway.URL+liveSessionsPath, "application/json", strings.NewReader(`{"session":{"model":"`+liveModel+`"},"transport":{"type":"webrtc","sdp":"offer"}}`))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	usages := liveTestUsages(t, env.p)
	if resp.StatusCode != http.StatusBadGateway || hangups.Load() != 1 || len(usages) != 1 || usages[0].PromptDetails["duration_seconds"] != 15 {
		t.Fatalf("observer failure: status=%v hangups=%v usage=%+v", resp.StatusCode, hangups.Load(), usages)
	}
}

func TestLiveRejectsInvalidStartupWithoutUpstream(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); http.Error(w, "unexpected", 500) }))
	t.Cleanup(upstream.Close)
	_, user, _, gateway := newLiveTestGateway(t, upstream.URL)
	user.AllowModels = models.AllowSet{liveModel: {}}
	for _, body := range []string{
		`{"type":"session.update","session":{"model":"` + liveModel + `"}}`,
		`{"type":"session.start","session":{}}`,
		`{"type":"session.start","session":{"model":"gpt-realtime-1.5"}}`,
		`{"type":"session.start","session":{"model":"` + liveModel + `","delegation":{"type":"responses","responses":{"model":"gpt-5.6-luna"}}}}`,
	} {
		conn := liveTestDial(t, gateway.URL, liveSessionsPath)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(body))
		if event := gjson.GetBytes(liveTestRead(t, conn), "type").String(); event != "error" {
			t.Fatalf("startup accepted: %s", body)
		}
		conn.Close()
	}
	if calls.Load() != 0 {
		t.Fatalf("invalid startup contacted upstream %d times", calls.Load())
	}
}

func TestLiveRoutesAndFrontendPermissions(t *testing.T) {
	for path, want := range map[string]string{liveSessionsPath: "openai-live-ws", liveSessionsPath + "/live_test/attach": "openai-live-ws", "/v1/realtime": "openai-realtime-ws", "/v1/responses": "openai-responses-ws"} {
		if adapter := wsAdapterForPath(path); adapter == nil || adapter.Name() != want {
			t.Fatalf("adapter for %s: %v", path, adapter)
		}
	}
	for _, path := range []string{liveSessionsPath + "?model=" + liveModel, liveSessionsPath + "/a/b/attach", liveSessionsPath + "/../attach", liveSessionsPath + "/id/fork"} {
		if _, err := liveAttachID(httptest.NewRequest("GET", path, nil)); err == nil {
			t.Fatalf("accepted invalid Live route: %s", path)
		}
	}
	var config map[string]interface{}
	_ = json.Unmarshal([]byte(`{"client":{"data_channel":{"allowed_client_events":["session.update","session.close"],"allowed_server_events":[]}}}`), &config)
	if err := restrictLiveFrontend(config); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(config)
	if string(got) != `{"client":{"data_channel":{"allowed_client_events":["session.close"],"allowed_server_events":[]}}}` {
		t.Fatalf("permissions expanded or model update allowed: %s", got)
	}
}
