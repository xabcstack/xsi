package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
)

func newModelNotSupportedTestResponse(method, requestPath string, statusCode int, body string) *http.Response {
	req := httptest.NewRequest(method, requestPath, nil)
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, &ContextData{
		OriginalPath: requestPath,
	}))
	return &http.Response{
		StatusCode:    statusCode,
		Header:        make(http.Header),
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
	}
}

func TestModelNotSupportedResponseRetryIsNarrowAndPreservesBody(t *testing.T) {
	oversized := `{"detail":"not supported"}` + strings.Repeat("x", maxRetryErrorBodySize)
	tests := []struct {
		name       string
		method     string
		path       string
		statusCode int
		body       string
		wantRetry  bool
	}{
		{
			name:       "responses detail",
			method:     http.MethodPost,
			path:       "/v1/responses",
			statusCode: http.StatusBadRequest,
			body:       `{"detail":"The 'gpt-5.6-sol' model is not supported when using Codex with a ChatGPT account."}`,
			wantRetry:  true,
		},
		{
			name:       "case insensitive",
			method:     http.MethodPost,
			path:       "/responses",
			statusCode: http.StatusBadRequest,
			body:       `{"error":{"message":"MODEL NOT SUPPORTED FOR THIS ACCOUNT"}}`,
			wantRetry:  true,
		},
		{
			name:       "ordinary bad request",
			method:     http.MethodPost,
			path:       "/v1/responses",
			statusCode: http.StatusBadRequest,
			body:       `{"detail":"invalid input"}`,
		},
		{
			name:       "other endpoint",
			method:     http.MethodPost,
			path:       "/v1/chat/completions",
			statusCode: http.StatusBadRequest,
			body:       `{"detail":"model not supported"}`,
		},
		{
			name:       "other method",
			method:     http.MethodGet,
			path:       "/v1/responses",
			statusCode: http.StatusBadRequest,
			body:       `{"detail":"model not supported"}`,
		},
		{
			name:       "other status",
			method:     http.MethodPost,
			path:       "/v1/responses",
			statusCode: http.StatusUnprocessableEntity,
			body:       `{"detail":"model not supported"}`,
		},
		{
			name:       "oversized body",
			method:     http.MethodPost,
			path:       "/v1/responses",
			statusCode: http.StatusBadRequest,
			body:       oversized,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			resp := newModelNotSupportedTestResponse(test.method, test.path, test.statusCode, test.body)
			if got := shouldRetry(resp); got != test.wantRetry {
				t.Fatalf("shouldRetry() = %t, want %t", got, test.wantRetry)
			}
			restored, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read restored response body: %v", err)
			}
			if got := string(restored); got != test.body {
				t.Fatalf("response body changed: len=%d, want len=%d", len(got), len(test.body))
			}
		})
	}
}

