package handler

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/repo"

	"github.com/gorilla/websocket"
)

func TestWSSessionBuildDialHeadersPreservesExplicitSessionHeaders(t *testing.T) {
	req := httptest.NewRequest("GET", "/v1/responses", nil)
	req.Header.Set("session_id", "sess_ws_123")
	req.Header.Set("session-id", "sess_dash_ws_123")
	req.Header.Set("conversation_id", "conv_ws_123")
	req.Header.Set("thread-id", "thread_ws_123")
	req.Header.Set("x-codex-installation-id", "client-device")
	session := &wsSession{
		r: req,
	}

	headers := session.buildDialHeaders(&models.Key{SecretKey: "key"}, "example.com")

	if got := headers.Get("session_id"); got != "sess_ws_123" {
		t.Fatalf("buildDialHeaders() session_id = %q", got)
	}
	if got := headers.Get("session-id"); got != "sess_dash_ws_123" {
		t.Fatalf("buildDialHeaders() session-id = %q", got)
	}
	if got := headers.Get("conversation_id"); got != "conv_ws_123" {
		t.Fatalf("buildDialHeaders() conversation_id = %q", got)
	}
	if got := headers.Get("thread-id"); got != "thread_ws_123" {
		t.Fatalf("buildDialHeaders() thread-id = %q", got)
	}
	if got := headers.Get("x-codex-installation-id"); got != "client-device" {
		t.Fatalf("buildDialHeaders() installation id = %q", got)
	}
	if got := headers.Get("Authorization"); got != "Bearer key" {
		t.Fatalf("buildDialHeaders() authorization = %q", got)
	}
}

func TestResponsesWebsocketAppliesTurnRateLimit(t *testing.T) {
	oldSingleMode := conf.SingleMode
	conf.SingleMode = true
	defer func() {
		conf.SingleMode = oldSingleMode
	}()

	proxy := &ProxyHandler{
		local:     repo.NewLocal(),
		usage:     repo.NewUsage(conf.SingleMode),
		usageChan: make(chan Usage, 32),
		userChan:  make(chan userItem, 32),
		timers:    map[string]map[uint]*time.Timer{},
		date:      time.Now().Format(conf.DateFormat),
		month:     time.Now().Format(conf.MonthFormat),
	}
	user := &models.User{
		ID:           1,
		OID:          1,
		Name:         "rate-limited-ws-user",
		Role:         2,
		Status:       true,
		Requests:     1,
		VirtualLevel: 1,
		RPM:          0,
	}
	proxy.userCache.Store(uint(1), user)
	session := &wsSession{
		proxy:    proxy,
		r:        httptest.NewRequest("GET", "/v1/responses", nil),
		user:     user,
		requestN: 1,
	}
	session.r.Header.Set("User-Agent", "codex_cli_rs/test")
	runtime := &openAIResponsesRuntime{
		session: session,
	}
	initialSessionHash := stickySessionHash("rate-limited-session")
	runtime.setSessionHash(initialSessionHash)

	_, err := runtime.processResponseCreate([]byte(`{"type":"response.create","prompt_cache_key":"rejected-cache-key","input":"hi"}`))
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "rate limit rpm reached") {
		t.Fatalf("expected response.create to enforce rate limit, got %v", err)
	}
	var httpErr *wsHTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate-limit websocket status = %T %#v, want 429", err, err)
	}
	if got := runtime.currentSessionHash(); got != initialSessionHash {
		t.Fatalf("rejected response.create changed session hash = %q, want %q", got, initialSessionHash)
	}
}

func TestResponsesWebsocketRejectsRevokedSession(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":10,"output_tokens":3}}}`))
		}
	}))
	defer upstream.Close()

	for _, change := range []string{"delete before first", "delete before next", "rotate before next"} {
		t.Run(change, func(t *testing.T) {
			key := &models.Key{ID: 1, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
			test := newResponsesRelayTest(t, key)
			client, done := test.dial(t)
			const request = `{"type":"response.create","model":"gpt-4o","input":"hello"}`
			if change != "delete before first" {
				sendEvent(t, client, request)
				readUntil(t, client, "response.completed")
				nextUsage(t, test.proxy)
			}
			if change == "rotate before next" {
				rotateTestKeyKeepingSuffix(t, test.proxy, test.user.SecretKey)
			} else if rec := test.env.performDelete(t, testSecretKey("root"), test.user.ID); rec.Code != http.StatusOK {
				t.Fatalf("delete: %d %s", rec.Code, rec.Body)
			}
			sendEvent(t, client, request)
			_, body, err := client.ReadMessage()
			if err != nil || gjson.GetBytes(body, "status").Int() != http.StatusForbidden {
				t.Fatalf("expected rejection after revocation, got %s, %v", body, err)
			}
			expectCloseCode(t, client, websocket.ClosePolicyViolation)
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("revoked session did not close")
			}
			if len(test.proxy.usageChan) != 0 {
				t.Fatal("rejected turn produced usage")
			}
		})
	}
}

