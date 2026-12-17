package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xsi/internal/xload"
	"xsi/models"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

// responsesRelayTest serves the real Responses adapter behind a test server,
// relaying to fake upstreams, and connects clients to it as Codex would.
type responsesRelayTest struct {
	env   *handlerTestEnv
	proxy *ProxyHandler
	user  *models.User
}

func newResponsesRelayTest(t *testing.T, keys ...*models.Key) *responsesRelayTest {
	t.Helper()
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:   "ws-relay-user",
		email:  "ws-relay-user@example.com",
		pid:    1,
		oid:    1,
		dna:    ".1.",
		rates:  1,
		level:  1,
		gear:   1,
		factor: 1,
		tpd:    1000000,
	})
	env.cacheUser(user)
	rr, err := xload.NewRoundRobin(keys...)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}
	rr.SetNextPosition(0)
	env.p.ownerRoundRobins[1] = map[int]*xload.RoundRobin[models.Key]{1: rr}
	// Sessions are handed request number 1, as if allocated from this counter.
	env.p.requestN = 1
	return &responsesRelayTest{env: env, proxy: env.p, user: user}
}

func (rt *responsesRelayTest) dial(t *testing.T) (*websocket.Conn, <-chan struct{}) {
	t.Helper()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		rt.proxy.handleWebSocketProxy(w, r, "user-secret", rt.user, 1, time.Now(), openAIResponsesWSAdapter{}, nil)
	}))
	t.Cleanup(server.Close)
	client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/v1/responses", http.Header{"User-Agent": {"codex_cli_rs/test"}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	_ = client.SetReadDeadline(time.Now().Add(10 * time.Second))
	return client, done
}

// readUntil returns the event types the client received up to and including
// the first event of type last.
func readUntil(t *testing.T, client *websocket.Conn, last string) []string {
	t.Helper()
	var types []string
	for {
		_, payload, err := client.ReadMessage()
		if err != nil {
			t.Fatalf("client read after %v: %v", types, err)
		}
		eventType := gjson.GetBytes(payload, "type").String()
		types = append(types, eventType)
		if eventType == last {
			return types
		}
	}
}

func sendEvent(t *testing.T, client *websocket.Conn, event string) {
	t.Helper()
	if err := client.WriteMessage(websocket.TextMessage, []byte(event)); err != nil {
		t.Fatalf("client write %s: %v", event, err)
	}
}

func expectCloseCode(t *testing.T, client *websocket.Conn, code int) {
	t.Helper()
	_, payload, err := client.ReadMessage()
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != code {
		t.Fatalf("client got %q, %v; want only close %d", payload, err, code)
	}
}

func nextUsage(t *testing.T, proxy *ProxyHandler) Usage {
	t.Helper()
	select {
	case usage := <-proxy.usageChan:
		return usage
	case <-time.After(2 * time.Second):
		t.Fatal("no usage was emitted")
		return Usage{}
	}
}

