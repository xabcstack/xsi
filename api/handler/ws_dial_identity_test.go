package handler

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"xsi/models"

	"github.com/gorilla/websocket"
)

// A browser client of the OpenAI Realtime API carries its bearer credential in
// the subprotocol list. Against YAI that credential is the caller's own YAI
// key, so it must never be offered to the provider.
func TestUpstreamSubprotocolsDropsInsecureAPIKeyToken(t *testing.T) {
	t.Parallel()

	client := []string{"realtime", "openai-insecure-api-key.sk-yai-secret", "openai-beta.realtime-v1"}
	got := upstreamSubprotocols(client)

	want := []string{"realtime", "openai-beta.realtime-v1"}
	if len(got) != len(want) {
		t.Fatalf("upstreamSubprotocols() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("upstreamSubprotocols() = %v, want %v", got, want)
		}
	}
	for _, subprotocol := range got {
		if strings.Contains(subprotocol, "sk-yai-secret") {
			t.Fatalf("upstreamSubprotocols() leaked a credential: %q", subprotocol)
		}
	}

	if got := upstreamSubprotocols([]string{"OpenAI-Insecure-API-Key.SECRET"}); got != nil {
		t.Fatalf("upstreamSubprotocols() = %v, want nil for a credential-only list", got)
	}
	if got := upstreamSubprotocols(nil); got != nil {
		t.Fatalf("upstreamSubprotocols(nil) = %v, want nil", got)
	}
}

// A turn that was sent upstream but never saw its terminal event must be
// settled exactly once when the relay ends.
func TestSettleOpenTurnBillsItOnce(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 4)}
	session := &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}}

	payload := []byte(`{"type":"response.create","model":"gpt-5","input":"` + strings.Repeat("x", 400) + `"}`)
	runtime := &openAIResponsesRuntime{key: &models.Key{}, session: session, current: &wsResponsesTurn{
		RequestN:     7,
		XModel:       "gpt-5",
		YModel:       "gpt-5",
		UserSnapshot: user,
		StartedAt:    time.Now(),
		Payload:      payload,
	}}

	runtime.observe("response.output_text.delta", []byte(`{"type":"response.output_text.delta","delta":"`+strings.Repeat("x", 400)+`"}`))
	runtime.settleOpenTurn()

	select {
	case usage := <-proxy.usageChan:
		if usage.RequestN != 7 {
			t.Fatalf("settled RequestN = %d, want the open turn (7)", usage.RequestN)
		}
		if usage.Completion != 100 || usage.UsageSource != usageSourceEstimated {
			t.Fatalf("Completion/source = %v/%s, want 100 estimated text tokens", usage.Completion, usage.UsageSource)
		}
		if usage.Prompt <= 0 {
			t.Fatalf("Prompt = %v, want a request-body estimate > 0", usage.Prompt)
		}
		if usage.StatusCode != http.StatusOK || !usage.Stream {
			t.Fatalf("settled usage status/stream = %d/%t, want 200/true", usage.StatusCode, usage.Stream)
		}
	case <-time.After(time.Second):
		t.Fatal("the open turn was not settled")
	}
	if runtime.openTurn() != nil {
		t.Fatal("settlement did not clear the turn")
	}

	// Idempotent: a second settlement has nothing left to bill.
	runtime.settleOpenTurn()
	select {
	case usage := <-proxy.usageChan:
		t.Fatalf("second settlement billed again: %+v", usage)
	default:
	}
}

// A turn whose terminal event already billed it must not be settled again.
func TestSettleOpenTurnSkipsTurnsAlreadyFinalized(t *testing.T) {
	user := &models.User{ID: 1, OID: 1, Status: true, Rates: 1, Factor: 1}
	proxy := &ProxyHandler{usageChan: make(chan Usage, 4)}
	session := &wsSession{proxy: proxy, user: user, secretKey: "user-secret", adapter: openAIResponsesWSAdapter{}}
	runtime := &openAIResponsesRuntime{key: &models.Key{}, session: session, current: &wsResponsesTurn{
		RequestN:     1,
		UserSnapshot: user,
		StartedAt:    time.Now(),
		Payload:      []byte(`{"type":"response.create","input":"hi"}`),
	}}

	completed := []byte(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":5,"output_tokens":6}}}`)
	if _, err := runtime.onServerMessage(websocket.TextMessage, completed); err != nil {
		t.Fatalf("terminal handling error: %v", err)
	}
	<-proxy.usageChan // the authoritative usage

	runtime.settleOpenTurn()
	select {
	case usage := <-proxy.usageChan:
		t.Fatalf("finalized turn was settled a second time: %+v", usage)
	default:
	}
}

func TestSettleOpenTurnDoesNotBillTransportOnly(t *testing.T) {
	newRuntime := func() (*openAIResponsesRuntime, *ProxyHandler) {
		user := &models.User{ID: 1, Rates: 1, Factor: 1}
		proxy := &ProxyHandler{usageChan: make(chan Usage, 1)}
		return &openAIResponsesRuntime{
			key:     &models.Key{},
			session: &wsSession{proxy: proxy, user: user, adapter: openAIResponsesWSAdapter{}},
			current: &wsResponsesTurn{RequestN: 1, UserSnapshot: user, XModel: "gpt-6.1-sol", YModel: "gpt-6.1-sol", StartedAt: time.Now(),
				Payload: []byte(`{"input":"hello"}` + strings.Repeat(" ", 100000))},
		}, proxy
	}

	// Cut before the upstream acknowledged the turn: no model work, no charge.
	runtime, proxy := newRuntime()
	runtime.settleOpenTurn()
	usage := <-proxy.usageChan
	if usage.Prompt != 0 || usage.Completion != 0 || usage.UsageSource != usageSourceUnavailable || fallbackTestCharge(&usage) != 0 {
		t.Fatalf("unacknowledged websocket turn was billed: %+v", usage)
	}

	// Acknowledged, then cut before any output: the provider read the prompt,
	// so the request text is billable, but never framing or metadata bytes.
	runtime, proxy = newRuntime()
	runtime.observe("response.created", []byte(`{"type":"response.created","response":{"id":"r","metadata":"`+strings.Repeat("x", 120000)+`"}}`))
	runtime.settleOpenTurn()
	usage = <-proxy.usageChan
	if usage.Prompt != 2 || usage.Completion != 0 || usage.UsageSource != usageSourceEstimated || usage.FallbackReason != "stream_interrupted" {
		t.Fatalf("acknowledged websocket turn = %+v, want 2 estimated input tokens", usage)
	}
}