func TestResponsesWebsocketRewritesMappedModelPayload(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "ws-response-mapper",
		email:     "ws-response-mapper@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	user.ModelMapper["gpt-4o"] = "gpt-4.1"
	env.cacheUser(user)

	session := &wsSession{
		proxy:    env.p,
		r:        httptest.NewRequest("GET", "/v1/responses", nil),
		user:     user,
		requestN: 1,
	}
	session.r.Header.Set("session-id", "session-keep")
	session.r.Header.Set("thread-id", "thread-keep")
	session.r.Header.Set("x-codex-window-id", "thread-keep:0")
	runtime := &openAIResponsesRuntime{
		session: session,
	}
	runtime.setSessionHash(stickySessionHashForWebSocket(session.r))

	turn, err := runtime.processResponseCreate([]byte(`{"type":"response.create","model":"gpt-4o","service_tier":"priority","input":"hi"}`))
	if err != nil {
		t.Fatalf("processResponseCreate() error = %v", err)
	}
	if turn.XModel != "gpt-4o" {
		t.Fatalf("turn.XModel = %q, want gpt-4o", turn.XModel)
	}
	if turn.YModel != "gpt-4.1" {
		t.Fatalf("turn.YModel = %q, want gpt-4.1", turn.YModel)
	}
	if got := gjson.GetBytes(turn.Payload, "model").String(); got != "gpt-4.1" {
		t.Fatalf("forwarded payload model = %q, want gpt-4.1; payload=%s", got, turn.Payload)
	}
	if got, want := runtime.currentSessionHash(), stickySessionHash("session-keep"); got != want {
		t.Fatalf("websocket header affinity hash = %q, want %q", got, want)
	}
	if session.r.Header.Get("session-id") != "session-keep" || session.r.Header.Get("thread-id") != "thread-keep" || session.r.Header.Get("x-codex-window-id") != "thread-keep:0" {
		t.Fatal("model mapping changed websocket continuation identity")
	}
}

func TestResponsesWebsocketForwardsMappedModelPayload(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "ws-response-forward-mapper",
		email:     "ws-response-forward-mapper@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	user.ModelMapper["gpt-4o"] = "gpt-4.1"
	env.cacheUser(user)

	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upstream upgrade failed: %v", err)
			return
		}
		defer conn.Close()
		_, payload, err := conn.ReadMessage()
		if err == nil {
			received <- payload
		}
	}))
	defer upstream.Close()

	key := models.Key{ID: 5001, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1", CredentialFingerprint: "responses-mapping-test-generation"}
	rr, err := xload.NewRoundRobin(&key)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}
	env.p.ownerRoundRobins[1] = map[int]*xload.RoundRobin[models.Key]{1: rr}

	session := &wsSession{
		adapter:   openAIResponsesWSAdapter{},
		proxy:     env.p,
		r:         httptest.NewRequest("GET", "/v1/responses", nil),
		secretKey: "user-secret",
		user:      user,
		requestN:  1,
	}
	runtime := &openAIResponsesRuntime{
		session: session,
	}

	if err := runtime.openSession([]byte(`{"type":"response.create","model":"gpt-4o","input":"hi"}`), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("openSession() error = %v", err)
	}
	select {
	case payload := <-received:
		if got := gjson.GetBytes(payload, "model").String(); got != "gpt-4.1" {
			t.Fatalf("forwarded payload model = %q, want gpt-4.1; payload=%s", got, payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mapped upstream payload")
	}
	runtime.session.closeConnections()
}

func TestClassifyWSUpstreamPayloadFailureUsageLimit(t *testing.T) {
	payload := []byte(`{"type":"error","error":{"message":"You've hit your usage limit. Upgrade to Plus to continue using Codex.","type":"rate_limit_error"}}`)

	failure, ok := classifyWSUpstreamPayloadFailure(payload)
	if !ok {
		t.Fatal("expected payload to classify")
	}
	if !failure.Retryable {
		t.Fatalf("expected retryable failure, got %+v", failure)
	}
	if !failure.SleepKey {
		t.Fatalf("expected failure to sleep current key, got %+v", failure)
	}
	if failure.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected inferred status 429, got %+v", failure)
	}
}

func TestClassifyWSUpstreamPayloadFailureLegacyCodexUsageLimitMessage(t *testing.T) {
	payload := []byte(`{"type":"error","error":{"message":"You've hit your usage limit. To continue using Codexand get access to GPT-5.3-Codex, start a free trial ofPlus today (https://chatgpt.com/explore/plus), or tryagain at May 6th, 2026 4:00 AM."}}`)

	failure, ok := classifyWSUpstreamPayloadFailure(payload)
	if !ok {
		t.Fatal("expected legacy Codex usage-limit payload to classify")
	}
	if !failure.Retryable || !failure.SleepKey {
		t.Fatalf("expected retryable sleep-key failure, got %+v", failure)
	}
	if failure.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected inferred status 429, got %+v", failure)
	}
}

func TestClassifyWSUpstreamPayloadFailureResponseFailed429(t *testing.T) {
	payload := []byte(`{"type":"response.failed","response":{"error":{"message":"Too many requests","type":"rate_limit_error","code":"rate_limit_exceeded","status":429}}}`)

	failure, ok := classifyWSUpstreamPayloadFailure(payload)
	if !ok {
		t.Fatal("expected response.failed payload to classify")
	}
	if !failure.Retryable || !failure.SleepKey {
		t.Fatalf("expected retryable sleep-key failure, got %+v", failure)
	}
	if failure.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected status 429, got %+v", failure)
	}
}

