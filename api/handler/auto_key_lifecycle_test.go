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
	"xsi/models"

	"gorm.io/gorm"
)

func failRedisAfterNextKeyWrite(t *testing.T, env *keyHandlerTestEnv, operation string) *atomic.Bool {
	t.Helper()

	var injected atomic.Bool
	name := "test:fail-redis-after-key-" + operation + ":" + t.Name()
	hook := func(tx *gorm.DB) {
		if tx.Statement.Table == "keys" && injected.CompareAndSwap(false, true) {
			env.mini.SetError("LOADING injected after database commit")
		}
	}
	var register func() error
	var remove func() error
	switch operation {
	case "create":
		register = func() error { return env.db.Callback().Create().After("gorm:create").Register(name, hook) }
		remove = func() error { return env.db.Callback().Create().Remove(name) }
	case "update":
		register = func() error { return env.db.Callback().Update().After("gorm:update").Register(name, hook) }
		remove = func() error { return env.db.Callback().Update().Remove(name) }
	case "delete":
		register = func() error { return env.db.Callback().Delete().After("gorm:delete").Register(name, hook) }
		remove = func() error { return env.db.Callback().Delete().Remove(name) }
	default:
		t.Fatalf("unsupported database operation %q", operation)
	}
	err := register()
	if err != nil {
		t.Fatalf("register %s failure hook: %v", operation, err)
	}
	t.Cleanup(func() {
		env.mini.SetError("")
		_ = remove()
	})
	return &injected
}

// autoDeleteTestOwner aligns the test user with the level used by
// mustCreateProviderKey (level 2), so the normal retry selection path can be
// exercised without adding unrelated level/failover state to the test.
func autoDeleteTestOwner(t *testing.T, env *keyHandlerTestEnv, name string) *models.User {
	t.Helper()

	owner := newKeySleepTestOwner(t, env, name)
	owner.Level = 2
	owner.VirtualLevel = 2
	owner.AllowLevels = models.LevelSet{2: {}}
	env.cacheUser(owner)
	return owner
}

func setAutoKeyTestPolicy(t *testing.T, disableStatuses, deleteStatuses, noRetry map[int]bool, sleepStatuses []int) {
	t.Helper()

	oldAutoDisable := conf.AutoDisableKeyStatus
	oldAutoDelete := conf.AutoDeleteKeyStatus
	oldNoRetry := conf.NoRetryStatus
	oldStatusCodes := conf.StatusCodes
	conf.AutoDisableKeyStatus = disableStatuses
	conf.AutoDeleteKeyStatus = deleteStatuses
	conf.NoRetryStatus = noRetry
	conf.StatusCodes = sleepStatuses
	t.Cleanup(func() {
		conf.AutoDisableKeyStatus = oldAutoDisable
		conf.AutoDeleteKeyStatus = oldAutoDelete
		conf.NoRetryStatus = oldNoRetry
		conf.StatusCodes = oldStatusCodes
	})
}

func loadAutoDeleteTestKeys(t *testing.T, env *keyHandlerTestEnv, owner *models.User, keys ...*models.Key) {
	t.Helper()

	// mustCreateProviderKey intentionally exercises the encrypted provider-key
	// fixture.  Retry tests use ordinary HTTP test servers, so clear its Vertex
	// dynamic config while retaining the persisted/encrypted key setup.
	for _, key := range keys {
		if key == nil || key.ID == 0 {
			continue
		}
		if err := env.db.Model(&models.Key{}).Where("id = ?", key.ID).Update("config", models.ConfigMap{}).Error; err != nil {
			t.Fatalf("failed to clear key %d dynamic config: %v", key.ID, err)
		}
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}
	env.p.LoadKeysForOwner(owner.ID, ownerEncryptionKey(t, owner))
}

func autoDeleteRuntimeKey(t *testing.T, env *keyHandlerTestEnv, owner *models.User, keyID uint) (*models.Key, uint32, uint32) {
	t.Helper()

	env.p.ownerDataMu.RLock()
	rr := env.p.ownerRoundRobins[owner.ID][2]
	env.p.ownerDataMu.RUnlock()
	if rr == nil {
		t.Fatalf("expected owner level 2 round robin")
	}
	key, index, found := env.p.findRoundRobinKeyByID(rr, keyID)
	if !found || key == nil {
		t.Fatalf("expected runtime key %d in round robin", keyID)
	}
	return key, index, rr.Len()
}

func autoDeleteOwnerRoundRobinIDs(env *keyHandlerTestEnv, ownerID uint) []uint {
	env.p.ownerDataMu.RLock()
	defer env.p.ownerDataMu.RUnlock()

	rr := env.p.ownerRoundRobins[ownerID][2]
	if rr == nil {
		return nil
	}
	all := rr.GetAll()
	ids := make([]uint, 0, len(all))
	for _, key := range all {
		if key != nil {
			ids = append(ids, key.ID)
		}
	}
	return ids
}