func TestModelNotSupportedResponseRetriesSameLevelWithoutSleepingKey(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	env.p.stickyEnabled = true
	owner := newKeySleepTestOwner(t, env, "model-not-supported-retry")
	owner.Level = 1
	owner.VirtualLevel = 1
	owner.Gear = 1
	owner.AllowLevels = models.LevelSet{1: {}}
	env.cacheUser(owner)

	oldClient := conf.Client
	conf.Client = &http.Client{Timeout: time.Second}
	t.Cleanup(func() { conf.Client = oldClient })

	oldStatusCodes := conf.StatusCodes
	conf.StatusCodes = append(append([]int(nil), oldStatusCodes...), http.StatusBadRequest)
	t.Cleanup(func() { conf.StatusCodes = oldStatusCodes })

	var unsupportedCalls atomic.Int32
	unsupportedUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		unsupportedCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"detail":"this model is not supported for this account"}`)
	}))
	defer unsupportedUpstream.Close()

	var successCalls atomic.Int32
	successUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		successCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"retry-ok","output":[]}`)
	}))
	defer successUpstream.Close()

	currentKey := &models.Key{
		ID: 2001, OID: owner.OID, Level: 1, Provider: "http://current.invalid",
		SecretKey: "current-key", CredentialFingerprint: "model-retry-current", Status: true,
	}
	unsupportedKey := &models.Key{
		ID: 2002, OID: owner.OID, Level: 1, Provider: unsupportedUpstream.URL,
		SecretKey: "unsupported-key", CredentialFingerprint: "model-retry-unsupported", Status: true,
	}
	alternateKey := &models.Key{
		ID: 2003, OID: owner.OID, Level: 1, Provider: successUpstream.URL,
		SecretKey: "alternate-key", CredentialFingerprint: "model-retry-alternate", Status: true,
	}
	rr, err := xload.NewRoundRobin(currentKey, unsupportedKey, alternateKey)
	if err != nil {
		t.Fatalf("new round robin: %v", err)
	}
	env.p.ownerDataMu.Lock()
	env.p.ownerRoundRobins[owner.OID] = map[int]*xload.RoundRobin[models.Key]{1: rr}
	env.p.ownerLevels[owner.OID] = models.LevelSet{1: {}}
	env.p.rebuildOwnerKeyIndexLocked(owner.OID)
	env.p.ownerDataMu.Unlock()

	body := []byte(`{"model":"gpt-5.6-sol","input":"hi"}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	const sessionHash = "model-not-supported-session"
	env.p.setStickyKeyID(owner, currentKey.Level, sessionHash, currentKey.ID)
	data := &ContextData{
		Level: currentKey.Level, Key: currentKey, User: owner, OwnerConfig: conf.OwnerConfigs.GetOrLoadConfig(owner.OID), UserKey: owner.SecretKey,
		Index: 0, Length: 3, BodyBytes: body, XModel: "gpt-5.6-sol", YModel: "gpt-5.6-sol",
		SessionHash: sessionHash, RequestN: 1, RequestURL: "/v1/responses", OriginalPath: "/v1/responses",
	}
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(
			`{"detail":"The 'gpt-5.6-sol' model is not supported when using Codex with a ChatGPT account."}`,
		)),
		Request: req,
	}

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse: %v", err)
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry status = %d, want 200", resp.StatusCode)
	}
	if got := unsupportedCalls.Load(); got != 1 {
		t.Fatalf("unsupported alternate account calls = %d, want 1", got)
	}
	if got := successCalls.Load(); got != 1 {
		t.Fatalf("alternate account calls = %d, want 1", got)
	}
	if data.Key == nil || data.Key.ID != alternateKey.ID || data.Level != alternateKey.Level {
		t.Fatalf("terminal route = level:%d key:%v, want level:%d key:%d", data.Level, data.Key, alternateKey.Level, alternateKey.ID)
	}
	if !data.ModelNotSupportedRetry {
		t.Fatal("request context did not retain the model-specific retry classification")
	}
	if stickyKeyID, found := env.p.getStickyKeyID(owner, currentKey.Level, sessionHash); !found || stickyKeyID != alternateKey.ID {
		t.Fatalf("sticky key after retry = %d, found=%t; want %d", stickyKeyID, found, alternateKey.ID)
	}
	if got := rr.Len(); got != 3 {
		t.Fatalf("model-specific mismatch globally slept a key: round-robin length=%d, want 3", got)
	}
}

func TestModifyResponseRecoversUnauthorized(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "recovered-unauthorized")
	owner.Level = 1
	owner.VirtualLevel = 1
	owner.Gear = 1
	owner.AllowLevels = models.LevelSet{1: {}}
	env.cacheUser(owner)

	oldClient := conf.Client
	conf.Client = &http.Client{Timeout: time.Second}
	t.Cleanup(func() { conf.Client = oldClient })
	setAutoKeyTestPolicy(t, nil, nil, nil, nil)

	var retryCalls atomic.Int32
	retryUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		retryCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"recovered","choices":[]}`)
	}))
	defer retryUpstream.Close()

	initialKey := &models.Key{
		ID: 3101, OID: owner.OID, Level: 1, Provider: "http://initial.invalid",
		SecretKey: "initial-key", CredentialFingerprint: "recovered-initial", NoSleep: true, Status: true,
	}
	retryKey := &models.Key{
		ID: 3102, OID: owner.OID, Level: 1, Provider: retryUpstream.URL,
		SecretKey: "retry-key", CredentialFingerprint: "recovered-retry", NoSleep: true, Status: true,
	}
	rr, err := xload.NewRoundRobin(initialKey, retryKey)
	if err != nil {
		t.Fatalf("new round robin: %v", err)
	}
	env.p.ownerDataMu.Lock()
	env.p.ownerRoundRobins[owner.OID] = map[int]*xload.RoundRobin[models.Key]{1: rr}
	env.p.ownerLevels[owner.OID] = models.LevelSet{1: {}}
	env.p.rebuildOwnerKeyIndexLocked(owner.OID)
	env.p.ownerDataMu.Unlock()

	body := []byte(`{"model":"recovered-unauthorized-model","messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	data := &ContextData{
		Level: initialKey.Level, Key: initialKey, User: owner,
		OwnerConfig: conf.OwnerConfigs.GetOrLoadConfig(owner.OID), UserKey: owner.SecretKey,
		Index: 0, Length: 2, BodyBytes: body, XModel: "recovered-unauthorized-model", YModel: "recovered-unauthorized-upstream",
		RequestN: 1, RequestURL: "/v1/chat/completions", OriginalPath: "/v1/chat/completions",
	}
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))
	resp := &http.Response{
		StatusCode: http.StatusUnauthorized,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"error":"initial token rejected"}`)),
		Request:    req,
	}

	if err := env.p.modifyResponse(resp); err != nil {
		t.Fatalf("modifyResponse: %v", err)
	}
	if resp.Body != nil {
		defer resp.Body.Close()
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry status = %d, want 200", resp.StatusCode)
	}
	if got := retryCalls.Load(); got != 1 {
		t.Fatalf("retry upstream calls = %d, want 1", got)
	}

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read retry response: %v", err)
	}
	if string(responseBody) != `{"id":"recovered","choices":[]}` {
		t.Fatalf("unexpected retry response: %s", responseBody)
	}
	if data.Key == nil || data.Key.ID != retryKey.ID {
		t.Fatalf("terminal key = %v, want key %d", data.Key, retryKey.ID)
	}
}