func TestResponsesWebsocketFailedTerminalEmitsAuthoritativeUsageExactlyOnce(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 1)}
	session := &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}}
	turn := &wsResponsesTurn{
		RequestN:     1,
		UserSnapshot: user,
		StartedAt:    time.Now(),
	}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: session,
		current: turn,
	}
	payload := []byte(`{"type":"response.failed","response":{"id":"resp_failed","status":"failed","error":{"message":"invalid input","type":"invalid_request_error","status":400},"usage":{"input_tokens":99,"output_tokens":42}}}`)

	if _, err := runtime.onServerMessage(websocket.TextMessage, payload); err != nil {
		t.Fatalf("failed terminal handling error: %v", err)
	}
	select {
	case usage := <-proxy.usageChan:
		if usage.Prompt != 99 || usage.Completion != 42 {
			t.Fatalf("failed usage = %v/%v, want 99/42", usage.Prompt, usage.Completion)
		}
		if usage.StatusCode != http.StatusBadRequest || !usage.BillableUsage {
			t.Fatalf("failed usage status/billable = %d/%t, want 400/true", usage.StatusCode, usage.BillableUsage)
		}
	case <-time.After(time.Second):
		t.Fatal("authoritative failed usage was not emitted")
	}
	if _, err := runtime.onServerMessage(websocket.TextMessage, payload); err != nil {
		t.Fatalf("duplicate failed terminal handling error: %v", err)
	}
	select {
	case usage := <-proxy.usageChan:
		t.Fatalf("duplicate failed terminal emitted usage twice: %+v", usage)
	default:
	}
	if runtime.openTurn() != nil {
		t.Fatalf("failed terminal did not release active turn: %+v", runtime.openTurn())
	}
}

func TestResponsesWebsocketFailedTerminalWithoutUsableUsageDoesNotBill(t *testing.T) {
	for _, rawUsage := range []string{
		"",
		`,"usage":{}`,
		`,"usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}`,
		`,"usage":{"total_tokens":100}`,
		`,"usage":{"input_tokens":-1,"output_tokens":2}`,
	} {
		t.Run(rawUsage, func(t *testing.T) {
			user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
			proxy := &ProxyHandler{usageChan: make(chan Usage, 1)}
			turn := &wsResponsesTurn{RequestN: 1, UserSnapshot: user, StartedAt: time.Now()}
			runtime := &openAIResponsesRuntime{
				key:     &models.Key{},
				session: &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}},
				current: turn,
			}
			payload := []byte(`{"type":"response.failed","response":{"id":"resp_failed_empty","status":"failed","error":{"message":"invalid input","type":"invalid_request_error","status":400}` + rawUsage + `}}`)

			if _, err := runtime.onServerMessage(websocket.TextMessage, payload); err != nil {
				t.Fatalf("failed terminal handling error: %v", err)
			}
			select {
			case usage := <-proxy.usageChan:
				t.Fatalf("unusable/missing failed usage was billed: %+v", usage)
			default:
			}
			if runtime.openTurn() != nil {
				t.Fatalf("failed terminal did not release active turn: %+v", runtime.openTurn())
			}
		})
	}
}

func TestResponsesWebsocketFailedTerminalAcceptsPositiveAuthoritativeQueryUsage(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 1)}
	turn := &wsResponsesTurn{RequestN: 1, UserSnapshot: user, StartedAt: time.Now()}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}},
		current: turn,
	}
	payload := []byte(`{"type":"response.failed","response":{"id":"resp_failed_query","error":{"message":"search failed","status":502},"usage":{"input_tokens":0,"output_tokens":0,"num_search_queries":2}}}`)

	if _, err := runtime.onServerMessage(websocket.TextMessage, payload); err != nil {
		t.Fatalf("failed terminal handling error: %v", err)
	}
	select {
	case usage := <-proxy.usageChan:
		if usage.QueryN != 2 || usage.StatusCode != http.StatusBadGateway || !usage.BillableUsage {
			t.Fatalf("query-only failed usage = %+v", usage)
		}
	case <-time.After(time.Second):
		t.Fatal("positive query-only usage was not emitted")
	}
}

// An account failure ends the session without forwarding the upstream error
// (Codex would treat a usage limit as final) so the client reconnects; usage
// the failed response reported is still billed.
func TestResponsesWebsocketAccountFailureBillsUsageAndClosesForReconnect(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 1)}
	turn := &wsResponsesTurn{RequestN: 1, UserSnapshot: user, StartedAt: time.Now()}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}},
		current: turn,
	}
	payload := []byte(`{"type":"response.failed","response":{"id":"resp_limited","error":{"message":"usage limit reached","type":"usage_limit_reached","status":429},"usage":{"input_tokens":12,"output_tokens":3}}}`)

	outcome, err := runtime.onServerMessage(websocket.TextMessage, payload)
	if err != nil || outcome.Forward != nil || len(outcome.EmitToClient) != 1 || string(outcome.EmitToClient[0].Payload) != string(wsReconnectClose.Payload) {
		t.Fatalf("account failure = %+v, %v; want only the reconnect close", outcome, err)
	}
	select {
	case usage := <-proxy.usageChan:
		if usage.Prompt != 12 || usage.Completion != 3 || usage.StatusCode != http.StatusTooManyRequests || !usage.BillableUsage {
			t.Fatalf("failed response usage = %+v", usage)
		}
	case <-time.After(time.Second):
		t.Fatal("the failed response's authoritative usage was not billed")
	}
	if runtime.openTurn() != nil {
		t.Fatal("the failed turn stayed open")
	}
}