func assertAutoDeletedKeyState(t *testing.T, env *keyHandlerTestEnv, ownerID, keyID uint) {
	t.Helper()

	if _, err := env.p.key.Get(keyID); err == nil {
		t.Fatalf("expected key %d to be deleted from sqlite", keyID)
	}
	if !conf.Redis.Exists(redisKeyDisabled(keyID)) {
		t.Fatalf("expected disabled marker for deleted key %d", keyID)
	}
	for _, id := range autoDeleteOwnerRoundRobinIDs(env, ownerID) {
		if id == keyID {
			t.Fatalf("deleted key %d remained in owner round robin", keyID)
		}
	}

	if conf.Redis.Exists(fmt.Sprintf("keys:%d", ownerID)) {
		t.Fatalf("deleted key %d retained the legacy Redis owner cache", keyID)
	}
}

func assertAutoDisabledKeyState(t *testing.T, env *keyHandlerTestEnv, ownerID, keyID uint) {
	t.Helper()

	key, err := env.p.key.Get(keyID)
	if err != nil {
		t.Fatalf("expected disabled key %d to remain in sqlite: %v", keyID, err)
	}
	if key.Status {
		t.Fatalf("expected key %d status=false after automatic disable", keyID)
	}
	if !conf.Redis.Exists(redisKeyDisabled(keyID)) {
		t.Fatalf("expected disabled marker for key %d", keyID)
	}
	for _, id := range autoDeleteOwnerRoundRobinIDs(env, ownerID) {
		if id == keyID {
			t.Fatalf("disabled key %d remained in owner round robin", keyID)
		}
	}

	env.p.timersMu.RLock()
	_, timerExists := env.p.timers["key"][keyID]
	env.p.timersMu.RUnlock()
	if timerExists {
		t.Fatalf("disabled key %d retained its sleep timer", keyID)
	}
	if conf.Redis.Exists(redisKeyManualSleep(keyID)) || conf.Redis.Exists(redisKeySleepWake(keyID)) {
		t.Fatalf("disabled key %d retained distributed sleep markers", keyID)
	}

	if conf.Redis.Exists(fmt.Sprintf("keys:%d", ownerID)) {
		t.Fatalf("disabled key %d retained the legacy Redis owner cache", keyID)
	}
}

func autoDeleteContainsID(ids []uint, keyID uint) bool {
	for _, id := range ids {
		if id == keyID {
			return true
		}
	}
	return false
}

func reenableAutoDisabledTestKey(t *testing.T, env *keyHandlerTestEnv, owner *models.User, keyID uint) {
	t.Helper()

	req := httptest.NewRequest(
		http.MethodPost,
		fmt.Sprintf("/x-keys/%d", keyID),
		strings.NewReader(`{"Status":true}`),
	)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	KeysHandler(env.p)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("failed to re-enable key %d: status=%d body=%s", keyID, rec.Code, rec.Body.String())
	}
}

func waitForAutoKeyTestCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", description)
}

func autoDeleteResponseRequest(owner *models.User, key *models.Key, body []byte) (*http.Request, *ContextData) {
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	data := &ContextData{
		Level:        key.Level,
		Key:          key,
		User:         owner,
		UserKey:      owner.SecretKey,
		BodyBytes:    body,
		XModel:       "gpt-auto-delete-test",
		YModel:       "gpt-auto-delete-test",
		RequestN:     1,
		RequestURL:   "/v1/chat/completions",
		OriginalPath: "/v1/chat/completions",
	}
	return req.WithContext(context.WithValue(req.Context(), contextDataKey, data)), data
}

func TestModifyResponseAutoDisablesInitialNoRetryStatusAndCanReenable(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-disable-initial")
	disabledKey, _, _ := mustCreateProviderKey(t, env, owner)
	survivorKey, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, disabledKey, survivorKey)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusUnauthorized: true},
		map[int]bool{http.StatusPaymentRequired: true},
		[]int{http.StatusPaymentRequired},
	)

	// Seed both local and distributed sleep state. Automatic disable must clear
	// it instead of leaving an inactive key visible as merely sleeping.
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	env.p.timersMu.Lock()
	env.p.timers["key"] = map[uint]*time.Timer{disabledKey.ID: timer}
	env.p.timersMu.Unlock()
	env.p.local.Set(keySleepModeLocalKey(disabledKey.ID), keySleepModeAutoLocal)
	if err := conf.Redis.Set(redisKeyManualSleep(disabledKey.ID), "manual", time.Hour); err != nil {
		t.Fatalf("failed to seed manual sleep marker: %v", err)
	}
	if err := conf.Redis.Set(redisKeySleepWake(disabledKey.ID), "wake", time.Hour); err != nil {
		t.Fatalf("failed to seed wake marker: %v", err)
	}

	runtimeKey, index, length := autoDeleteRuntimeKey(t, env, owner, disabledKey.ID)
	body := []byte(`{"model":"gpt-auto-delete-test","messages":[{"role":"user","content":"hi"}]}`)
	req, data := autoDeleteResponseRequest(owner, runtimeKey, body)
	data.Index = index
	data.Length = length
	resp := &http.Response{
		StatusCode: http.StatusPaymentRequired,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("payment required")),
		Request:    req,
	}
	defer resp.Body.Close()

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("response status = %d, want %d (no retry)", resp.StatusCode, http.StatusPaymentRequired)
	}
	gotBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("failed to read response body: %v", err)
	}
	if string(gotBody) != "payment required" {
		t.Fatalf("response body changed during auto-disable: %q", gotBody)
	}

	assertAutoDisabledKeyState(t, env, owner.ID, disabledKey.ID)
	if key, err := env.p.key.Get(survivorKey.ID); err != nil || !key.Status {
		t.Fatalf("surviving key %d was changed: key=%#v err=%v", survivorKey.ID, key, err)
	}
	ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 1 || ids[0] != survivorKey.ID {
		t.Fatalf("owner round robin after initial disable = %v, want [%d]", ids, survivorKey.ID)
	}

	reenableAutoDisabledTestKey(t, env, owner, disabledKey.ID)
	reenabled, err := env.p.key.Get(disabledKey.ID)
	if err != nil || !reenabled.Status {
		t.Fatalf("re-enabled key state = %#v, err=%v; want persisted Status=true", reenabled, err)
	}
	if conf.Redis.Exists(redisKeyDisabled(disabledKey.ID)) {
		t.Fatalf("re-enabled key %d retained disabled marker", disabledKey.ID)
	}
	ids = autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 2 || !autoDeleteContainsID(ids, disabledKey.ID) || !autoDeleteContainsID(ids, survivorKey.ID) {
		t.Fatalf("owner round robin after re-enable = %v, want keys %d and %d", ids, disabledKey.ID, survivorKey.ID)
	}
}

