package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/models"
)

func newKeySleepTestOwner(t *testing.T, env *keyHandlerTestEnv, name string) *models.User {
	t.Helper()

	return env.createOwner(t, testUserSeed{
		name:          name,
		email:         name + "@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
}

func ownerEncryptionKey(t *testing.T, owner *models.User) string {
	t.Helper()

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, owner.SecretKey)
	if err != nil {
		t.Fatalf("failed to decrypt owner encryption key: %v", err)
	}
	return encryptionKey
}

func postKeySleepAction(t *testing.T, env *keyHandlerTestEnv, owner *models.User, keyID uint, action string, body string) map[string]interface{} {
	t.Helper()

	handler := KeysHandler(env.p)
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/x-keys/%d/%s", keyID, action), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	return payload
}

func TestManualSleepEndpointAllowsNoSleepSingleKey(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "manual-sleep-single")

	key, _, _ := mustCreateProviderKey(t, env, owner)
	key.NoSleep = true
	if err := env.p.key.Update(key); err != nil {
		t.Fatalf("failed to update key: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[key.Level]
	beforeLen := uint32(0)
	if rr != nil {
		beforeLen = atomic.LoadUint32(&rr.Length)
	}
	if rr == nil || beforeLen != 1 {
		t.Fatalf("expected one active key before manual sleep, got rr=%v len=%d", rr, beforeLen)
	}

	payload := postKeySleepAction(t, env, owner, key.ID, "sleep", "")
	keyPayload, ok := payload["Key"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected key payload, got %#v", payload["Key"])
	}

	if sleeping, ok := keyPayload["Sleeping"].(bool); !ok || !sleeping {
		t.Fatalf("expected sleeping=true, got %#v", keyPayload["Sleeping"])
	}
	if mode, ok := keyPayload["SleepMode"].(string); !ok || mode != keySleepModeManual {
		t.Fatalf("expected manual sleep mode, got %#v", keyPayload["SleepMode"])
	}
	if _, exists := keyPayload["SleepUntil"]; exists {
		t.Fatalf("did not expect SleepUntil in response, got %#v", keyPayload["SleepUntil"])
	}

	if !env.redis.Exists(redisKeyManualSleep(key.ID)) {
		t.Fatalf("expected manual sleep marker to exist")
	}
	if ttl := env.mini.TTL("XAI:" + redisKeyManualSleep(key.ID)); ttl < 32*time.Hour-time.Minute || ttl > 32*time.Hour {
		t.Fatalf("manual sleep TTL = %v, want about 32h", ttl)
	}

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 1 {
		t.Fatalf("expected one owner timer after manual sleep, got %d", len(timers))
	}

	ownerRR = env.p.ownerRoundRobins[owner.ID]
	if rr = ownerRR[key.Level]; rr != nil {
		if afterLen := atomic.LoadUint32(&rr.Length); afterLen > 0 {
			t.Fatalf("expected sleeping single key to be removed from round robin, got len=%d", afterLen)
		}
	}
}

func TestWakeEndpointCancelsManualSleepAndRestoresRoundRobin(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "wake-manual-key")

	key, _, _ := mustCreateProviderKey(t, env, owner)
	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	postKeySleepAction(t, env, owner, key.ID, "sleep", `{"Hours":24}`)
	payload := postKeySleepAction(t, env, owner, key.ID, "wake", `{}`)

	keyPayload, ok := payload["Key"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected key payload, got %#v", payload["Key"])
	}
	if sleeping, ok := keyPayload["Sleeping"].(bool); !ok || sleeping {
		t.Fatalf("expected sleeping=false after wake, got %#v", keyPayload["Sleeping"])
	}

	if env.redis.Exists(redisKeyManualSleep(key.ID)) {
		t.Fatalf("expected manual sleep marker to be cleared")
	}
	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 0 {
		t.Fatalf("expected no owner timers after wake, got %d", len(timers))
	}

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[key.Level]
	activeLen := uint32(0)
	if rr != nil {
		activeLen = atomic.LoadUint32(&rr.Length)
	}
	if rr == nil || activeLen != 1 {
		t.Fatalf("expected key restored to round robin after wake, got rr=%v len=%d", rr, activeLen)
	}
}

func TestWakeEndpointCancelsAutoSleepAndRestoresRoundRobin(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "wake-auto-key")

	key, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[key.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", key.Level)
	}

	runtimeKey, _, found := env.p.findRoundRobinKeyByID(rr, key.ID)
	if !found || runtimeKey == nil {
		t.Fatalf("expected runtime key %d in round robin", key.ID)
	}

	env.p.sleepKey(runtimeKey, owner)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 1 {
		t.Fatalf("expected one owner timer before wake, got %d", len(timers))
	}
	if got := atomic.LoadUint32(&rr.Length); got != 1 {
		t.Fatalf("expected round robin length 1 after auto sleep, got %d", got)
	}

	payload := postKeySleepAction(t, env, owner, key.ID, "wake", `{}`)
	keyPayload, ok := payload["Key"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected key payload, got %#v", payload["Key"])
	}
	if sleeping, ok := keyPayload["Sleeping"].(bool); !ok || sleeping {
		t.Fatalf("expected sleeping=false after wake, got %#v", keyPayload["Sleeping"])
	}

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 0 {
		t.Fatalf("expected no owner timers after wake, got %d", len(timers))
	}

	ownerRR = env.p.ownerRoundRobins[owner.ID]
	rr = ownerRR[key.Level]
	activeLen := uint32(0)
	if rr != nil {
		activeLen = atomic.LoadUint32(&rr.Length)
	}
	if rr == nil || activeLen != 2 {
		t.Fatalf("expected auto-sleep key restored to round robin, got rr=%v len=%d", rr, activeLen)
	}
	if restored, _, found := env.p.findRoundRobinKeyByID(rr, key.ID); !found || restored == nil {
		t.Fatalf("expected key %d restored to round robin", key.ID)
	}
}