func expectNoUsage(t *testing.T, proxy *ProxyHandler) {
	t.Helper()
	select {
	case usage := <-proxy.usageChan:
		t.Fatalf("unexpected usage: %+v", usage)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestResponsesWebsocketRelaysASessionOverOneUpstreamConnection(t *testing.T) {
	var dials atomic.Int32
	received := make(chan []byte, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		dials.Add(1)
		defer conn.Close()
		for i, id := range []string{"resp_1", "resp_2"} {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- payload
			model := gjson.GetBytes(payload, "model").String()
			input := fmt.Sprint(10 * (i + 1))
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"`+id+`","model":"`+model+`"}}`))
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"hello"}`))
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"`+id+`","model":"`+model+`","usage":{"input_tokens":`+input+`,"output_tokens":3}}}`))
		}
		_, _, _ = conn.ReadMessage()
	}))
	defer upstream.Close()

	key := &models.Key{ID: 9601, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	test.user.ModelMapper["gpt-4o"] = "gpt-4.1"
	test.user.ModelMapper["gpt-4o-mini"] = "gpt-4.1-mini"
	test.env.cacheUser(test.user)
	client, done := test.dial(t)

	sendEvent(t, client, `{"type":"response.create","model":"gpt-4o","input":"first"}`)
	if got := readUntil(t, client, "response.completed"); strings.Join(got, ",") != "response.created,response.output_text.delta,response.completed" {
		t.Fatalf("first turn events = %v", got)
	}
	sendEvent(t, client, `{"type":"response.create","model":"gpt-4o-mini","previous_response_id":"resp_1","input":"second"}`)
	readUntil(t, client, "response.completed")

	for i, want := range []struct{ input, model string }{{"first", "gpt-4.1"}, {"second", "gpt-4.1-mini"}} {
		payload := <-received
		if gjson.GetBytes(payload, "input").String() != want.input || gjson.GetBytes(payload, "model").String() != want.model {
			t.Fatalf("upstream request %d = %s, want input %q for %s", i+1, payload, want.input, want.model)
		}
	}
	first, second := nextUsage(t, test.proxy), nextUsage(t, test.proxy)
	if first.UsageSource != usageSourceUpstream || first.Prompt != 10 || first.XModel != "gpt-4o" || first.YModel != "gpt-4.1" || first.Level != key.Level {
		t.Fatalf("first turn usage = %+v", first)
	}
	if second.UsageSource != usageSourceUpstream || second.Prompt != 20 || second.XModel != "gpt-4o-mini" || second.YModel != "gpt-4.1-mini" || second.RequestN == first.RequestN {
		t.Fatalf("second turn usage = %+v (first request %d)", second, first.RequestN)
	}
	if dials.Load() != 1 {
		t.Fatalf("upstream dials = %d, want one connection for the session", dials.Load())
	}
	_ = client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the session did not end after the client left")
	}
	expectNoUsage(t, test.proxy)
}

// A usage limit on a continuation cannot move to another key inside YAI: the
// referenced response lives on the upstream connection. YAI closes without
// forwarding the error, which Codex would treat as final, so the client
// reconnects with the full history; the key sleeps, so the reconnect is served
// by another one.
func TestResponsesWebsocketAccountLimitOnContinuationClosesForReconnect(t *testing.T) {
	keys := make(chan string, 2)
	limitedClosed := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		keys <- r.Header.Get("Authorization")
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_1"}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":10,"output_tokens":3}}}`))
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","status":429,"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","plan_type":"plus","resets_at":1900000000}}`))
		_, _, _ = conn.ReadMessage()
		close(limitedClosed)
	}))
	defer upstream.Close()

	keyA := &models.Key{ID: 9611, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-a"}
	keyB := &models.Key{ID: 9612, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-b"}
	test := newResponsesRelayTest(t, keyA, keyB)
	client, done := test.dial(t)

	sendEvent(t, client, `{"type":"response.create","input":"first"}`)
	readUntil(t, client, "response.completed")
	sendEvent(t, client, `{"type":"response.create","previous_response_id":"resp_1","input":"second"}`)
	expectCloseCode(t, client, websocket.CloseTryAgainLater)

	select {
	case <-limitedClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("the upstream connection stayed open")
	}
	<-done
	limitedKey, otherKey := keyA, "Bearer key-b"
	if <-keys == "Bearer key-b" {
		limitedKey, otherKey = keyB, "Bearer key-a"
	}
	if !test.proxy.local.Exists(keyOwnerLocalKey(limitedKey.ID)) {
		t.Fatalf("key %d hit its usage limit but was not put to sleep", limitedKey.ID)
	}
	if usage := nextUsage(t, test.proxy); usage.Prompt != 10 {
		t.Fatalf("first turn usage = %+v", usage)
	}
	// The rejected continuation is recorded without charge.
	if usage := nextUsage(t, test.proxy); usage.UsageSource != usageSourceUnavailable || usage.Prompt != 0 || usage.Completion != 0 {
		t.Fatalf("rejected turn usage = %+v, want an unavailable record", usage)
	}
	expectNoUsage(t, test.proxy)

	// Codex reconnects with the full history; the session dials the other key.
	reconnect, _ := test.dial(t)
	sendEvent(t, reconnect, `{"type":"response.create","input":"first second"}`)
	readUntil(t, reconnect, "response.completed")
	if got := <-keys; got != otherKey {
		t.Fatalf("reconnect used %q, want %q", got, otherKey)
	}
}

// Codex drops the socket on Esc. The upstream connection is closed at once and
// the cut turn settles from what was observed, as on HTTP.
func TestResponsesWebsocketClientLeavingClosesUpstreamAndSettlesOnce(t *testing.T) {
	streaming := make(chan struct{})
	upstreamClosed := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_1"}}`))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.output_text.delta","delta":"`+strings.Repeat("x", 400)+`"}`))
		close(streaming)
		_, _, _ = conn.ReadMessage()
		close(upstreamClosed)
	}))
	defer upstream.Close()

	key := &models.Key{ID: 9621, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	client, done := test.dial(t)

	sendEvent(t, client, `{"type":"response.create","input":"hello"}`)
	readUntil(t, client, "response.output_text.delta")
	<-streaming
	_ = client.UnderlyingConn().Close()

	select {
	case <-upstreamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("the upstream kept generating after the client left")
	}
	<-done
	usage := nextUsage(t, test.proxy)
	if usage.UsageSource != usageSourceEstimated || usage.Completion != 100 {
		t.Fatalf("cut turn usage = %+v, want 100 estimated output tokens", usage)
	}
	expectNoUsage(t, test.proxy)
}

func TestResponsesWebsocketRefusesSteeringAndKeepsTheSession(t *testing.T) {
	received := make(chan []byte, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, payload, err := conn.ReadMessage()
			if err != nil {
				return
			}
			received <- payload
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.completed","response":{"id":"resp_`+gjson.GetBytes(payload, "input").String()+`"}}`))
		}
	}))
	defer upstream.Close()

	key := &models.Key{ID: 9631, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	client, _ := test.dial(t)

	sendEvent(t, client, `{"type":"response.create","input":"one"}`)
	readUntil(t, client, "response.completed")
	sendEvent(t, client, `{"type":"response.steer","previous_response_id":"resp_one","input":[{"type":"input_text","text":"more"}]}`)
	_, payload, err := client.ReadMessage()
	if err != nil || gjson.GetBytes(payload, "type").String() != "error" || gjson.GetBytes(payload, "error.message").String() != "response.steer is not supported." {
		t.Fatalf("steering answer = %s, %v", payload, err)
	}
	sendEvent(t, client, `{"type":"response.create","input":"two"}`)
	readUntil(t, client, "response.completed")

	for _, want := range []string{"one", "two"} {
		if payload := <-received; gjson.GetBytes(payload, "type").String() != "response.create" || gjson.GetBytes(payload, "input").String() != want {
			t.Fatalf("upstream received %s, want request %q", payload, want)
		}
	}
	select {
	case payload := <-received:
		t.Fatalf("steering reached the upstream: %s", payload)
	default:
	}
}