func TestAutoKeyLifecycleConcurrentFailuresPreserveOneEnabledKey(t *testing.T) {
	tests := []struct {
		name          string
		statusCode    int
		disableStatus map[int]bool
		deleteStatus  map[int]bool
		wantAction    autoKeyAction
		wantTotalRows int64
	}{
		{
			name:          "disable",
			statusCode:    http.StatusPaymentRequired,
			disableStatus: map[int]bool{http.StatusPaymentRequired: true},
			wantAction:    autoKeyActionDisable,
			wantTotalRows: 2,
		},
		{
			name:          "delete",
			statusCode:    http.StatusUnauthorized,
			deleteStatus:  map[int]bool{http.StatusUnauthorized: true},
			wantAction:    autoKeyActionDelete,
			wantTotalRows: 1,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := newKeyHandlerTestEnv(t)
			owner := autoDeleteTestOwner(t, env, "auto-last-concurrent-"+test.name)
			first, _, _ := mustCreateProviderKey(t, env, owner)
			second, _, _ := mustCreateProviderKey(t, env, owner)
			loadAutoDeleteTestKeys(t, env, owner, first, second)
			setAutoKeyTestPolicy(t, test.disableStatus, test.deleteStatus, nil, nil)

			firstRuntime, _, _ := autoDeleteRuntimeKey(t, env, owner, first.ID)
			secondRuntime, _, _ := autoDeleteRuntimeKey(t, env, owner, second.ID)
			results := make(chan autoKeyManagementResult, 2)
			go func() {
				results <- env.p.autoManageKeyForStatus(firstRuntime, owner, test.statusCode)
			}()
			go func() {
				results <- env.p.autoManageKeyForStatus(secondRuntime, owner, test.statusCode)
			}()

			applied := 0
			protected := 0
			for range 2 {
				result := <-results
				if result.Action != test.wantAction {
					t.Fatalf("action=%q, want %q; result=%+v", result.Action, test.wantAction, result)
				}
				if result.Applied {
					applied++
				}
				if result.ProtectedLastEnabled {
					protected++
				}
			}
			if applied != 1 || protected != 1 {
				t.Fatalf("applied=%d protected=%d, want 1/1", applied, protected)
			}

			var enabledRows int64
			if err := env.db.Model(&models.Key{}).
				Where("oid = ? AND level = ? AND status = ?", owner.ID, 2, true).
				Count(&enabledRows).Error; err != nil {
				t.Fatalf("count enabled keys: %v", err)
			}
			if enabledRows != 1 {
				t.Fatalf("enabled rows=%d, want 1", enabledRows)
			}
			var totalRows int64
			if err := env.db.Model(&models.Key{}).
				Where("oid = ? AND level = ?", owner.ID, 2).
				Count(&totalRows).Error; err != nil {
				t.Fatalf("count total keys: %v", err)
			}
			if totalRows != test.wantTotalRows {
				t.Fatalf("total rows=%d, want %d", totalRows, test.wantTotalRows)
			}
			if ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID); len(ids) != 1 {
				t.Fatalf("round robin IDs=%v, want one protected key", ids)
			}
		})
	}
}