func TestClassifyWSUpstreamPayloadFailurePrefersCanonicalStatusAndPreservesMetadata(t *testing.T) {
	payload := []byte(`{"type":"error","status":429,"status_code":503,"error":{"message":"limit reached","type":"rate_limit_error","code":"usage_limit_reached","status":400,"plan_type":"pro","resets_at":1738888888},"headers":{"retry-after":"12","x-ratelimit-remaining-requests":15,"set-cookie":"secret=1"}}`)

	failure, ok := classifyWSUpstreamPayloadFailure(payload)
	if !ok {
		t.Fatal("expected canonical wrapped error to classify")
	}
	if failure.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want top-level 429", failure.StatusCode)
	}
	if failure.ErrorFields["plan_type"] != "pro" || failure.ErrorFields["resets_at"] != float64(1738888888) {
		t.Fatalf("error metadata was not preserved: %#v", failure.ErrorFields)
	}
	if failure.Headers["retry-after"] != "12" || failure.Headers["x-ratelimit-remaining-requests"] != float64(15) {
		t.Fatalf("rate-limit headers were not preserved: %#v", failure.Headers)
	}
	if _, leaked := failure.Headers["set-cookie"]; leaked {
		t.Fatalf("sensitive response header leaked: %#v", failure.Headers)
	}
}

func TestClassifyWSUpstreamPayloadFailureAcceptsTopLevelStatusCodeAlias(t *testing.T) {
	payload := []byte(`{"type":"error","status_code":403,"error":{"message":"forbidden","type":"invalid_request_error","status":429}}`)

	failure, ok := classifyWSUpstreamPayloadFailure(payload)
	if !ok {
		t.Fatal("expected status_code wrapped error to classify")
	}
	if failure.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want top-level status_code 403", failure.StatusCode)
	}
}

func TestEncodeWSErrorEventDetailsEmitsCanonicalAndLegacyStatus(t *testing.T) {
	payload := encodeWSErrorEventDetails(wsErrorEvent{
		Message: "limit reached",
		Type:    "rate_limit_error",
		Code:    "usage_limit_reached",
		Status:  http.StatusTooManyRequests,
		ErrorFields: map[string]interface{}{
			"plan_type": "pro",
			"resets_at": 1738888888,
		},
		Headers: map[string]interface{}{
			"Retry-After": "12",
			"Set-Cookie":  "secret=1",
		},
	})

	if got := int(gjson.GetBytes(payload, "status").Int()); got != http.StatusTooManyRequests {
		t.Fatalf("top-level status = %d, want 429; payload=%s", got, payload)
	}
	if got := int(gjson.GetBytes(payload, "error.status").Int()); got != http.StatusTooManyRequests {
		t.Fatalf("legacy nested status = %d, want 429; payload=%s", got, payload)
	}
	if got := gjson.GetBytes(payload, "error.plan_type").String(); got != "pro" {
		t.Fatalf("plan_type = %q, want pro; payload=%s", got, payload)
	}
	if got := gjson.GetBytes(payload, "headers.retry-after").String(); got != "12" {
		t.Fatalf("retry-after = %q, want 12; payload=%s", got, payload)
	}
	if gjson.GetBytes(payload, "headers.set-cookie").Exists() {
		t.Fatalf("sensitive header leaked; payload=%s", payload)
	}
}

