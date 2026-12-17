package handler

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/models"
)

func settleTestUsageWithPrior(t *testing.T, request, response string, prior *sessionUsagePrior) Usage {
	t.Helper()
	usage := Usage{
		XModel: "gpt-6.1-sol", YModel: "gpt-6.1-sol", User: &models.User{Rates: 1, Factor: 7},
		StatusCode: http.StatusOK, Stream: true, sessionPrior: prior,
		PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{},
	}
	rw := &responseWriter{header: http.Header{"Content-Type": {"text/event-stream"}}}
	rw.streamTracker = newSSEUsageTracker()
	rw.streamTracker.WriteChunk([]byte(response))
	got, err := calculateChatUsage(rw, true, []byte(request), []byte(response), &usage)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSettleDistrustsZeroUsageNextToDeliveredOutput(t *testing.T) {
	text := strings.Repeat("hello world ", 10) // 120 bytes -> 30 tokens
	deltas := strings.Repeat("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello world \"}\n\n", 10)
	for _, tc := range []struct {
		name, response string
		stream         bool
	}{
		{"responses stream", deltas + "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n", true},
		{"chat chunks cut", strings.Repeat("data: {\"choices\":[{\"delta\":{\"content\":\"hello world \"}}],\"usage\":{\"prompt_tokens\":0,\"completion_tokens\":0,\"total_tokens\":0}}\n\n", 10), true},
		{"json", `{"output":[{"type":"message","content":[{"type":"output_text","text":"` + text + `"}]}],"usage":{"input_tokens":0,"output_tokens":0}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := fallbackTestUsage(t, `{"input":"`+strings.Repeat("x", 400)+`"}`, tc.response, tc.stream)
			if usage.UsageSource != usageSourceEstimated || usage.Prompt != 100 || usage.Completion != 30 || fallbackTestCharge(&usage) <= 0 {
				t.Fatalf("zero usage next to delivered output was trusted: %+v", usage)
			}
			if usage.FallbackReason != "zero_usage_with_output" {
				t.Fatalf("reason = %q", usage.FallbackReason)
			}
		})
	}
}

func TestSettleUsesSessionPriorForInterruptedRequests(t *testing.T) {
	prior := &sessionUsagePrior{Input: 200000, Cached: 180000, Output: 3000, Model: "gpt-6.1-sol", At: time.Now()}
	acknowledged := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\"}}\n\n"
	delta := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n"
	fullHistory := `{"input":"` + strings.Repeat("x", 4000) + `"}` // 1000 text tokens

	usage := settleTestUsageWithPrior(t, fullHistory, acknowledged+delta, prior)
	if usage.Prompt != 200000 || usage.PromptDetails["cached_tokens"] != 200000 || usage.Completion != 2 ||
		usage.UsageSource != usageSourceEstimated || usage.FallbackReason != "stream_interrupted/session" {
		t.Fatalf("full-history resend = %+v", usage)
	}

	// An incremental websocket continuation only carries the new items.
	continuation := `{"previous_response_id":"r0","input":"` + strings.Repeat("x", 400) + `"}`
	usage = settleTestUsageWithPrior(t, continuation, acknowledged, prior)
	if usage.Prompt != 203100 || usage.PromptDetails["cached_tokens"] != 200000 || usage.Completion != 0 {
		t.Fatalf("continuation = %+v", usage)
	}

	// Without cache evidence in the session, nothing is priced as cached.
	uncached := *prior
	uncached.Cached = 0
	usage = settleTestUsageWithPrior(t, fullHistory, acknowledged+delta, &uncached)
	if _, ok := usage.PromptDetails["cached_tokens"]; ok || usage.Prompt != 200000 {
		t.Fatalf("uncached prior = %+v", usage)
	}

	// The prior turns a full-price guess into the cached price the provider bills.
	withPrior := settleTestUsageWithPrior(t, fullHistory, acknowledged+delta, prior)
	textOnly := settleTestUsageWithPrior(t, `{"input":"`+strings.Repeat("x", 800000)+`"}`, acknowledged+delta, nil)
	if textOnly.Prompt != 200000 || fallbackTestCharge(&withPrior) >= fallbackTestCharge(&textOnly)/5 {
		t.Fatalf("session prior charge %v, text-only charge %v", fallbackTestCharge(&withPrior), fallbackTestCharge(&textOnly))
	}
}

func TestSettlePrewarmAndCompactionWithoutUsage(t *testing.T) {
	completed := func(output string) string {
		return "data: {\"type\":\"response.created\",\"response\":{\"id\":\"w\"}}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"w\",\"status\":\"completed\",\"output\":" + output + "}}\n\n"
	}
	usage := fallbackTestUsage(t, `{"type":"response.create","generate":false,"input":"`+strings.Repeat("x", 400)+`"}`, completed("[]"), true)
	if usage.UsageSource != usageSourceUnavailable || usage.FallbackReason != "prewarm" || fallbackTestCharge(&usage) != 0 {
		t.Fatalf("prewarm without usage = %+v", usage)
	}

	// Remote compaction returns only an encrypted item. The provider still read
	// the whole history, so a completed response without usage bills its input.
	compaction := `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"` + strings.Repeat("x", 400) + `"}]},{"type":"compaction_trigger"}]}`
	usage = fallbackTestUsage(t, compaction, completed(`[{"type":"compaction","encrypted_content":"`+strings.Repeat("E", 50000)+`"}]`), true)
	if usage.UsageSource != usageSourceEstimated || usage.Prompt != 100 || usage.Completion != 0 || usage.FallbackReason != "missing_usage" {
		t.Fatalf("compaction without usage = %+v", usage)
	}
}

func TestSettleEstimatesOutputOfInterruptedClaudeStream(t *testing.T) {
	start := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":50000,\"output_tokens\":1}}}\n\n"
	deltas := strings.Repeat("data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello world \"}}\n\n", 100)
	usage := fallbackTestUsage(t, `{"messages":[{"role":"user","content":"hi"}]}`, start+deltas, true)
	if usage.Prompt != 50000 || usage.Completion != 300 || usage.UsageSource != usageSourceEstimated || usage.FallbackReason != "stream_interrupted" {
		t.Fatalf("interrupted Claude stream = %+v", usage)
	}
	if _, estimatedInput := usage.PromptDetails["estimated_tokens"]; estimatedInput || usage.CompletionDetails["estimated_tokens"] != 300 {
		t.Fatalf("estimate markers = %v / %v", usage.PromptDetails, usage.CompletionDetails)
	}

	// A completed stream keeps the provider's final count.
	finished := start + deltas + "data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":280}}\n\ndata: {\"type\":\"message_stop\"}\n\n"
	usage = fallbackTestUsage(t, `{"messages":[{"role":"user","content":"hi"}]}`, finished, true)
	if usage.Prompt != 50000 || usage.Completion != 280 || usage.UsageSource != usageSourceUpstream {
		t.Fatalf("completed Claude stream = %+v", usage)
	}
}

func TestCodexRequestKindAndCompactionDetection(t *testing.T) {
	if got := codexRequestKind(`{"turn_id":"t","request_kind":"compaction"}`); got != "compaction" {
		t.Fatalf("request kind = %q", got)
	}
	if got := codexRequestKind("not json"); got != "" {
		t.Fatalf("invalid metadata kind = %q", got)
	}
	if got := codexRequestKindFromPayload([]byte(`{"client_metadata":{"x-codex-turn-metadata":"{\"request_kind\":\"prewarm\"}"}}`)); got != "prewarm" {
		t.Fatalf("websocket request kind = %q", got)
	}
	if !isCompactionRequest("", []byte(`{"input":[{"type":"message"},{"type":"compaction_trigger"}]}`)) ||
		isCompactionRequest("turn", []byte(`{"input":[{"type":"message"}]}`)) || !isCompactionRequest("compaction", nil) {
		t.Fatal("compaction detection")
	}
	if !isPrewarmRequest("", []byte(`{"generate":false}`)) || isPrewarmRequest("", []byte(`{"generate":true}`)) || isPrewarmRequest("", []byte(`{}`)) {
		t.Fatal("prewarm detection")
	}
}

func TestSessionUsageStoreKeepsOnlyAuthoritativeUsage(t *testing.T) {
	p := &ProxyHandler{sessionUsage: newSessionUsageStore(time.Minute, 10)}
	key := sessionUsageKey(7, "hash")
	upstream := Usage{sessionKey: key, UsageSource: usageSourceUpstream, inputUsageKnown: true, Prompt: 1000, Completion: 50,
		YModel: "m", StatusCode: http.StatusOK, PromptDetails: map[string]float64{"cached_tokens": 900}, startedAt: time.Now()}
	p.rememberSessionUsage(&upstream)
	if got := p.sessionUsage.lookup(key, "m", time.Now()); got == nil || got.Input != 1000 || got.Cached != 900 || got.Output != 50 {
		t.Fatalf("prior = %+v", got)
	}
	estimated := upstream
	estimated.UsageSource, estimated.Prompt = usageSourceEstimated, 5
	p.rememberSessionUsage(&estimated)
	if got := p.sessionUsage.lookup(key, "m", time.Now()); got == nil || got.Input != 1000 {
		t.Fatalf("estimate replaced the prior: %+v", got)
	}
	if got := p.sessionUsage.lookup(key, "other-model", time.Now()); got != nil {
		t.Fatalf("prior crossed models: %+v", got)
	}
	if got := p.sessionUsage.lookup(key, "m", time.Now().Add(2*time.Minute)); got != nil {
		t.Fatalf("expired prior used: %+v", got)
	}
	p.rememberSessionUsage(&upstream)
	compaction := upstream
	compaction.compaction = true
	p.rememberSessionUsage(&compaction)
	if got := p.sessionUsage.lookup(key, "m", time.Now()); got != nil {
		t.Fatalf("prior survived a compaction: %+v", got)
	}
	if sessionUsageKey(0, "hash") != "" || sessionUsageKey(7, "") != "" {
		t.Fatal("anonymous session key")
	}
	for i := 0; i < 50; i++ {
		p.sessionUsage.record(fmt.Sprintf("k%d", i), sessionUsagePrior{Input: 1, At: time.Now()}, time.Now())
	}
	if size := len(p.sessionUsage.entries); size > 10 {
		t.Fatalf("store grew to %d entries", size)
	}
	if usageSessionHash("s", "thread-a") == usageSessionHash("s", "thread-b") || usageSessionHash("s", "") != "s" || usageSessionHash("", "t") != "" {
		t.Fatal("thread scoping")
	}
}

func TestNoteEstimatedUsageAlertsOncePerUserDay(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)

	p := &ProxyHandler{}
	usage := Usage{User: &models.User{ID: 9, Name: "u"}, UsageSource: usageSourceEstimated, Date: "2026-10-11", YModel: "gpt-6.1-sol"}
	p.noteEstimatedUsage(&usage, 60, 1000)
	p.noteEstimatedUsage(&usage, 60, 1000) // 120 estimated, 12% of the day
	if strings.Contains(logs.String(), "UsageEstimateAlert") {
		t.Fatalf("alerted below the share threshold: %s", logs.String())
	}
	p.noteEstimatedUsage(&usage, 200, 1000) // 320 estimated, 32%
	p.noteEstimatedUsage(&usage, 200, 1000)
	upstream := usage
	upstream.UsageSource = usageSourceUpstream
	p.noteEstimatedUsage(&upstream, 900, 1000)
	if count := strings.Count(logs.String(), "UsageEstimateAlert"); count != 1 {
		t.Fatalf("alerts = %d, want 1: %s", count, logs.String())
	}
	usage.Date = "2026-10-12"
	p.noteEstimatedUsage(&usage, 500, 600)
	if count := strings.Count(logs.String(), "UsageEstimateAlert"); count != 2 {
		t.Fatalf("alerts after a new day = %d, want 2", count)
	}
}

func TestSSEUsageTrackerRecoversFromUnterminatedNonJSONEvent(t *testing.T) {
	// A non-compliant upstream: a stray non-JSON data line and no blank lines.
	stream := "data: keep-alive\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":3}}}\n"
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(stream))
	usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !tracker.Apply(&usage) || usage.Prompt != 12 || usage.Completion != 3 || tracker.fallback.deltaBytes != 5 {
		t.Fatalf("usage after a stray data line = %+v (delta bytes %d)", usage, tracker.fallback.deltaBytes)
	}
}

func benchmarkSSEUsageTracker(b *testing.B, stream []byte, check func(Usage) bool) {
	b.SetBytes(int64(len(stream)))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tracker := newSSEUsageTracker()
		for start := 0; start < len(stream); start += 4096 {
			tracker.WriteChunk(stream[start:min(start+4096, len(stream))])
		}
		usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
		tracker.Apply(&usage)
		if !check(usage) {
			b.Fatalf("unexpected usage %+v", usage)
		}
	}
}

func BenchmarkSSEUsageTrackerResponsesStream(b *testing.B) {
	var stream strings.Builder
	stream.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"usage\":null}}\n\n")
	var output strings.Builder
	for i := 0; i < 2000; i++ {
		delta := fmt.Sprintf("token%03d ", i%1000)
		output.WriteString(delta)
		fmt.Fprintf(&stream, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"output_index\":1,\"content_index\":0,\"delta\":%q,\"sequence_number\":%d}\n\n", delta, i+2)
	}
	fmt.Fprintf(&stream, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":%q}]}],\"usage\":{\"input_tokens\":120000,\"input_tokens_details\":{\"cached_tokens\":110000},\"output_tokens\":4000}}}\n\n", output.String())
	benchmarkSSEUsageTracker(b, []byte(stream.String()), func(u Usage) bool { return u.Prompt == 120000 && u.Completion == 4000 })
}

func BenchmarkSSEUsageTrackerChatStream(b *testing.B) {
	var stream strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&stream, "data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"token%03d \"},\"finish_reason\":null}]}\n\n", i%1000)
	}
	stream.WriteString("data: {\"id\":\"c\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":900,\"completion_tokens\":4000,\"total_tokens\":4900}}\n\ndata: [DONE]\n\n")
	benchmarkSSEUsageTracker(b, []byte(stream.String()), func(u Usage) bool { return u.Prompt == 900 && u.Completion == 4000 })
}

func TestSettleKeepsFinalUsageThatArrivedBeforeTheEndMarker(t *testing.T) {
	deltas := strings.Repeat("data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello world \"}}\n\n", 100)
	start := "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":50000,\"output_tokens\":1}}}\n\n"
	// Final usage arrived, then the stream was cut before message_stop.
	usage := fallbackTestUsage(t, `{"messages":[{"role":"user","content":"hi"}]}`, start+deltas+"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":280}}\n\n", true)
	if usage.Prompt != 50000 || usage.Completion != 280 || usage.UsageSource != usageSourceUpstream {
		t.Fatalf("final Claude usage was replaced: %+v", usage)
	}
	// A failed response reports its final usage; content cannot override it.
	failed := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + strings.Repeat("x", 40) + "\"}\n\n" +
		"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"boom\"},\"usage\":{\"input_tokens\":30,\"output_tokens\":5}}}\n\n"
	usage = fallbackTestUsage(t, `{"input":"hi"}`, failed, true)
	if usage.Prompt != 30 || usage.Completion != 5 || usage.UsageSource != usageSourceUpstream {
		t.Fatalf("failed-response usage was replaced: %+v", usage)
	}
}

func TestSessionPriorCountsAnthropicCacheBesideInput(t *testing.T) {
	p := &ProxyHandler{sessionUsage: newSessionUsageStore(time.Minute, 10)}
	key := sessionUsageKey(7, "claude")
	claude := Usage{sessionKey: key, UsageSource: usageSourceUpstream, inputUsageKnown: true, Prompt: 100, Completion: 40, YModel: "claude",
		StatusCode: http.StatusOK, startedAt: time.Now(),
		CachedDetails: map[string]float64{"cache_read_input_tokens": 100000, "cache_creation_input_tokens": 500}}
	p.rememberSessionUsage(&claude)
	prior := p.sessionUsage.lookup(key, "claude", time.Now())
	if prior == nil || prior.Input != 100600 || prior.Cached != 100500 {
		t.Fatalf("Anthropic prior = %+v, want the whole context with its cached part", prior)
	}
	next := Usage{sessionPrior: prior, PromptDetails: map[string]float64{}}
	estimateChatInput(&next, []byte(`{"messages":[{"role":"user","content":"`+strings.Repeat("x", 400000)+`"}]}`))
	if next.Prompt != 100600 || next.PromptDetails["cached_tokens"] != 100600 {
		t.Fatalf("estimate after a Claude prior = %+v", next)
	}
}

func TestCompactionResetsThePriorAtAdmission(t *testing.T) {
	p := &ProxyHandler{sessionUsage: newSessionUsageStore(time.Minute, 10)}
	key := sessionUsageKey(7, "s")
	before := time.Now()
	p.sessionUsage.record(key, sessionUsagePrior{Input: 200000, Cached: 190000, Model: "m", At: before}, before)
	p.resetSessionUsageForCompaction(7, "s", "turn", nil, time.Now())
	if p.sessionUsage.lookup(key, "m", time.Now()) == nil {
		t.Fatal("an ordinary turn reset the prior")
	}
	resetAt := time.Now()
	p.resetSessionUsageForCompaction(7, "s", "", []byte(`{"input":[{"type":"compaction_trigger"}]}`), resetAt)
	if p.sessionUsage.lookup(key, "m", time.Now()) != nil {
		t.Fatal("prior survived a compaction request")
	}
	// Accounting of a request that started before the compaction arrives late.
	late := Usage{sessionKey: key, UsageSource: usageSourceUpstream, inputUsageKnown: true, Prompt: 210000, YModel: "m",
		StatusCode: http.StatusOK, startedAt: resetAt.Add(-time.Second), PromptDetails: map[string]float64{"cached_tokens": 1}}
	p.rememberSessionUsage(&late)
	if p.sessionUsage.lookup(key, "m", time.Now()) != nil {
		t.Fatal("a pre-compaction request restored the old prior")
	}
	fresh := late
	fresh.Prompt, fresh.startedAt = 2000, resetAt.Add(time.Second)
	p.rememberSessionUsage(&fresh)
	if got := p.sessionUsage.lookup(key, "m", time.Now()); got == nil || got.Input != 2000 {
		t.Fatalf("post-compaction prior = %+v", got)
	}
	// The compaction's own usage, accounted afterwards, never becomes a prior.
	compaction := late
	compaction.compaction, compaction.startedAt = true, resetAt
	p.rememberSessionUsage(&compaction)
	if got := p.sessionUsage.lookup(key, "m", time.Now()); got == nil || got.Input != 2000 {
		t.Fatalf("compaction usage disturbed the fresh prior: %+v", got)
	}
}

func TestSSEUsageTrackerKeepsUsageOfMultilineTerminalEvent(t *testing.T) {
	// The first data line ends with an inner '}' but the outer object closes on
	// the next data line.
	stream := "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":120000,\"output_tokens\":7}}\n" +
		"data: }\n\n"
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(stream))
	usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !tracker.Apply(&usage) || usage.Prompt != 120000 || usage.Completion != 7 {
		t.Fatalf("multi-line terminal usage lost: %+v", usage)
	}
}

func TestSettleGeminiJSONWithZeroCountsAndContent(t *testing.T) {
	response := `{"candidates":[{"content":{"parts":[{"text":"` + strings.Repeat("hello world ", 10) + `"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":0,"candidatesTokenCount":0,"totalTokenCount":0}}`
	usage := fallbackTestUsage(t, `{"contents":[{"parts":[{"text":"`+strings.Repeat("x", 400)+`"}]}]}`, response, false)
	if usage.UsageSource != usageSourceEstimated || usage.Prompt != 100 || usage.Completion != 30 {
		t.Fatalf("Gemini zero counts with content = %+v", usage)
	}
}

func TestSSEUsageTrackerJoinsEventsSplitAnywhere(t *testing.T) {
	// No line carries a complete object; the event ends at the blank line.
	stream := "data: {\"type\":\"response.completed\",\"response\":{\"metadata\":{}\n" +
		"data: ,\"usage\":{\"input_tokens\":120000,\"output_tokens\":7}}}\n\n"
	tracker := newSSEUsageTracker()
	for start := 0; start < len(stream); start += 5 {
		tracker.WriteChunk([]byte(stream[start:min(start+5, len(stream))]))
	}
	usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !tracker.Apply(&usage) || usage.Prompt != 120000 || usage.Completion != 7 {
		t.Fatalf("split terminal usage lost: %+v", usage)
	}
}

func TestImageGenerationResponseSettlesItsText(t *testing.T) {
	request := `{"model":"gpt-6.1-sol","input":"` + strings.Repeat("x", 400) + `","tools":[{"type":"image_generation","model":"gpt-image-2","quality":"low","size":"1024x1024"}]}`
	response := "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[" +
		"{\"type\":\"image_generation_call\",\"status\":\"completed\",\"result\":\"" + strings.Repeat("A", 1000) + "\"}," +
		"{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"" + strings.Repeat("hello world ", 10) + "\"}]}]}}\n\n"
	usage := fallbackTestUsage(t, request, response, true)
	if usage.CompletionDetails["image_count"] != 1 {
		t.Fatalf("image call not counted: %+v", usage.CompletionDetails)
	}
	if usage.UsageSource != usageSourceEstimated || usage.Prompt != 100 || usage.Completion != 30 {
		t.Fatalf("text of an image response was not settled: %+v", usage)
	}
}

func TestSessionPriorKeepsFullyCachedClaudePrompt(t *testing.T) {
	p := &ProxyHandler{sessionUsage: newSessionUsageStore(time.Minute, 10)}
	key := sessionUsageKey(7, "claude")
	cachedOnly := Usage{sessionKey: key, UsageSource: usageSourceUpstream, inputUsageKnown: true, Prompt: 0, Completion: 10, YModel: "claude",
		StatusCode: http.StatusOK, startedAt: time.Now(), CachedDetails: map[string]float64{"cache_read_input_tokens": 5000}}
	p.rememberSessionUsage(&cachedOnly)
	if prior := p.sessionUsage.lookup(key, "claude", time.Now()); prior == nil || prior.Input != 5000 || prior.Cached != 5000 {
		t.Fatalf("fully cached prompt prior = %+v", prior)
	}
}

func TestPrepareChatUsageUsesAdmissionTime(t *testing.T) {
	admitted := time.Now().Add(-time.Hour)
	r := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	r = r.WithContext(context.WithValue(r.Context(), contextDataKey, &ContextData{UsageSessionHash: "s", UsageStartedAt: admitted}))
	p := &ProxyHandler{sessionUsage: newSessionUsageStore(time.Minute, 10)}
	usage := Usage{User: &models.User{ID: 7}, ResponseTime: time.Second}
	p.prepareChatUsage(&usage, r, nil)
	if !usage.startedAt.Equal(admitted) || usage.sessionKey != sessionUsageKey(7, "s") {
		t.Fatalf("startedAt = %v, key = %q", usage.startedAt, usage.sessionKey)
	}
}

func TestSSEUsageTrackerBoundsEventsWithoutBlankLines(t *testing.T) {
	tracker := newSSEUsageTracker()
	line := []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"abc\"}\n")
	for i := 0; i < 100000; i++ { // one object per line, never a blank line
		tracker.WriteChunk(line)
		if len(tracker.eventBuf) > len(line) {
			t.Fatalf("event %d: buffer holds %d bytes", i, len(tracker.eventBuf))
		}
	}
	// Events are settled while streaming, not deferred to the end.
	if tracker.fallback.deltaBytes != 3*(100000-1) {
		t.Fatalf("delta bytes before settlement = %d", tracker.fallback.deltaBytes)
	}
	tracker.WriteChunk([]byte("data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":3}}}\n"))
	usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !tracker.Apply(&usage) || usage.Prompt != 12 || tracker.fallback.deltaBytes != 3*100000 {
		t.Fatalf("usage %+v, delta bytes %d", usage, tracker.fallback.deltaBytes)
	}

	// A run of unparsable lines without blank lines stays bounded too.
	garbage := newSSEUsageTracker()
	junk := []byte("data: not-json-" + strings.Repeat("x", 64<<10) + "\n")
	for i := 0; i < 2*sseEventBufferLimit/len(junk); i++ {
		garbage.WriteChunk(junk)
	}
	if len(garbage.eventBuf) > sseEventBufferLimit+len(junk) {
		t.Fatalf("garbage buffer grew to %d bytes", len(garbage.eventBuf))
	}
}

func TestSSEUsageTrackerKeepsLargeMultilineEvent(t *testing.T) {
	// A legitimate event whose first data line alone exceeds a megabyte.
	text := strings.Repeat("x", 2<<20)
	stream := "data: {\"type\":\"response.completed\",\"response\":{\"output_text\":\"" + text + "\"\n" +
		"data: ,\"usage\":{\"input_tokens\":120000,\"output_tokens\":7}}}\n\n"
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(stream))
	usage := Usage{PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{}}
	if !tracker.Apply(&usage) || usage.Prompt != 120000 || usage.Completion != 7 {
		t.Fatalf("large multi-line event lost its usage: %+v", usage)
	}
}

func TestSettlementLogSuffixAnnotatesOnlyInformativeUsage(t *testing.T) {
	for _, tc := range []struct {
		usage Usage
		want  string
	}{
		{Usage{}, ""},
		{Usage{UsageSource: usageSourceUpstream}, ""},
		{Usage{UsageSource: usageSourceUpstream, RequestKind: "turn"}, ""},
		{Usage{UsageSource: usageSourceUpstream, RequestKind: "prewarm"}, " RequestKind: prewarm"},
		{Usage{UsageSource: usageSourceEstimated, FallbackReason: "stream_interrupted/session", RequestKind: "turn"},
			" UsageSource: estimated UsageReason: stream_interrupted/session RequestKind: turn"},
		{Usage{UsageSource: usageSourceUnavailable, FallbackReason: "upstream_error"},
			" UsageSource: unavailable UsageReason: upstream_error RequestKind: -"},
	} {
		if got := usageLogSuffix(&tc.usage); got != tc.want {
			t.Fatalf("usageLogSuffix(%+v) = %q, want %q", tc.usage, got, tc.want)
		}
	}
}