func TestAutoKeyLifecycleLastEnabledScopeIgnoresUnavailableOrForeignPeers(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-last-scope")
	target, _, _ := mustCreateProviderKey(t, env, owner)
	disabledPeer, _, _ := mustCreateProviderKey(t, env, owner)
	otherLevelPeer, _, _ := mustCreateProviderKey(t, env, owner)
	if err := env.db.Model(&models.Key{}).Where("id = ?", disabledPeer.ID).Update("status", false).Error; err != nil {
		t.Fatalf("disable same-level peer: %v", err)
	}
	if err := env.db.Model(&models.Key{}).Where("id = ?", otherLevelPeer.ID).Update("level", 3).Error; err != nil {
		t.Fatalf("move peer to another level: %v", err)
	}

	otherOwner := autoDeleteTestOwner(t, env, "auto-last-scope-other-owner")
	foreignPeer, _, _ := mustCreateProviderKey(t, env, otherOwner)
	loadAutoDeleteTestKeys(t, env, owner, target, disabledPeer, otherLevelPeer)
	loadAutoDeleteTestKeys(t, env, otherOwner, foreignPeer)
	setAutoKeyTestPolicy(t, map[int]bool{http.StatusPaymentRequired: true}, nil, nil, nil)

	runtimeTarget, _, _ := autoDeleteRuntimeKey(t, env, owner, target.ID)
	result := env.p.autoManageKeyForStatus(runtimeTarget, owner, http.StatusPaymentRequired)
	if result.Action != autoKeyActionDisable || result.Applied || !result.ProtectedLastEnabled {
		t.Fatalf("result=%+v, want protected disable", result)
	}
	stored, err := env.p.key.Get(target.ID)
	if err != nil || !stored.Status {
		t.Fatalf("last enabled key changed: key=%#v err=%v", stored, err)
	}
	if conf.Redis.Exists(redisKeyDisabled(target.ID)) {
		t.Fatalf("protected key %d received a disabled marker", target.ID)
	}
	if ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID); len(ids) != 1 || ids[0] != target.ID {
		t.Fatalf("round robin IDs=%v, want protected key %d", ids, target.ID)
	}
}

func TestAutoKeyLifecycleUsesLatestStoredLevelForLastEnabledGuard(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-last-latest-level")
	target, _, _ := mustCreateProviderKey(t, env, owner)
	oldLevelPeer, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, target, oldLevelPeer)
	runtimeTarget, _, _ := autoDeleteRuntimeKey(t, env, owner, target.ID)

	// Simulate a response that was sent before an administrator moved this same
	// credential to another level. The runtime snapshot still says level 2, but
	// the authoritative row is now the only enabled key in level 3.
	if err := env.db.Model(&models.Key{}).Where("id = ?", target.ID).Update("level", 3).Error; err != nil {
		t.Fatalf("move target to latest level: %v", err)
	}
	setAutoKeyTestPolicy(t, map[int]bool{http.StatusPaymentRequired: true}, nil, nil, nil)

	result := env.p.autoManageKeyForStatus(runtimeTarget, owner, http.StatusPaymentRequired)
	if result.Action != autoKeyActionDisable || result.Applied || !result.ProtectedLastEnabled {
		t.Fatalf("result=%+v, want latest-level protection", result)
	}
	stored, err := env.p.key.Get(target.ID)
	if err != nil || !stored.Status || stored.Level != 3 {
		t.Fatalf("latest-level key changed: key=%#v err=%v", stored, err)
	}
}

func TestAutoDisableConvergesLocallyAfterPostCommitRedisFailure(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-disable-post-commit")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	survivor, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, key, survivor)
	setAutoKeyTestPolicy(t, map[int]bool{http.StatusPaymentRequired: true}, nil, nil, nil)

	runtimeKey, _, _ := autoDeleteRuntimeKey(t, env, owner, key.ID)
	injected := failRedisAfterNextKeyWrite(t, env, "update")
	if result := env.p.autoManageKeyForStatus(runtimeKey, owner, http.StatusPaymentRequired); result.Action != autoKeyActionDisable || !result.Applied {
		t.Fatalf("result=%+v, want applied %q", result, autoKeyActionDisable)
	}
	if !injected.Load() {
		t.Fatal("post-commit Redis failure was not injected")
	}
	env.mini.SetError("")

	stored, err := env.p.key.Get(key.ID)
	if err != nil || stored.Status {
		t.Fatalf("database transition did not commit: key=%#v err=%v", stored, err)
	}
	if autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), key.ID) {
		t.Fatal("committed disabled key remained selectable in the local round robin")
	}
	// The stale Redis owner snapshot survived the injected outage. Reloading
	// after recovery must still use the committed database status.
	env.p.LoadKeysForOwner(owner.ID, ownerEncryptionKey(t, owner))
	if autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), key.ID) {
		t.Fatal("stale Redis owner snapshot resurrected the committed disabled key")
	}
	if storedSurvivor, err := env.p.key.Get(survivor.ID); err != nil || !storedSurvivor.Status {
		t.Fatalf("surviving key changed: key=%#v err=%v", storedSurvivor, err)
	}
}