func TestResponsesWebsocketFirstEventMustCreateAResponse(t *testing.T) {
	var dials atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
	}))
	defer upstream.Close()

	key := &models.Key{ID: 9641, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	client, _ := test.dial(t)

	sendEvent(t, client, `{"type":"response.interrupt","response_id":"resp_1"}`)
	_, payload, err := client.ReadMessage()
	if err != nil || gjson.GetBytes(payload, "type").String() != "error" {
		t.Fatalf("first event answer = %s, %v", payload, err)
	}
	expectCloseCode(t, client, websocket.ClosePolicyViolation)
	if dials.Load() != 0 {
		t.Fatalf("upstream dials = %d, want none before a response.create", dials.Load())
	}
}

func TestResponsesWebsocketUnreachableUpstreamClosesForReconnect(t *testing.T) {
	var dials atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		http.Error(w, "try later", http.StatusServiceUnavailable)
	}))
	defer upstream.Close()

	keyA := &models.Key{ID: 9651, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-a"}
	keyB := &models.Key{ID: 9652, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-b"}
	test := newResponsesRelayTest(t, keyA, keyB)
	client, _ := test.dial(t)

	sendEvent(t, client, `{"type":"response.create","input":"hello"}`)
	expectCloseCode(t, client, websocket.CloseTryAgainLater)
	if dials.Load() != 2 {
		t.Fatalf("upstream dials = %d, want each key of the pool tried once", dials.Load())
	}
	expectNoUsage(t, test.proxy)
}

// openTurn returns the turn whose response has not ended.
func (rt *openAIResponsesRuntime) openTurn() *wsResponsesTurn {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.current
}

func relayTestRuntime(proxy *ProxyHandler, user *models.User) *openAIResponsesRuntime {
	return &openAIResponsesRuntime{key: &models.Key{}, session: &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}}}
}

func relayTestTurn(requestN int64, model string, user *models.User) *wsResponsesTurn {
	return &wsResponsesTurn{
		RequestN: requestN, XModel: model, YModel: model, UserSnapshot: user, StartedAt: time.Now(),
		Payload: []byte(`{"type":"response.create","model":"` + model + `","input":"hi"}`),
	}
}