func TestModifyResponseCrossLevelRetryDoesNotHoldUserLock(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "cross-level-retry-lock")
	owner.Level = 2
	owner.VirtualLevel = 1
	owner.Gear = 1
	owner.AllowLevels = models.LevelSet{1: {}, 2: {}}
	owner.ModelMapper = nil
	owner.LevelMapper = nil
	env.cacheUser(owner)

	oldClient := conf.Client
	conf.Client = &http.Client{Timeout: time.Second}
	t.Cleanup(func() {
		conf.Client = oldClient
	})

	var failingCalls atomic.Int32
	failingUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		failingCalls.Add(1)
		http.Error(w, "retry elsewhere", http.StatusBadGateway)
	}))
	defer failingUpstream.Close()

	var successCalls atomic.Int32
	var lockHeldDuringRequest atomic.Bool
	successUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		successCalls.Add(1)
		userMu := env.p.getUserLock(owner.ID)
		if userMu.TryLock() {
			userMu.Unlock()
		} else {
			lockHeldDuringRequest.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"retry-ok","choices":[]}`)
	}))
	defer successUpstream.Close()

	currentKey := &models.Key{
		ID:                    1001,
		OID:                   owner.OID,
		Level:                 1,
		Provider:              failingUpstream.URL,
		SecretKey:             "current-upstream-key",
		CredentialFingerprint: "cross-level-current",
		NoSleep:               true,
		Status:                true,
	}
	alternateKey := &models.Key{
		ID:                    1002,
		OID:                   owner.OID,
		Level:                 2,
		Provider:              successUpstream.URL,
		SecretKey:             "alternate-upstream-key",
		CredentialFingerprint: "cross-level-alternate",
		NoSleep:               true,
		Status:                true,
	}
	currentRR, err := xload.NewRoundRobin(currentKey)
	if err != nil {
		t.Fatalf("new current round robin failed: %v", err)
	}
	alternateRR, err := xload.NewRoundRobin(alternateKey)
	if err != nil {
		t.Fatalf("new alternate round robin failed: %v", err)
	}

	env.p.ownerDataMu.Lock()
	env.p.ownerRoundRobins[owner.OID] = map[int]*xload.RoundRobin[models.Key]{
		1: currentRR,
		2: alternateRR,
	}
	env.p.ownerLevels[owner.OID] = models.LevelSet{1: {}, 2: {}}
	env.p.rebuildOwnerKeyIndexLocked(owner.OID)
	env.p.ownerDataMu.Unlock()

	xModel := "cross-level-retry-lock-input"
	yModel := "cross-level-retry-lock-upstream"
	headerCache.Delete(yModel)
	t.Cleanup(func() {
		headerCache.Delete(yModel)
	})

	body := []byte(`{"model":"cross-level-retry-lock-input","messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	data := &ContextData{
		Level:            currentKey.Level,
		Key:              currentKey,
		User:             owner,
		OwnerConfig:      conf.OwnerConfigs.GetOrLoadConfig(owner.OID),
		UserKey:          owner.SecretKey,
		Index:            0,
		Length:           1,
		BodyBytes:        body,
		XModel:           xModel,
		YModel:           yModel,
		RequestN:         1,
		RequestURL:       "/v1/chat/completions",
		OriginalPath:     "/v1/chat/completions",
		OriginalRawQuery: "",
	}
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))

	originalBody := io.NopCloser(strings.NewReader("initial failure"))
	resp := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     make(http.Header),
		Body:       originalBody,
		Request:    req,
	}

	done := make(chan error, 1)
	go func() {
		done <- env.p.modifyResponse(resp)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("modifyResponse returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cross-level retry did not return; user lock may be held across retry")
	}
	_ = originalBody.Close()
	if resp.Body != nil {
		defer resp.Body.Close()
	}

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("retry status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if got := failingCalls.Load(); got != 1 {
		t.Fatalf("failing upstream calls = %d, want 1", got)
	}
	if got := successCalls.Load(); got != 1 {
		t.Fatalf("success upstream calls = %d, want 1", got)
	}
	if lockHeldDuringRequest.Load() {
		t.Fatal("user lock was held while the cross-level upstream request was in flight")
	}
	if data.Level != alternateKey.Level || data.Key == nil || data.Key.ID != alternateKey.ID {
		t.Fatalf("terminal route attribution = level:%d key:%v, want level:%d key:%d", data.Level, data.Key, alternateKey.Level, alternateKey.ID)
	}

	liveUser, found := getMutableUserByID(owner.ID, env.p)
	if !found || liveUser == nil {
		t.Fatal("live user not found after retry")
	}
	userMu := env.p.getUserLock(liveUser.ID)
	userMu.RLock()
	liveLevel := liveUser.Level
	liveVirtualLevel := liveUser.VirtualLevel
	liveModelMapping := liveUser.ModelMapper[xModel]
	_, liveLevelMappingExists := liveUser.LevelMapper[yModel]
	userMu.RUnlock()
	if liveLevel != 2 || liveVirtualLevel != 2 {
		t.Fatalf("live levels = level:%d virtual:%d, want 2/2", liveLevel, liveVirtualLevel)
	}
	if liveModelMapping != yModel {
		t.Fatalf("live ModelMapper[%q] = %q, want %q", xModel, liveModelMapping, yModel)
	}
	if liveLevelMappingExists {
		t.Fatal("Gear > 0 retry wrote user LevelMapper")
	}

	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(owner.OID)
	if got := ownerConfig.RuntimeLevelMapper[yModel]; got != alternateKey.Level {
		t.Fatalf("owner runtime LevelMapper[%q] = %d, want %d", yModel, got, alternateKey.Level)
	}
}