func TestAdminKeyAddHonorsDatabaseCommitAfterRedisFailure(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "admin-add-post-commit")
	injected := failRedisAfterNextKeyWrite(t, env, "create")

	req := httptest.NewRequest(
		http.MethodPost,
		"/x-keys",
		strings.NewReader(`{"Name":"post-commit","Level":2,"Provider":"https://api.openai.com","SecretKey":"sk-12345678901234567890","Status":true}`),
	)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	KeysHandler(env.p)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !injected.Load() {
		t.Fatal("post-commit Redis failure was not injected")
	}
	env.mini.SetError("")

	keys, err := env.p.key.GetKeysByOwnerRaw(owner.ID)
	if err != nil || len(keys) != 1 || !keys[0].Status {
		t.Fatalf("database add did not commit: keys=%#v err=%v", keys, err)
	}
	if !autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), keys[0].ID) {
		t.Fatal("committed key was not loaded into the local round robin")
	}
}

func TestAdminKeyUpdateHonorsDatabaseCommitAfterRedisFailure(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "admin-update-post-commit")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, key)

	injected := failRedisAfterNextKeyWrite(t, env, "update")
	req := httptest.NewRequest(
		http.MethodPut,
		fmt.Sprintf("/x-keys/%d", key.ID),
		strings.NewReader(`{"Status":false}`),
	)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	KeysHandler(env.p)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !injected.Load() {
		t.Fatal("post-commit Redis failure was not injected")
	}
	env.mini.SetError("")

	stored, err := env.p.key.Get(key.ID)
	if err != nil || stored.Status {
		t.Fatalf("database update did not commit: key=%#v err=%v", stored, err)
	}
	if autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), key.ID) {
		t.Fatal("committed disabled key remained selectable in the local round robin")
	}
}

func TestAdminKeyDeleteHonorsDatabaseCommitAfterRedisFailure(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "admin-delete-post-commit")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, key)

	injected := failRedisAfterNextKeyWrite(t, env, "delete")
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/x-keys/%d", key.ID), nil)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()
	KeysHandler(env.p)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !injected.Load() {
		t.Fatal("post-commit Redis failure was not injected")
	}
	env.mini.SetError("")

	if _, err := env.p.key.Get(key.ID); err == nil {
		t.Fatal("database delete did not commit")
	}
	if autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), key.ID) {
		t.Fatal("committed deleted key remained selectable in the local round robin")
	}
}

func TestModifyResponseAutoDisableWakesLastAutoSleepingPeer(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-disable-last-active")
	activeKey, _, _ := mustCreateProviderKey(t, env, owner)
	sleepingPeer, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, activeKey, sleepingPeer)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusUnauthorized: true},
		map[int]bool{http.StatusPaymentRequired: true},
		[]int{http.StatusPaymentRequired},
	)

	runtimePeer, _, _ := autoDeleteRuntimeKey(t, env, owner, sleepingPeer.ID)
	env.p.sleepKey(runtimePeer, owner)
	ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 1 || ids[0] != activeKey.ID {
		t.Fatalf("round robin before last-active failure = %v, want [%d]", ids, activeKey.ID)
	}

	runtimeActive, index, length := autoDeleteRuntimeKey(t, env, owner, activeKey.ID)
	body := []byte(`{"model":"gpt-auto-delete-test","messages":[]}`)
	req, data := autoDeleteResponseRequest(owner, runtimeActive, body)
	data.Index = index
	data.Length = length
	resp := &http.Response{
		StatusCode: http.StatusPaymentRequired,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("payment required")),
		Request:    req,
	}
	defer resp.Body.Close()

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}
	assertAutoDisabledKeyState(t, env, owner.ID, activeKey.ID)
	ids = autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 1 || ids[0] != sleepingPeer.ID {
		t.Fatalf("round robin after last-active disable = %v, want woken peer [%d]", ids, sleepingPeer.ID)
	}
	env.p.timersMu.RLock()
	_, stillSleeping := env.p.timers["key"][sleepingPeer.ID]
	env.p.timersMu.RUnlock()
	if stillSleeping {
		t.Fatalf("peer key %d remained auto-sleeping", sleepingPeer.ID)
	}
}

func TestModifyResponseAutoDeletesInitial401NoRetryStatus(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-delete-initial")
	deletedKey, _, _ := mustCreateProviderKey(t, env, owner)
	survivorKey, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, deletedKey, survivorKey)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusUnauthorized: true},
		map[int]bool{http.StatusUnauthorized: true},
		[]int{http.StatusUnauthorized},
	)

	runtimeKey, index, length := autoDeleteRuntimeKey(t, env, owner, deletedKey.ID)
	body := []byte(`{"model":"gpt-auto-delete-test","messages":[]}`)
	req, data := autoDeleteResponseRequest(owner, runtimeKey, body)
	data.Index = index
	data.Length = length
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("unauthorized")),
		Request:    req,
	}
	defer resp.Body.Close()

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("response status = %d, want %d", resp.StatusCode, http.StatusUnauthorized)
	}
	assertAutoDeletedKeyState(t, env, owner.ID, deletedKey.ID)
	if _, err := env.p.key.Get(survivorKey.ID); err != nil {
		t.Fatalf("surviving key %d was deleted: %v", survivorKey.ID, err)
	}
	ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 1 || ids[0] != survivorKey.ID {
		t.Fatalf("owner round robin after initial deletion = %v, want [%d]", ids, survivorKey.ID)
	}
}