func TestAutoSleepExpiryRestoresLatestKeyLevel(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "auto-sleep-level-change")

	sleepingKey, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	oldLevel := sleepingKey.Level
	newLevel := oldLevel + 1

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[oldLevel]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", oldLevel)
	}

	runtimeKey, _, found := env.p.findRoundRobinKeyByID(rr, sleepingKey.ID)
	if !found || runtimeKey == nil {
		t.Fatalf("expected runtime key %d in round robin", sleepingKey.ID)
	}

	env.p.sleepKey(runtimeKey, owner)

	sleepingKey.Level = newLevel
	if err := env.p.key.Update(sleepingKey); err != nil {
		t.Fatalf("failed to update sleeping key level: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	modeCode := env.p.local.Get(keySleepModeLocalKey(sleepingKey.ID))
	untilMs := env.p.local.Get(keySleepUntilLocalKey(sleepingKey.ID))
	token := env.p.local.Get(keySleepTokenLocalKey(sleepingKey.ID))
	env.p.handleKeySleepExpiry(sleepingKey.ID, owner.ID, modeCode, untilMs, token)

	ownerRR = env.p.ownerRoundRobins[owner.ID]
	if oldRR := ownerRR[oldLevel]; oldRR != nil {
		if _, _, found := env.p.findRoundRobinKeyByID(oldRR, sleepingKey.ID); found {
			t.Fatalf("did not expect key %d to be restored to old level %d", sleepingKey.ID, oldLevel)
		}
	}

	newRR := ownerRR[newLevel]
	if newRR == nil {
		t.Fatalf("expected round robin for new level %d", newLevel)
	}
	restored, _, found := env.p.findRoundRobinKeyByID(newRR, sleepingKey.ID)
	if !found || restored == nil {
		t.Fatalf("expected key %d to be restored to new level %d", sleepingKey.ID, newLevel)
	}
	if restored.Level != newLevel {
		t.Fatalf("expected restored key level %d, got %d", newLevel, restored.Level)
	}
}

func TestLoadKeysForOwnerRebuildsManualSleepFromRedisMarker(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "rebuild-manual-sleep")

	sleepingKey, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	until := time.Now().UTC().Add(2 * time.Hour)
	if err := env.redis.Set(redisKeyManualSleep(sleepingKey.ID), encodeKeySleepUntil(until), 2*time.Hour); err != nil {
		t.Fatalf("failed to seed manual sleep marker: %v", err)
	}

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 1 {
		t.Fatalf("expected one owner timer after reload, got %d", len(timers))
	}

	keys, err := env.p.key.GetKeysByOwner(owner.ID, encryptionKey)
	if err != nil {
		t.Fatalf("failed to fetch owner keys: %v", err)
	}
	env.p.fillKeySleepStatus(keys)

	var matched *models.Key
	for _, key := range keys {
		if key.ID == sleepingKey.ID {
			matched = key
			break
		}
	}
	if matched == nil {
		t.Fatalf("expected to find sleeping key %d", sleepingKey.ID)
	}
	if !matched.Sleeping {
		t.Fatalf("expected key %d to be sleeping after reload", matched.ID)
	}
	if matched.SleepMode != keySleepModeManual {
		t.Fatalf("expected manual sleep mode, got %q", matched.SleepMode)
	}

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[sleepingKey.Level]
	activeLen := uint32(0)
	if rr != nil {
		activeLen = atomic.LoadUint32(&rr.Length)
	}
	if rr == nil || activeLen != 1 {
		t.Fatalf("expected only the non-sleeping key to remain active, got rr=%v len=%d", rr, activeLen)
	}
}