func TestResponsesWebsocketInitialConnectFailoverUpToThirdKey(t *testing.T) {
	oldSingleMode := conf.SingleMode
	oldAttempts := wsResponsesInitialConnectAttempts
	conf.SingleMode = true
	wsResponsesInitialConnectAttempts = 3
	defer func() {
		conf.SingleMode = oldSingleMode
		wsResponsesInitialConnectAttempts = oldAttempts
	}()

	badUpstream1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "try later", http.StatusServiceUnavailable)
	}))
	defer badUpstream1.Close()

	badUpstream2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "try later", http.StatusServiceUnavailable)
	}))
	defer badUpstream2.Close()

	goodUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("good upstream upgrade failed: %v", err)
			return
		}
		defer conn.Close()
		time.Sleep(50 * time.Millisecond)
	}))
	defer goodUpstream.Close()

	key1 := models.Key{ID: 2001, OID: 1, Level: 1, Status: true, Provider: badUpstream1.URL, SecretKey: "key-1"}
	key2 := models.Key{ID: 2002, OID: 1, Level: 1, Status: true, Provider: badUpstream2.URL, SecretKey: "key-2"}
	key3 := models.Key{ID: 2003, OID: 1, Level: 1, Status: true, Provider: goodUpstream.URL, SecretKey: "key-3"}
	rr, err := xload.NewRoundRobin(&key1, &key2, &key3)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}
	rr.SetNextPosition(0)

	proxy := &ProxyHandler{
		local:            repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{1: {1: rr}},
		usage:            repo.NewUsage(conf.SingleMode),
		usageChan:        make(chan Usage, 32),
		userChan:         make(chan userItem, 32),
		timers:           map[string]map[uint]*time.Timer{},
		stickyEnabled:    true,
		date:             time.Now().Format(conf.DateFormat),
		month:            time.Now().Format(conf.MonthFormat),
	}
	user := &models.User{
		ID:           1,
		OID:          1,
		Name:         "ws-failover-user",
		Role:         0,
		Status:       true,
		Requests:     1,
		VirtualLevel: 1,
	}
	proxy.userCache.Store(uint(1), user)
	session := &wsSession{
		adapter:   openAIResponsesWSAdapter{},
		proxy:     proxy,
		r:         httptest.NewRequest("GET", "/v1/responses", nil),
		secretKey: "user-secret",
		user:      user,
		requestN:  1,
	}
	runtime := &openAIResponsesRuntime{
		session: session,
	}

	if err := runtime.openSession([]byte(`{"type":"response.create","input":"hi"}`), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("expected failover to reach third key, got %v", err)
	}
	if conn, key := runtime.session.serverConn, runtime.key; conn == nil || key == nil || key.ID != key3.ID {
		t.Fatalf("expected websocket to connect via third key %d, got key=%v conn=%v", key3.ID, key, conn)
	}
	runtime.session.closeConnections()

	if !proxy.local.Exists(keyOwnerLocalKey(key1.ID)) {
		t.Fatalf("expected first failed key %d to be marked for sleep", key1.ID)
	}
	if !proxy.local.Exists(keyOwnerLocalKey(key2.ID)) {
		t.Fatalf("expected second failed key %d to be marked for sleep", key2.ID)
	}
}

func TestResponsesWebsocketTracksTurnLifecycleFromServerEvents(t *testing.T) {
	session := &wsSession{
		proxy:    &ProxyHandler{usageChan: make(chan Usage, 1)},
		user:     &models.User{ID: 1, OID: 1, Status: true},
		requestN: 1,
	}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: session,
		current: &wsResponsesTurn{RequestN: 1, XModel: "gpt-5", YModel: "gpt-5"},
	}

	outcome, err := runtime.onServerMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_123","model":"gpt-5"}}`))
	if err != nil {
		t.Fatalf("onPassthroughServerMessage(response.created) failed: %v", err)
	}
	if outcome.Forward == nil {
		t.Fatal("expected response.created to be forwarded")
	}
	if runtime.openTurn() == nil {
		t.Fatal("expected active turn to remain tracked after response.created")
	}

	outcome, err = runtime.onServerMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_123","model":"gpt-5","usage":{"input_tokens":5,"output_tokens":7}}}`))
	if err != nil {
		t.Fatalf("onPassthroughServerMessage(response.completed) failed: %v", err)
	}
	if outcome.Forward == nil {
		t.Fatal("expected response.completed to be forwarded")
	}
	if runtime.openTurn() != nil {
		t.Fatal("expected active turn to be cleared after response.completed")
	}
}

func TestResponsesWebsocketResponseCreatedUpdatesModel(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		current: &wsResponsesTurn{RequestN: 1},
	}

	runtime.noteResponse([]byte(`{"type":"response.created","response":{"id":"resp_123","model":"gpt-5.5"}}`))

	if runtime.openTurn().YModel != "gpt-5.5" || runtime.openTurn().XModel != "gpt-5.5" {
		t.Fatalf("model fields = x:%q y:%q, want gpt-5.5", runtime.openTurn().XModel, runtime.openTurn().YModel)
	}
}

func TestResponsesWebsocketFinalizeTurnSupportsNestedUsageEnvelope(t *testing.T) {
	turn := &wsResponsesTurn{
		RequestN:      1,
		XModel:        "gpt-5",
		YModel:        "gpt-5",
		StartedAt:     time.Now().Add(-time.Second),
		FundingSource: models.FundingSourceAuto,
	}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: &wsSession{user: &models.User{ID: 1, OID: 1, Status: true}, secretKey: "user-secret"},
		current: turn,
	}

	body := map[string]interface{}{
		"response": map[string]interface{}{"id": "resp_nested_usage", "model": "gpt-5"},
		"data": map[string]interface{}{
			"response": map[string]interface{}{
				"usage":  map[string]interface{}{"input_tokens": 11.0, "output_tokens": 4.0},
				"output": []interface{}{map[string]interface{}{"type": "web_search_call", "id": "search_1"}},
			},
		},
	}
	usage, ok := runtime.finalizeTurn(body)
	if !ok {
		t.Fatal("expected nested usage terminal to finalize")
	}
	if usage.Prompt != 11 || usage.Completion != 4 || usage.QueryN != 1 {
		t.Fatalf("nested websocket usage = %+v", usage)
	}
}