func TestAutoKeyPolicyDeleteWinsWhenStatusOverlaps(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-key-overlap")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	survivor, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, key, survivor)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusPaymentRequired: true},
		nil,
	)
	if got := configuredAutoKeyAction(http.StatusPaymentRequired); got != autoKeyActionDelete {
		t.Fatalf("overlapping status action = %s, want delete", got)
	}

	runtimeKey, index, length := autoDeleteRuntimeKey(t, env, owner, key.ID)
	body := []byte(`{"model":"gpt-auto-delete-test","messages":[]}`)
	req, data := autoDeleteResponseRequest(owner, runtimeKey, body)
	data.Index = index
	data.Length = length
	resp := &http.Response{
		StatusCode: http.StatusPaymentRequired,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("payment required")),
		Request:    req,
	}
	defer resp.Body.Close()

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}
	assertAutoDeletedKeyState(t, env, owner.ID, key.ID)
}

func TestAutoDisableSupersededByManualEnableClearsStaleMarker(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-disable-superseded")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	if err := conf.Redis.Set(redisKeyDisabled(key.ID), 1, time.Hour); err != nil {
		t.Fatalf("failed to seed disabled marker: %v", err)
	}

	if !env.p.autoDisableWasSuperseded(owner.ID, key.ID) {
		t.Fatal("expected persisted Status=true to supersede delayed auto-disable")
	}
	if conf.Redis.Exists(redisKeyDisabled(key.ID)) {
		t.Fatalf("superseded key %d retained disabled marker", key.ID)
	}
}

func TestAutoDeleteCredentialCASPreservesReplacement(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-delete-generation-cas")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	oldStored, err := env.p.key.Get(key.ID)
	if err != nil {
		t.Fatalf("load original key: %v", err)
	}

	replacement := *oldStored
	replacement.SecretKey = "replacement-encrypted-secret"
	replacement.Provider = "https://replacement.example"
	replacement.Config = models.ConfigMap{"provider_type": "openai"}
	if err := env.p.key.Update(&replacement); err != nil {
		t.Fatalf("persist replacement key: %v", err)
	}

	deleted, err := env.p.key.DeleteOwnedCredential(
		key.ID, owner.ID, oldStored.SecretKey, oldStored.Provider, oldStored.Config,
	)
	if err != nil {
		t.Fatalf("stale credential delete: %v", err)
	}
	if deleted {
		t.Fatal("stale credential generation deleted its replacement")
	}
	current, err := env.p.key.Get(key.ID)
	if err != nil || current.Provider != replacement.Provider || current.SecretKey != replacement.SecretKey {
		t.Fatalf("replacement changed after stale delete: key=%#v err=%v", current, err)
	}
}

func TestModifyResponseAutoKeyPolicyIgnoresUnmatchedStatus(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-key-unmatched")
	key, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, key)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusUnauthorized: true},
		map[int]bool{http.StatusForbidden: true},
		nil,
	)

	runtimeKey, index, length := autoDeleteRuntimeKey(t, env, owner, key.ID)
	body := []byte(`{"model":"gpt-auto-delete-test","messages":[]}`)
	req, data := autoDeleteResponseRequest(owner, runtimeKey, body)
	data.Index = index
	data.Length = length
	resp := &http.Response{
		StatusCode: http.StatusForbidden,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("forbidden")),
		Request:    req,
	}
	defer resp.Body.Close()

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse returned error: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("response status = %d, want %d", resp.StatusCode, http.StatusForbidden)
	}
	stored, err := env.p.key.Get(key.ID)
	if err != nil || !stored.Status {
		t.Fatalf("unmatched status changed key %d: key=%#v err=%v", key.ID, stored, err)
	}
	if conf.Redis.Exists(redisKeyDisabled(key.ID)) {
		t.Fatalf("unmatched status created disabled marker for key %d", key.ID)
	}
	ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if len(ids) != 1 || ids[0] != key.ID {
		t.Fatalf("owner round robin after unmatched status = %v, want [%d]", ids, key.ID)
	}
}