func serverEvent(t *testing.T, rt *openAIResponsesRuntime, event string) {
	t.Helper()
	if _, err := rt.onServerMessage(websocket.TextMessage, []byte(event)); err != nil {
		t.Fatalf("server event %s: %v", event, err)
	}
}

// A connection runs one response at a time: a second request is refused,
// not admitted, while the first is open.
func TestResponsesWebsocketRefusesARequestWhileAResponseIsOpen(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	rt := relayTestRuntime(&ProxyHandler{}, user)
	open := relayTestTurn(1, "model-a", user)
	rt.current = open
	outcome, err := rt.onClientMessage(websocket.TextMessage, []byte(`{"type":"response.create","input":"two"}`))
	if err != nil || outcome.Forward != nil || len(outcome.EmitToClient) != 1 || gjson.GetBytes(outcome.EmitToClient[0].Payload, "type").String() != "error" {
		t.Fatalf("second request = %+v, %v; want an error event", outcome, err)
	}
	if rt.openTurn() != open || rt.acceptedTurns != 0 {
		t.Fatal("the refused request was admitted")
	}
}

func TestResponsesWebsocketBillsEachResponseOnce(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 4)}
	rt := relayTestRuntime(proxy, user)
	for i, terminal := range []string{"response.completed", "response.cancelled"} {
		event := `{"type":"` + terminal + `","response":{"id":"resp_a","usage":{"input_tokens":10,"output_tokens":1}}}`
		rt.current = relayTestTurn(int64(i+1), "model-a", user)
		serverEvent(t, rt, event)
		serverEvent(t, rt, event)
		if usage := nextUsage(t, proxy); usage.RequestN != int64(i+1) || usage.Prompt != 10 {
			t.Fatalf("%s usage = %+v", terminal, usage)
		}
		expectNoUsage(t, proxy)
	}
}