func TestRetryResolutionCacheFollowsGearBoundary(t *testing.T) {
	testCases := []struct {
		name              string
		gear              int
		wantOwnerLevelMap bool
	}{
		{name: "gear-zero", gear: 0, wantOwnerLevelMap: false},
		{name: "gear-one", gear: 1, wantOwnerLevelMap: true},
		{name: "gear-two", gear: 2, wantOwnerLevelMap: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			env := newKeyHandlerTestEnv(t)
			owner := newKeySleepTestOwner(t, env, "retry-cache-"+testCase.name)
			owner.Gear = testCase.gear
			owner.AllowLevels[3] = struct{}{}
			owner.ModelMapper = nil
			owner.LevelMapper = nil
			env.cacheUser(owner)

			xModel := "retry-cache-" + testCase.name + "-input"
			yModel := "retry-cache-" + testCase.name + "-upstream"
			const resolvedLevel = 3
			env.p.cacheRetryResolvedLevel(owner, yModel, owner.VirtualLevel, resolvedLevel, conf.OwnerConfigs.GetOrLoadConfig(owner.OID))
			env.p.cacheResolvedModel(owner, xModel, yModel)

			liveUser, found := getMutableUserByID(owner.ID, env.p)
			if !found || liveUser == nil {
				t.Fatal("live user not found after caching retry resolution")
			}
			userMu := env.p.getUserLock(liveUser.ID)
			userMu.RLock()
			liveModelLevel, userLevelMapped := liveUser.LevelMapper[yModel]
			liveModelMapping := liveUser.ModelMapper[xModel]
			userMu.RUnlock()

			if liveModelMapping != yModel {
				t.Fatalf("live ModelMapper[%q] = %q, want %q", xModel, liveModelMapping, yModel)
			}
			if testCase.wantOwnerLevelMap {
				if userLevelMapped {
					t.Fatalf("Gear %d wrote user LevelMapper[%q] = %d", testCase.gear, yModel, liveModelLevel)
				}
			} else if !userLevelMapped || liveModelLevel != resolvedLevel {
				t.Fatalf("Gear %d user LevelMapper[%q] = %d, mapped=%t; want %d", testCase.gear, yModel, liveModelLevel, userLevelMapped, resolvedLevel)
			}

			ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(owner.OID)
			ownerModelLevel, ownerLevelMapped := ownerConfig.RuntimeLevelMapper[yModel]
			if testCase.wantOwnerLevelMap {
				if !ownerLevelMapped || ownerModelLevel != resolvedLevel {
					t.Fatalf("Gear %d owner LevelMapper[%q] = %d, mapped=%t; want %d", testCase.gear, yModel, ownerModelLevel, ownerLevelMapped, resolvedLevel)
				}
			} else if ownerLevelMapped {
				t.Fatalf("Gear %d wrote owner LevelMapper[%q] = %d", testCase.gear, yModel, ownerModelLevel)
			}
		})
	}
}

func TestRetryResolutionCacheSkipsDisallowedUserLevel(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "retry-cache-disallowed-user-level")
	owner.Gear = 0
	owner.AllowLevels = models.LevelSet{1: {}}
	owner.LevelMapper = nil
	env.cacheUser(owner)

	const (
		model         = "retry-cache-disallowed-upstream"
		resolvedLevel = 3
	)
	env.p.cacheRetryResolvedLevel(owner, model, owner.VirtualLevel, resolvedLevel, conf.OwnerConfigs.GetOrLoadConfig(owner.OID))

	liveUser, found := getMutableUserByID(owner.ID, env.p)
	if !found || liveUser == nil {
		t.Fatal("live user not found after disallowed retry cache attempt")
	}
	userMu := env.p.getUserLock(liveUser.ID)
	userMu.RLock()
	_, mapped := liveUser.LevelMapper[model]
	userMu.RUnlock()
	if mapped {
		t.Fatalf("disallowed level %d was cached for Gear <= 0 user", resolvedLevel)
	}
}