func TestResponsesWebsocketDirectTerminalClosesUnboundTurnOnce(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	turn := &wsResponsesTurn{RequestN: 1, UserSnapshot: user, StartedAt: time.Now()}
	runtime := &openAIResponsesRuntime{
		key:     &models.Key{},
		session: &wsSession{proxy: &ProxyHandler{}, user: user, secretKey: "user-secret"},
		current: turn,
	}

	// Some upstreams send a terminal without response.created first.
	if _, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{"id": "resp_direct", "usage": map[string]interface{}{"input_tokens": 1.0}},
	}); !ok || runtime.openTurn() != nil {
		t.Fatalf("direct terminal did not close the unbound turn: ok=%v current=%+v", ok, runtime.openTurn())
	}
	if _, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{"id": "resp_direct"},
	}); ok {
		t.Fatal("a repeated direct terminal was billed again")
	}
}

func TestResponsesWebsocketFinalizeTurnUsesAdmissionUserSnapshot(t *testing.T) {
	admittedUser := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	mutableSessionUser := &models.User{ID: 1, OID: 1, Status: true, Rates: 9, Factor: 9}
	turn := &wsResponsesTurn{
		RequestN:     1,
		XModel:       "gpt-5.4",
		YModel:       "gpt-5.4",
		UserSnapshot: admittedUser,
		StartedAt:    time.Now(),
	}
	runtime := &openAIResponsesRuntime{
		session: &wsSession{user: mutableSessionUser, secretKey: "user-secret"},
		key:     &models.Key{ID: 9, Level: 10},
		current: turn,
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{"id": "resp_snapshot", "usage": map[string]interface{}{"input_tokens": 1.0}},
	})
	if !ok {
		t.Fatal("expected turn to finalize")
	}
	if usage.User != admittedUser || usage.User.Rates != 1 || usage.User.Factor != 1 {
		t.Fatalf("usage used mutable session user instead of admitted snapshot: %+v", usage.User)
	}
	if usage.Level != 10 {
		t.Fatalf("usage level = %d, want actual key level 10", usage.Level)
	}
}

// Later requests of a session go to its one upstream connection and are billed
// at that connection's key level.
func TestResponsesWebsocketLaterRequestReusesSessionConnection(t *testing.T) {
	oldSingleMode := conf.SingleMode
	conf.SingleMode = true
	defer func() { conf.SingleMode = oldSingleMode }()

	received := make(chan []byte, 2)
	dials := make(chan struct{}, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upstream upgrade failed: %v", err)
			return
		}
		dials <- struct{}{}
		defer conn.Close()
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- payload
		}
	}))
	defer upstream.Close()

	key := &models.Key{ID: 9100, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	rr, err := xload.NewRoundRobin(key)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}
	proxy := &ProxyHandler{
		local:            repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{1: {1: rr}},
		usage:            repo.NewUsage(conf.SingleMode),
		usageChan:        make(chan Usage, 32),
		userChan:         make(chan userItem, 32),
		timers:           map[string]map[uint]*time.Timer{},
		stickyEnabled:    true,
		date:             time.Now().Format(conf.DateFormat),
		month:            time.Now().Format(conf.MonthFormat),
	}
	user := &models.User{ID: 1, OID: 1, Name: "ws-reuse-user", Status: true, Requests: 1, VirtualLevel: 1}
	proxy.userCache.Store(uint(1), user)
	session := &wsSession{
		adapter:   openAIResponsesWSAdapter{},
		proxy:     proxy,
		r:         httptest.NewRequest("GET", "/v1/responses", nil),
		secretKey: "user-secret",
		user:      user,
		requestN:  1,
	}
	runtime := &openAIResponsesRuntime{session: session}
	if err := runtime.openSession([]byte(`{"type":"response.create","input":"first"}`), time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("openSession() error = %v", err)
	}
	defer session.closeConnections()
	conn := session.serverConn
	if _, ok := runtime.finalizeTurn(map[string]interface{}{"response": map[string]interface{}{"id": "resp_1"}}); !ok {
		t.Fatal("first turn did not finalize")
	}

	second := []byte(`{"type":"response.create","service_tier":"priority","previous_response_id":"resp_1","input":"second"}`)
	outcome, err := runtime.onClientMessage(websocket.TextMessage, second)
	if err != nil || outcome.Forward != nil || len(outcome.EmitToClient) != 0 {
		t.Fatalf("second request = %+v, %v; want it written by the hook", outcome, err)
	}
	if session.serverConn != conn {
		t.Fatal("the session replaced its upstream connection")
	}
	for i, want := range []string{"first", "second"} {
		select {
		case payload := <-received:
			if got := gjson.GetBytes(payload, "input").String(); got != want {
				t.Fatalf("upstream payload %d input = %q, want %q", i+1, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for upstream payload %d", i+1)
		}
	}
	if len(dials) != 1 {
		t.Fatalf("upstream dials = %d, want 1", len(dials))
	}
	turn := runtime.openTurn()
	if turn == nil || turn.RequestedSpeed != billingSpeedFast {
		t.Fatalf("open turn = %+v, want the second request at fast speed", turn)
	}
	if usage := runtime.newTurnUsage(turn); usage.Level != key.Level {
		t.Fatalf("usage level = %d, want the session key level %d", usage.Level, key.Level)
	}
}

func TestResponsesWebsocketFinalizeTurnDoesNotCountDeclaredWebSearchToolWithoutOutputCall(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		key: &models.Key{},
		session: &wsSession{
			user:      &models.User{ID: 1, OID: 1, Status: true},
			secretKey: "user-secret",
		},
		current: &wsResponsesTurn{
			RequestN:      1,
			XModel:        "gpt-5.4",
			YModel:        "gpt-5.4",
			StartedAt:     time.Now().Add(-time.Second),
			FundingSource: models.FundingSourceAuto,
		},
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{
			"id":    "resp_warmup",
			"model": "gpt-5.4",
			"tools": []interface{}{
				map[string]interface{}{"type": "web_search_preview"},
			},
			"usage": map[string]interface{}{
				"input_tokens":  5.0,
				"output_tokens": 0.0,
			},
		},
	})
	if !ok {
		t.Fatal("expected finalizeTurn to return usage")
	}
	if usage.QueryN != 0 {
		t.Fatalf("expected declared web_search tool without output call to keep QueryN at 0, got %v", usage.QueryN)
	}
}