// An error event does not end the turn: a terminal that follows it still bills
// the response, and without one the session end settles it.
func TestResponsesWebsocketErrorLeavesTheTurnToItsTerminal(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 4)}
	rt := relayTestRuntime(proxy, user)
	rt.current = relayTestTurn(1, "model-a", user)
	serverEvent(t, rt, `{"type":"response.created","response":{"id":"resp_1"}}`)
	serverEvent(t, rt, `{"type":"response.output_text.delta","delta":"twelve bytes"}`)
	outcome, err := rt.onServerMessage(websocket.TextMessage, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"Invalid request"}}`))
	if err != nil || outcome.Forward == nil || rt.openTurn() == nil {
		t.Fatalf("error event = %+v, %v; want it forwarded with the turn still open", outcome, err)
	}
	expectNoUsage(t, proxy)
	serverEvent(t, rt, `{"type":"response.failed","response":{"id":"resp_1","error":{"message":"failed","status":400},"usage":{"input_tokens":111,"output_tokens":33}}}`)
	if usage := nextUsage(t, proxy); usage.UsageSource != usageSourceUpstream || usage.Prompt != 111 || usage.Completion != 33 {
		t.Fatalf("failed response usage = %+v, want its authoritative usage", usage)
	}

	rt.current = relayTestTurn(2, "model-a", user)
	serverEvent(t, rt, `{"type":"response.created","response":{"id":"resp_2"}}`)
	serverEvent(t, rt, `{"type":"response.output_text.delta","delta":"twelve bytes"}`)
	serverEvent(t, rt, `{"type":"error","status":500,"error":{"type":"server_error","message":"boom"}}`)
	rt.settleOpenTurn()
	if usage := nextUsage(t, proxy); usage.RequestN != 2 || usage.UsageSource != usageSourceEstimated || usage.Completion != 3 {
		t.Fatalf("cut response usage = %+v, want 3 estimated output tokens", usage)
	}
	expectNoUsage(t, proxy)
}

// An account failure ends the session without dropping the turn: content it
// already delivered is settled.
func TestResponsesWebsocketAccountErrorAfterContentSettlesTheTurn(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 4)}
	rt := relayTestRuntime(proxy, user)
	rt.current = relayTestTurn(1, "model-a", user)
	serverEvent(t, rt, `{"type":"response.created","response":{"id":"resp_1"}}`)
	serverEvent(t, rt, `{"type":"response.output_text.delta","delta":"twelve bytes"}`)
	outcome, err := rt.onServerMessage(websocket.TextMessage, []byte(`{"type":"error","status":429,"error":{"type":"usage_limit_reached","message":"The usage limit has been reached"}}`))
	if err != nil || outcome.Forward != nil || len(outcome.EmitToClient) != 1 || outcome.EmitToClient[0].MessageType != websocket.CloseMessage {
		t.Fatalf("account error = %+v, %v; want only the reconnect close", outcome, err)
	}
	rt.settleOpenTurn()
	if usage := nextUsage(t, proxy); usage.UsageSource != usageSourceEstimated || usage.Completion != 3 {
		t.Fatalf("interrupted turn usage = %+v, want 3 estimated output tokens", usage)
	}
}

func TestResponsesWebsocketLaterEventUpdatesServedModelAndTier(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 2)}
	rt := relayTestRuntime(proxy, user)
	rt.current = relayTestTurn(1, "requested-model", user)
	serverEvent(t, rt, `{"type":"response.created","response":{"id":"resp_1"}}`)
	serverEvent(t, rt, `{"type":"response.in_progress","response":{"id":"resp_1","model":"served-model","service_tier":"ultrafast"}}`)
	serverEvent(t, rt, `{"type":"response.output_text.delta","delta":"twelve bytes"}`)
	rt.settleOpenTurn()
	if usage := nextUsage(t, proxy); usage.YModel != "served-model" || usage.ResponseSpeed != billingSpeedUltrafast {
		t.Fatalf("settled usage model/tier = %q/%q, want served-model/ultrafast", usage.YModel, usage.ResponseSpeed)
	}
}

func TestReadResponsesEventRefusesARepeatedPreviousResponseID(t *testing.T) {
	if _, _, reject := readResponsesEvent(websocket.TextMessage, []byte(`{"type":"response.create","previous_response_id":"a","previous_response_id":"b"}`)); reject == "" {
		t.Fatal("a repeated previous_response_id was accepted")
	}
}

// Upstream frames are read, and their hooks run, while a slow client still
// holds an earlier frame: usage that already arrived is never stuck behind it.
func TestWSRelayProcessesUpstreamEventsWhileTheClientIsSlow(t *testing.T) {
	clientConn, clientPeer := newShutdownTestWebSocketPair(t)
	serverConn, serverPeer := newShutdownTestWebSocketPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &wsSession{ctx: ctx, cancel: cancel, clientConn: clientConn, serverConn: serverConn}
	seen := make(chan string, 4)
	done := make(chan error, 1)
	go func() {
		done <- session.runRelay(ctx, wsRelayHooks{OnServerMessage: func(kind int, payload []byte) (wsRelayOutcome, error) {
			seen <- gjson.GetBytes(payload, "type").String()
			return wsRelayOutcome{Forward: &wsFrame{MessageType: kind, Payload: payload}}, nil
		}}, time.Minute)
	}()

	if err := serverPeer.WriteMessage(websocket.TextMessage, bigRelayTestEvent()); err != nil {
		t.Fatal(err)
	}
	if err := serverPeer.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.done"}`)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"audio", "response.done"} {
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("hook saw %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("hook never saw %q while the client was slow", want)
		}
	}
	_ = clientPeer.Close()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not stop")
	}
}

// bigRelayTestEvent is incompressible and far larger than the socket buffers:
// a relay writing it to a client that reads nothing blocks on it.
func bigRelayTestEvent() []byte {
	noise := make([]byte, 12<<20)
	random := rand.New(rand.NewPCG(1, 2))
	for i := range noise {
		noise[i] = byte(random.Uint32())
	}
	return []byte(`{"type":"audio","data":"` + base64.StdEncoding.EncodeToString(noise)[:12<<20] + `"}`)
}