func TestWakeAutoSleepingKeysForOwnerLevelRestoresOnlyAutoPeers(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "auto-wake-peers")

	autoKey, _, _ := mustCreateProviderKey(t, env, owner)
	manualKey, _, _ := mustCreateProviderKey(t, env, owner)
	activeKey, _, _ := mustCreateProviderKey(t, env, owner)

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	postKeySleepAction(t, env, owner, manualKey.ID, "sleep", `{"Hours":24}`)

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[autoKey.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", autoKey.Level)
	}
	runtimeAutoKey, _, found := env.p.findRoundRobinKeyByID(rr, autoKey.ID)
	if !found || runtimeAutoKey == nil {
		t.Fatalf("expected auto key %d in round robin before auto sleep", autoKey.ID)
	}

	env.p.sleepKey(runtimeAutoKey, owner)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 2 {
		t.Fatalf("expected manual and auto sleep timers before auto wake, got %d", len(timers))
	}
	if got := atomic.LoadUint32(&rr.Length); got != 1 {
		t.Fatalf("expected only active key to remain before auto wake, got %d", got)
	}

	woke := env.p.wakeAutoSleepingKeysForOwnerLevel(owner.ID, autoKey.Level, activeKey.ID)
	if woke != 1 {
		t.Fatalf("expected one auto-sleeping key to wake, got %d", woke)
	}

	timers := env.p.getOwnerKeyTimersSnapshot(owner.ID)
	if len(timers) != 1 {
		t.Fatalf("expected only manual sleep timer after auto wake, got %d", len(timers))
	}
	if _, ok := timers[manualKey.ID]; !ok {
		t.Fatalf("expected manual sleep timer for key %d to remain", manualKey.ID)
	}

	ownerRR = env.p.ownerRoundRobins[owner.ID]
	rr = ownerRR[autoKey.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d after auto wake", autoKey.Level)
	}
	if got := atomic.LoadUint32(&rr.Length); got != 2 {
		t.Fatalf("expected active and auto-woken keys in round robin, got %d", got)
	}
	if _, _, found := env.p.findRoundRobinKeyByID(rr, autoKey.ID); !found {
		t.Fatalf("expected auto key %d restored to round robin", autoKey.ID)
	}
	if _, _, found := env.p.findRoundRobinKeyByID(rr, manualKey.ID); found {
		t.Fatalf("did not expect manual key %d to be auto-woken", manualKey.ID)
	}
}

func TestWakeAutoSleepingKeysForOwnerLevelDoesNotWakeDifferentLevel(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "auto-wake-different-level")

	activeKey, _, _ := mustCreateProviderKey(t, env, owner)
	sleepingOtherLevel, _, _ := mustCreateProviderKey(t, env, owner)
	otherLevelPeer, _, _ := mustCreateProviderKey(t, env, owner)
	sleepingOtherLevel.Level = activeKey.Level + 1
	if err := env.p.key.Update(sleepingOtherLevel); err != nil {
		t.Fatalf("failed to update other level key: %v", err)
	}
	otherLevelPeer.Level = sleepingOtherLevel.Level
	if err := env.p.key.Update(otherLevelPeer); err != nil {
		t.Fatalf("failed to update other level peer: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	otherRR := env.p.ownerRoundRobins[owner.ID][sleepingOtherLevel.Level]
	if otherRR == nil {
		t.Fatalf("expected round robin for level %d", sleepingOtherLevel.Level)
	}
	runtimeOtherLevelKey, _, found := env.p.findRoundRobinKeyByID(otherRR, sleepingOtherLevel.ID)
	if !found || runtimeOtherLevelKey == nil {
		t.Fatalf("expected other-level key %d in round robin before sleep", sleepingOtherLevel.ID)
	}
	env.p.sleepKey(runtimeOtherLevelKey, owner)

	if got := env.p.wakeAutoSleepingKeysForOwnerLevel(owner.ID, activeKey.Level, activeKey.ID); got != 0 {
		t.Fatalf("expected no same-level auto keys to wake, got %d", got)
	}
	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 1 {
		t.Fatalf("expected other-level key to remain sleeping, got timers=%d", len(timers))
	}
}

func TestWakeAutoSleepingKeysForOwnerLevelUsesRefreshedSleepingKeyLevel(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "auto-wake-refreshed-level")

	sleepingKey, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	oldLevel := sleepingKey.Level
	newLevel := oldLevel + 1
	rr := env.p.ownerRoundRobins[owner.ID][oldLevel]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", oldLevel)
	}
	runtimeSleepingKey, _, found := env.p.findRoundRobinKeyByID(rr, sleepingKey.ID)
	if !found || runtimeSleepingKey == nil {
		t.Fatalf("expected sleeping key %d in round robin before sleep", sleepingKey.ID)
	}
	env.p.sleepKey(runtimeSleepingKey, owner)

	sleepingKey.Level = newLevel
	if err := env.p.key.Update(sleepingKey); err != nil {
		t.Fatalf("failed to update sleeping key level: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	if got := env.p.wakeAutoSleepingKeysForOwnerLevel(owner.ID, oldLevel, 0); got != 0 {
		t.Fatalf("did not expect old level %d to wake key after refresh, got %d", oldLevel, got)
	}
	if got := env.p.wakeAutoSleepingKeysForOwnerLevel(owner.ID, newLevel, 0); got != 1 {
		t.Fatalf("expected refreshed new level %d to wake key, got %d", newLevel, got)
	}

	newRR := env.p.ownerRoundRobins[owner.ID][newLevel]
	if newRR == nil {
		t.Fatalf("expected round robin for refreshed level %d", newLevel)
	}
	if restored, _, found := env.p.findRoundRobinKeyByID(newRR, sleepingKey.ID); !found || restored == nil || restored.Level != newLevel {
		t.Fatalf("expected key %d restored to refreshed level %d", sleepingKey.ID, newLevel)
	}
}