func TestResponsesWebsocketFinalizeTurnCountsWebSearchOutputItems(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		key: &models.Key{},
		session: &wsSession{
			user:      &models.User{ID: 1, OID: 1, Status: true},
			secretKey: "user-secret",
		},
		current: &wsResponsesTurn{
			RequestN:      1,
			XModel:        "gpt-5.4",
			YModel:        "gpt-5.4",
			StartedAt:     time.Now().Add(-time.Second),
			FundingSource: models.FundingSourceAuto,
		},
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{
			"id":    "resp_search",
			"model": "gpt-5.4",
			"output": []interface{}{
				map[string]interface{}{"type": "web_search_call", "id": "ws_1"},
				map[string]interface{}{"type": "message", "id": "msg_1"},
				map[string]interface{}{"type": "web_search_call", "id": "ws_2"},
			},
			"tools": []interface{}{
				map[string]interface{}{"type": "web_search_preview"},
			},
			"usage": map[string]interface{}{
				"input_tokens":  5.0,
				"output_tokens": 7.0,
			},
		},
	})
	if !ok {
		t.Fatal("expected finalizeTurn to return usage")
	}
	if usage.QueryN != 2 {
		t.Fatalf("expected QueryN to match actual web_search_call output items, got %v", usage.QueryN)
	}
}

func TestResponsesWebsocketFinalizeTurnDoesNotCountDeclaredFileSearchToolWithoutOutputCall(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		key: &models.Key{},
		session: &wsSession{
			user:      &models.User{ID: 1, OID: 1, Status: true},
			secretKey: "user-secret",
		},
		current: &wsResponsesTurn{
			RequestN:      1,
			XModel:        "gpt-5.4",
			YModel:        "gpt-5.4",
			StartedAt:     time.Now().Add(-time.Second),
			FundingSource: models.FundingSourceAuto,
		},
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{
			"id":    "resp_file_declared",
			"model": "gpt-5.4",
			"tools": []interface{}{
				map[string]interface{}{"type": "file_search"},
			},
			"usage": map[string]interface{}{
				"input_tokens":  5.0,
				"output_tokens": 0.0,
			},
		},
	})
	if !ok {
		t.Fatal("expected finalizeTurn to return usage")
	}
	if usage.Find != 0 {
		t.Fatalf("expected declared file_search tool without output call to keep Find at 0, got %v", usage.Find)
	}
}

func TestResponsesWebsocketFinalizeTurnCountsFileSearchOutputItems(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		key: &models.Key{},
		session: &wsSession{
			user:      &models.User{ID: 1, OID: 1, Status: true},
			secretKey: "user-secret",
		},
		current: &wsResponsesTurn{
			RequestN:      1,
			XModel:        "gpt-5.4",
			YModel:        "gpt-5.4",
			StartedAt:     time.Now().Add(-time.Second),
			FundingSource: models.FundingSourceAuto,
		},
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{
			"id":    "resp_file_search",
			"model": "gpt-5.4",
			"output": []interface{}{
				map[string]interface{}{"type": "file_search_call", "id": "fs_1"},
				map[string]interface{}{"type": "message", "id": "msg_1"},
				map[string]interface{}{"type": "file_search_call", "id": "fs_2"},
			},
			"tools": []interface{}{
				map[string]interface{}{"type": "file_search"},
			},
			"usage": map[string]interface{}{
				"input_tokens":  5.0,
				"output_tokens": 7.0,
			},
		},
	})
	if !ok {
		t.Fatal("expected finalizeTurn to return usage")
	}
	if usage.Find != 2 {
		t.Fatalf("expected Find to match actual file_search_call output items, got %v", usage.Find)
	}
}