// When the upstream closes, a slow client still gets the frames read before the
// close, then the upstream's close code, even if it sends an event (Codex
// interrupts this way) after the upstream is gone.
func TestWSRelayDeliversReadFramesBeforeTheUpstreamClose(t *testing.T) {
	clientConn, clientPeer := newShutdownTestWebSocketPair(t)
	serverConn, serverPeer := newShutdownTestWebSocketPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &wsSession{ctx: ctx, cancel: cancel, clientConn: clientConn, serverConn: serverConn}
	done := make(chan error, 1)
	go func() { done <- session.runRelay(ctx, wsRelayHooks{}, time.Minute) }()

	for _, event := range [][]byte{bigRelayTestEvent(), []byte(`{"type":"response.completed"}`)} {
		if err := serverPeer.WriteMessage(websocket.TextMessage, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := serverPeer.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "later")); err != nil {
		t.Fatal(err)
	}
	// The relay answers the close once it has read everything before it.
	_ = serverPeer.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := serverPeer.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseTryAgainLater) {
		t.Fatalf("upstream got %v, want the relay's close", err)
	}
	sendEvent(t, clientPeer, `{"type":"response.interrupt","response_id":"resp_1"}`)

	_ = clientPeer.SetReadDeadline(time.Now().Add(10 * time.Second))
	for _, want := range []string{"audio", "response.completed"} {
		if _, payload, err := clientPeer.ReadMessage(); err != nil || gjson.GetBytes(payload, "type").String() != want {
			t.Fatalf("client got %.40q, %v; want %s", payload, err, want)
		}
	}
	expectCloseCode(t, clientPeer, websocket.CloseTryAgainLater)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not stop")
	}
}

func TestResponsesWebsocketEmptyPoolClosesForReconnect(t *testing.T) {
	key := &models.Key{ID: 9681, OID: 1, Level: 2, Status: true, Provider: "http://127.0.0.1:1", SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	test.proxy.ownerRoundRobins[1] = map[int]*xload.RoundRobin[models.Key]{2: test.proxy.ownerRoundRobins[1][1]}
	client, _ := test.dial(t)
	sendEvent(t, client, `{"type":"response.create","input":"hello"}`)
	expectCloseCode(t, client, websocket.CloseTryAgainLater)
}

// A handshake rejected for the request itself is reported after one dial;
// only an account failure moves on to another key.
func TestResponsesWebsocketRequestFailureAtHandshakeIsReported(t *testing.T) {
	var dials atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dials.Add(1)
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer upstream.Close()
	keyA := &models.Key{ID: 9691, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-a"}
	keyB := &models.Key{ID: 9692, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-b"}
	test := newResponsesRelayTest(t, keyA, keyB)
	client, _ := test.dial(t)
	sendEvent(t, client, `{"type":"response.create","input":"hello"}`)
	_, payload, err := client.ReadMessage()
	if err != nil || gjson.GetBytes(payload, "type").String() != "error" || gjson.GetBytes(payload, "status").Int() != http.StatusBadRequest {
		t.Fatalf("handshake failure answer = %s, %v", payload, err)
	}
	if dials.Load() != 1 {
		t.Fatalf("upstream dials = %d, want 1", dials.Load())
	}
}

func TestClassifyWSUpstreamConnectFailureTreatsADisabledKeyAsAccountFailure(t *testing.T) {
	if failure := classifyWSUpstreamConnectFailure(&wsUpstreamDialError{StatusCode: http.StatusForbidden, Err: errors.New("forbidden")}); failure.Retryable {
		t.Fatalf("a plain 403 = %+v, want it reported", failure)
	}
	if failure := classifyWSUpstreamConnectFailure(&wsUpstreamDialError{StatusCode: http.StatusForbidden, Err: errors.New("forbidden"), KeyDisabled: true}); !failure.Retryable {
		t.Fatalf("a 403 that disabled the key = %+v, want another key tried", failure)
	}
}

// One deadline bounds the session from its first read: a dial that would
// outlive it is abandoned and the request is never sent.
func TestResponsesWebsocketDialCannotOutliveTheSession(t *testing.T) {
	old := wsMaxConnDuration
	wsMaxConnDuration = 300 * time.Millisecond
	defer func() { wsMaxConnDuration = old }()
	received := make(chan []byte, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(time.Second)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		if _, payload, err := conn.ReadMessage(); err == nil {
			received <- payload
		}
	}))
	defer upstream.Close()
	key := &models.Key{ID: 9701, OID: 1, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "key-1"}
	test := newResponsesRelayTest(t, key)
	client, _ := test.dial(t)
	sendEvent(t, client, `{"type":"response.create","input":"hello"}`)
	expectCloseCode(t, client, websocket.CloseTryAgainLater)
	select {
	case payload := <-received:
		t.Fatalf("the request was sent after the session deadline: %s", payload)
	case <-time.After(2 * time.Second):
	}
}