func TestModifyResponseWakesAutoSleepingPeerWhenOnlyActiveKeyFails(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "last-active-auto-wake")

	currentKey, _, _ := mustCreateProviderKey(t, env, owner)
	sleepingPeer, _, _ := mustCreateProviderKey(t, env, owner)

	oldStatusCodes := conf.StatusCodes
	conf.StatusCodes = []int{http.StatusServiceUnavailable}
	t.Cleanup(func() {
		conf.StatusCodes = oldStatusCodes
	})

	failingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "try later", http.StatusServiceUnavailable)
	}))
	defer failingUpstream.Close()

	var goodCalls int32
	goodUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&goodCalls, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok","choices":[]}`))
	}))
	defer goodUpstream.Close()

	if err := env.db.Model(&models.Key{}).Where("id = ?", currentKey.ID).Update("provider", failingUpstream.URL).Error; err != nil {
		t.Fatalf("failed to update current key provider: %v", err)
	}
	if err := env.db.Model(&models.Key{}).Where("id = ?", sleepingPeer.ID).Update("provider", goodUpstream.URL).Error; err != nil {
		t.Fatalf("failed to update sleeping peer provider: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}

	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[currentKey.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", currentKey.Level)
	}
	runtimeSleepingPeer, _, found := env.p.findRoundRobinKeyByID(rr, sleepingPeer.ID)
	if !found || runtimeSleepingPeer == nil {
		t.Fatalf("expected sleeping peer %d in round robin before sleep", sleepingPeer.ID)
	}
	env.p.sleepKey(runtimeSleepingPeer, owner)

	rr = env.p.ownerRoundRobins[owner.ID][currentKey.Level]
	currentRuntimeKey, currentIndex, found := env.p.findRoundRobinKeyByID(rr, currentKey.ID)
	if !found || currentRuntimeKey == nil {
		t.Fatalf("expected current key %d to remain active", currentKey.ID)
	}
	if got := atomic.LoadUint32(&rr.Length); got != 1 {
		t.Fatalf("expected current key to be the only active key before retry, got %d", got)
	}

	body := []byte(`{"model":"gpt-test","messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	data := &ContextData{
		Level:        currentKey.Level,
		Key:          currentRuntimeKey,
		User:         owner,
		UserKey:      owner.SecretKey,
		Index:        currentIndex,
		Length:       1,
		BodyBytes:    body,
		XModel:       "gpt-test",
		YModel:       "gpt-test",
		RequestN:     1,
		RequestURL:   "/v1/chat/completions",
		OriginalPath: "/v1/chat/completions",
	}
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))

	resp := &http.Response{
		StatusCode: http.StatusServiceUnavailable,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("try later")),
		Request:    req,
	}
	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected retry to succeed with auto-woken peer, got %d", resp.StatusCode)
	}
	if got := atomic.LoadInt32(&goodCalls); got != 1 {
		t.Fatalf("expected good upstream to be called once, got %d", got)
	}
	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 0 {
		t.Fatalf("expected auto sleep timer to be cleared after wake, got %d", len(timers))
	}
	rr = env.p.ownerRoundRobins[owner.ID][currentKey.Level]
	if got := atomic.LoadUint32(&rr.Length); got != 2 {
		t.Fatalf("expected current and woken peer in round robin after retry, got %d", got)
	}
}