func TestResponsesWebsocketFinalizeTurnAddsImageGenerationCost(t *testing.T) {
	runtime := &openAIResponsesRuntime{
		key: &models.Key{},
		session: &wsSession{
			user:      &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1},
			secretKey: "user-secret",
		},
		current: &wsResponsesTurn{
			RequestN:      1,
			XModel:        "gpt-5.5",
			YModel:        "gpt-5.5",
			StartedAt:     time.Now().Add(-time.Second),
			FundingSource: models.FundingSourceAuto,
			Payload:       []byte(`{"model":"gpt-5.5","input":"draw","tools":[{"type":"image_generation","quality":"high","size":"1024x1536"}]}`),
		},
	}

	usage, ok := runtime.finalizeTurn(map[string]interface{}{
		"response": map[string]interface{}{
			"id":    "resp_image",
			"model": "gpt-5.5",
			"output": []interface{}{
				map[string]interface{}{"type": "image_generation_call", "id": "ig_1", "result": "Zm9v"},
			},
			"usage": map[string]interface{}{
				"input_tokens":  5.0,
				"output_tokens": 7.0,
			},
		},
	})
	if !ok {
		t.Fatal("expected finalizeTurn to return usage")
	}
	requireFloatEqual(t, "image_count", usage.ImageN, 1)
	wantToolTokens := estimateGPTImage2OutputTokens("high", "1024x1536")
	requireFloatEqual(t, "image_generation_output_tokens", usage.CompletionDetails["image_generation_output_tokens"], wantToolTokens)
	imagePricing := getEffectivePricing(0).ChatPricing["gpt-image-2"]
	wantImageCost := wantToolTokens * imagePricing.OutputImage * imagePricing.Rates / 1000000
	if math.Abs(usage.ImageCost-wantImageCost) > 1e-9 {
		t.Fatalf("image generation cost = %.8f, want %.8f", usage.ImageCost, wantImageCost)
	}
}

func TestNormalizeWSUpstreamFailureDefaults(t *testing.T) {
	failure := normalizeWSUpstreamFailure(wsUpstreamFailure{
		Retryable: true,
	})
	if failure.CloseCode != websocket.CloseTryAgainLater {
		t.Fatalf("expected retryable failures to default to 1013, got %+v", failure)
	}
	if failure.Type != "server_error" {
		t.Fatalf("expected retryable failures to default to server_error, got %+v", failure)
	}
	if failure.Message == "" {
		t.Fatalf("expected failure message to be populated, got %+v", failure)
	}
}

func TestShouldLogWSErrorIgnoresResponsesStopSession(t *testing.T) {
	if shouldLogWSError(errStopResponsesWSSession) {
		t.Fatal("expected sentinel stop error to be suppressed")
	}
	if shouldLogWSError(fmt.Errorf("wrapped: %w", errStopResponsesWSSession)) {
		t.Fatal("expected wrapped sentinel stop error to be suppressed")
	}
}

func TestShouldLogWSErrorIgnoresMessageTooBigClose(t *testing.T) {
	err := &websocket.CloseError{Code: websocket.CloseMessageTooBig, Text: "message too big"}
	if shouldLogWSError(err) {
		t.Fatal("expected websocket close 1009 to be suppressed")
	}
}

func TestResponsesRetryCloseReasonTrimmed(t *testing.T) {
	message := strings.Repeat("x", 256)
	reason := trimWSCloseReason(message)
	if len(reason) > 120 {
		t.Fatalf("expected trimmed close reason, got len=%d", len(reason))
	}
	if reason == "" {
		t.Fatal("expected non-empty close reason")
	}
}

func Example_trimWSCloseReason() {
	fmt.Println(trimWSCloseReason("upstream failed"))
	// Output: upstream failed
}

// A client event that names a field the proxy reads twice, or under another
// letter case, is answered with an error event and not forwarded, and so is a
// binary frame that is not a UTF-8 JSON event: the proxy must read what the
// upstream decoder reads.
func TestResponsesWebsocketRefusesAmbiguousEvents(t *testing.T) {
	wide := func(width int) string {
		var out []byte
		for _, c := range []byte(`{"type":"response.create","model":"gpt-5.5","service_tier":"priority"}`) {
			out = append(out, c)
			out = append(out, make([]byte, width-1)...)
		}
		return string(out)
	}
	runtime := &openAIResponsesRuntime{}
	for _, frame := range []struct {
		messageType int
		payload     string
	}{
		{websocket.TextMessage, wide(2)},
		{websocket.BinaryMessage, wide(4)},
		{websocket.TextMessage, `{"type":"response.create","model":"","MODEL":"gpt-expensive","input":"hi"}`},
		{websocket.TextMessage, `{"type":"session.update","TYPE":"response.create","model":"gpt-expensive"}`},
		{websocket.TextMessage, `{"type":"response.create","model":"gpt-5.5","service_tier":"default","service_tier":"priority"}`},
		{websocket.BinaryMessage, "\xff\xfe{\x00}\x00"},
	} {
		outcome, err := runtime.onClientMessage(frame.messageType, []byte(frame.payload))
		if err != nil || outcome.Forward != nil || len(outcome.EmitToClient) != 1 ||
			gjson.GetBytes(outcome.EmitToClient[0].Payload, "error.code").String() != "invalid_request" {
			t.Fatalf("frame %q: outcome %+v, err %v; want one invalid_request error event", frame.payload, outcome, err)
		}
	}
}