func TestModifyResponseAutoManagesRetryStatusAndContinues(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		wantAction autoKeyAction
	}{
		{name: "disable_402", statusCode: http.StatusPaymentRequired, wantAction: autoKeyActionDisable},
		{name: "delete_401", statusCode: http.StatusUnauthorized, wantAction: autoKeyActionDelete},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			env := newKeyHandlerTestEnv(t)
			owner := autoDeleteTestOwner(t, env, "auto-key-retry-"+test.name)
			currentKey, _, _ := mustCreateProviderKey(t, env, owner)
			retryKey, _, _ := mustCreateProviderKey(t, env, owner)

			var currentCalls atomic.Int32
			currentUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				currentCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"retry-fallback-ok"}`)
			}))
			defer currentUpstream.Close()

			var retryCalls atomic.Int32
			retryUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				retryCalls.Add(1)
				http.Error(w, http.StatusText(test.statusCode), test.statusCode)
			}))
			defer retryUpstream.Close()

			for _, update := range []struct {
				key      *models.Key
				provider string
			}{
				{currentKey, currentUpstream.URL},
				{retryKey, retryUpstream.URL},
			} {
				if err := env.db.Model(&models.Key{}).Where("id = ?", update.key.ID).Updates(map[string]interface{}{
					"provider": update.provider,
					"config":   models.ConfigMap{},
				}).Error; err != nil {
					t.Fatalf("failed to configure retry key %d: %v", update.key.ID, err)
				}
			}
			loadAutoDeleteTestKeys(t, env, owner, currentKey, retryKey)

			setAutoKeyTestPolicy(
				t,
				map[int]bool{http.StatusPaymentRequired: true},
				map[int]bool{http.StatusUnauthorized: true},
				map[int]bool{},
				[]int{test.statusCode},
			)
			oldClient := conf.Client
			conf.Client = &http.Client{Timeout: time.Second}
			t.Cleanup(func() { conf.Client = oldClient })

			// Ensure retryKey is selected before the original current key.
			env.p.ownerDataMu.RLock()
			rr := env.p.ownerRoundRobins[owner.ID][2]
			env.p.ownerDataMu.RUnlock()
			if rr == nil || rr.Len() != 2 {
				t.Fatalf("expected two keys in retry round robin, rr=%v", rr)
			}
			rr.SetNextPosition(0)

			runtimeCurrent, currentIndex, length := autoDeleteRuntimeKey(t, env, owner, currentKey.ID)
			body := []byte(`{"model":"gpt-auto-delete-test","messages":[{"role":"user","content":"hi"}]}`)
			req, data := autoDeleteResponseRequest(owner, runtimeCurrent, body)
			data.Index = currentIndex
			data.Length = length
			resp := &http.Response{
				StatusCode: http.StatusBadGateway,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("initial upstream failure")),
				Request:    req,
			}

			if err := env.p.modifyResponse(resp); err != nil {
				t.Fatalf("modifyResponse returned error: %v", err)
			}
			if resp.Body != nil {
				defer resp.Body.Close()
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("terminal response status = %d, want 200", resp.StatusCode)
			}
			if got := retryCalls.Load(); got != 1 {
				t.Fatalf("managed retry upstream calls = %d, want 1", got)
			}
			if got := currentCalls.Load(); got != 1 {
				t.Fatalf("fallback upstream calls = %d, want 1", got)
			}

			switch test.wantAction {
			case autoKeyActionDisable:
				assertAutoDisabledKeyState(t, env, owner.ID, retryKey.ID)
			case autoKeyActionDelete:
				assertAutoDeletedKeyState(t, env, owner.ID, retryKey.ID)
			}
			storedCurrent, err := env.p.key.Get(currentKey.ID)
			if err != nil || !storedCurrent.Status {
				t.Fatalf("initial key was unexpectedly changed: key=%#v err=%v", storedCurrent, err)
			}
			ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
			if len(ids) != 1 || ids[0] != currentKey.ID {
				t.Fatalf("owner round robin after managed retry = %v, want [%d]", ids, currentKey.ID)
			}
			if data.Key == nil || data.Key.ID != currentKey.ID {
				t.Fatalf("terminal context key = %#v, want current key %d", data.Key, currentKey.ID)
			}
		})
	}
}

func TestAutoManagedKeySubscriptionDoesNotStartWithoutValidPolicy(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusOK: true},
		map[int]bool{600: true},
		map[int]bool{},
		nil,
	)
	oldSingleMode := conf.SingleMode
	conf.SingleMode = false
	t.Cleanup(func() { conf.SingleMode = oldSingleMode })

	done := make(chan struct{})
	go func() {
		env.p.subscribeAutoManagedKeyChange()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("auto-managed key subscriber did not return with empty valid policy")
	}
	if got := env.mini.PubSubNumSub(autoManagedKeyChangeChannel)[autoManagedKeyChangeChannel]; got != 0 {
		t.Fatalf("auto-managed channel subscribers = %d, want 0", got)
	}
}

func TestAutoManagedKeySubscriberIsLocalOnlyAndSkipsStaleDisable(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := autoDeleteTestOwner(t, env, "auto-key-subscriber")
	staleDisableKey, _, _ := mustCreateProviderKey(t, env, owner)
	remoteDisabledKey, _, _ := mustCreateProviderKey(t, env, owner)
	survivorKey, _, _ := mustCreateProviderKey(t, env, owner)
	loadAutoDeleteTestKeys(t, env, owner, staleDisableKey, remoteDisabledKey, survivorKey)

	setAutoKeyTestPolicy(
		t,
		map[int]bool{http.StatusPaymentRequired: true},
		map[int]bool{http.StatusUnauthorized: true},
		map[int]bool{},
		nil,
	)
	oldSingleMode := conf.SingleMode
	conf.SingleMode = false
	t.Cleanup(func() { conf.SingleMode = oldSingleMode })

	// Sentinels prove that the receiving instance touches only local state.
	if err := conf.Redis.Set(redisKeyDisabled(remoteDisabledKey.ID), "remote-disabled", time.Hour); err != nil {
		t.Fatalf("failed to seed disabled marker: %v", err)
	}
	if err := conf.Redis.Set(redisKeyManualSleep(remoteDisabledKey.ID), "manual", time.Hour); err != nil {
		t.Fatalf("failed to seed manual marker: %v", err)
	}
	if err := conf.Redis.Set(redisKeySleepWake(remoteDisabledKey.ID), "wake", time.Hour); err != nil {
		t.Fatalf("failed to seed wake marker: %v", err)
	}
	ownerCacheKey := fmt.Sprintf("keys:%d", owner.ID)
	if err := conf.Redis.Set(ownerCacheKey, "owner-cache", time.Hour); err != nil {
		t.Fatalf("failed to seed owner cache sentinel: %v", err)
	}

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	env.p.timersMu.Lock()
	env.p.timers["key"] = map[uint]*time.Timer{remoteDisabledKey.ID: timer}
	env.p.timersMu.Unlock()
	env.p.local.Set(keySleepModeLocalKey(remoteDisabledKey.ID), keySleepModeAutoLocal)

	done := make(chan struct{})
	go func() {
		env.p.subscribeAutoManagedKeyChange()
		close(done)
	}()
	t.Cleanup(func() {
		env.p.closing.Store(true)
		_ = conf.Redis.Publish(autoManagedKeyChangeChannel, "stop")
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Errorf("auto-managed key subscriber did not stop")
		}
	})
	waitForAutoKeyTestCondition(t, "auto-managed key subscription", func() bool {
		return env.mini.PubSubNumSub(autoManagedKeyChangeChannel)[autoManagedKeyChangeChannel] == 1
	})

	publish := func(change autoManagedKeyChange) {
		payload, err := json.Marshal(change)
		if err != nil {
			t.Fatalf("failed to encode auto-managed change: %v", err)
		}
		if err := conf.Redis.Publish(autoManagedKeyChangeChannel, string(payload)); err != nil {
			t.Fatalf("failed to publish auto-managed change: %v", err)
		}
	}

	// The publishing instance must ignore its own echoed event instead of
	// repeating local isolation.
	publish(autoManagedKeyChange{
		OwnerID: owner.ID,
		KeyID:   survivorKey.ID,
		Action:  autoKeyActionDelete,
		Source:  env.p.autoManagedKeySource(),
	})

	// No disabled marker means this disable event predates a later manual
	// re-enable. The following event is a same-channel processing barrier.
	publish(autoManagedKeyChange{
		OwnerID: owner.ID,
		KeyID:   staleDisableKey.ID,
		Action:  autoKeyActionDisable,
	})
	publish(autoManagedKeyChange{
		OwnerID: owner.ID,
		KeyID:   remoteDisabledKey.ID,
		Action:  autoKeyActionDisable,
	})
	waitForAutoKeyTestCondition(t, "remote disabled key isolation", func() bool {
		return !autoDeleteContainsID(autoDeleteOwnerRoundRobinIDs(env, owner.ID), remoteDisabledKey.ID)
	})

	ids := autoDeleteOwnerRoundRobinIDs(env, owner.ID)
	if !autoDeleteContainsID(ids, staleDisableKey.ID) || !autoDeleteContainsID(ids, survivorKey.ID) {
		t.Fatalf("stale disable event changed active keys: round robin=%v", ids)
	}
	for _, keyID := range []uint{staleDisableKey.ID, remoteDisabledKey.ID} {
		stored, err := env.p.key.Get(keyID)
		if err != nil || !stored.Status {
			t.Fatalf("subscriber persisted key %d change: key=%#v err=%v", keyID, stored, err)
		}
	}

	if got, err := conf.Redis.Get(redisKeyDisabled(remoteDisabledKey.ID)); err != nil || got != "remote-disabled" {
		t.Fatalf("subscriber changed disabled marker: value=%q err=%v", got, err)
	}
	if got, err := conf.Redis.Get(redisKeyManualSleep(remoteDisabledKey.ID)); err != nil || got != "manual" {
		t.Fatalf("subscriber changed manual marker: value=%q err=%v", got, err)
	}
	if got, err := conf.Redis.Get(redisKeySleepWake(remoteDisabledKey.ID)); err != nil || got != "wake" {
		t.Fatalf("subscriber changed wake marker: value=%q err=%v", got, err)
	}
	if got, err := conf.Redis.Get(ownerCacheKey); err != nil || got != "owner-cache" {
		t.Fatalf("subscriber changed owner cache: value=%q err=%v", got, err)
	}

	env.p.timersMu.RLock()
	_, timerExists := env.p.timers["key"][remoteDisabledKey.ID]
	env.p.timersMu.RUnlock()
	if timerExists || env.p.local.Exists(keySleepModeLocalKey(remoteDisabledKey.ID)) {
		t.Fatalf("subscriber retained local sleep state for key %d", remoteDisabledKey.ID)
	}
	if !env.p.local.Exists(keyOwnerLocalKey(staleDisableKey.ID)) {
		t.Fatalf("stale disable event cleared local owner state for re-enabled key %d", staleDisableKey.ID)
	}
}
