package handler

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"xsi/models"
)

func fallbackTestUsage(t *testing.T, request, response string, stream bool) Usage {
	t.Helper()
	usage := Usage{
		XModel: "gpt-6.1-sol", YModel: "gpt-6.1-sol", User: &models.User{Rates: 1, Factor: 7},
		StatusCode: http.StatusOK, Stream: stream,
		PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}, CachedDetails: map[string]float64{},
	}
	rw := &responseWriter{header: http.Header{}}
	if stream {
		rw.header.Set("Content-Type", "text/event-stream")
		rw.streamTracker = newSSEUsageTracker()
		// Network fragmentation must not affect parsing or estimation.
		for start := 0; start < len(response); start += 7 {
			rw.streamTracker.WriteChunk([]byte(response[start:min(start+7, len(response))]))
		}
	}
	got, err := calculateChatUsage(rw, stream, []byte(request), []byte(response), &usage)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func fallbackTestCharge(usage *Usage) float64 {
	pricing := &EffectivePricing{ChatPricing: map[string]ChatModel{
		"gpt-6.1-sol": {InputText: 2, CachedText: 0.1, OutputText: 10, Rates: 1,
			ContextTiers: []ChatContextPricing{{InputThreshold: 272000, InputText: 4, CachedText: 0.2, OutputText: 15}}},
	}}
	cost, _, _ := calculateUsageCharge(usage, "gpt-6.1-sol", pricing)
	return cost
}

func TestChatFallbackDoesNotBillErrorsOrTransportBytes(t *testing.T) {
	request := `{"model":"gpt-6.1-sol","input":"hello","stream":true}` + strings.Repeat(" ", 40684680-53)
	for _, tc := range []struct {
		name, response string
		stream         bool
	}{
		{"stream error", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"failed\"},\"usage\":null}}\n\n: " + strings.Repeat("x", 117280) + "\n\n", true},
		{"json error", `{"error":{"message":"failed"}}`, false},
		{"json error text", `{"error":{"message":"failed"},"text":"diagnostic text","content":"debug info"}`, false},
		{"html", "<html>" + strings.Repeat("error", 25000) + "</html>", false},
		{"heartbeat", ": ping\n\ndata: [DONE]\n\n", true},
		{"empty array", `[]`, false},
		{"unknown json", `{"metadata":"` + strings.Repeat("x", 120000) + `"}`, false},
		{"truncated event", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"unfinished", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := fallbackTestUsage(t, request, tc.response, tc.stream)
			if usage.Prompt != 0 || usage.Completion != 0 || fallbackTestCharge(&usage) != 0 || usage.UsageSource != usageSourceUnavailable {
				t.Fatalf("unusable response was billed: %+v", usage)
			}
			// Unavailable usage also suppresses any per-call model price.
			cost, _, _ := calculateUsageCharge(&usage, usage.YModel, &EffectivePricing{ChatPricing: map[string]ChatModel{usage.YModel: {Call: 9, Rates: 1}}})
			if cost != 0 || usage.FallbackReason == "" {
				t.Fatalf("unavailable cost/reason = %v/%q", cost, usage.FallbackReason)
			}
		})
	}
}

func TestChatFallbackPreservesExplicitZeroAndAuthoritativeUsage(t *testing.T) {
	request := `{"input":"` + strings.Repeat("x", 10000) + `"}`
	for _, stream := range []bool{false, true} {
		for _, counts := range []struct{ input, output, cache int }{{0, 0, 0}, {0, 9, 0}, {300000, 100, 280000}} {
			t.Run(fmt.Sprintf("stream=%t/%d/%d", stream, counts.input, counts.output), func(t *testing.T) {
				body := fmt.Sprintf(`{"usage":{"input_tokens":%d,"output_tokens":%d,"input_tokens_details":{"cached_tokens":%d}}}`, counts.input, counts.output, counts.cache)
				if stream {
					body = "data: {\"type\":\"response.completed\",\"response\":" + body + "}\n\n"
				}
				usage := fallbackTestUsage(t, request, body, stream)
				if usage.Prompt != float64(counts.input) || usage.Completion != float64(counts.output) || usage.PromptDetails["cached_tokens"] != float64(counts.cache) || usage.UsageSource != usageSourceUpstream {
					t.Fatalf("provider usage changed: %+v", usage)
				}
				if _, estimated := usage.PromptDetails["estimated_tokens"]; estimated {
					t.Fatal("authoritative usage marked estimated")
				}
			})
		}
	}
	response := "data: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":3}}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n"
	usage := fallbackTestUsage(t, request, response, true)
	if usage.Prompt != 0 || usage.Completion != 0 {
		t.Fatalf("terminal zero was overwritten: %+v", usage)
	}
}

func TestChatFallbackCountsTextOnly(t *testing.T) {
	response := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: [DONE]\n\n"
	image := `{"type":"input_image","image_url":"data:image/png;base64,` + strings.Repeat("A", 4000000) + `"}`
	requests := []string{
		`{"input":"hello"}`,
		`{ "input" : "hello" }` + strings.Repeat(" ", 4000000),
		`{"input":[{"role":"user","content":[{"type":"input_text","text":"hello"},` + image + `]}]}`,
		`{"input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]},{"type":"reasoning","encrypted_content":"` + strings.Repeat("X", 4000000) + `"}],"metadata":{"opaque":"` + strings.Repeat("Y", 4000000) + `"}}`,
	}
	for i, request := range requests {
		usage := fallbackTestUsage(t, request, response, true)
		if usage.Prompt != 2 || usage.Completion != 2 || usage.UsageSource != usageSourceEstimated {
			t.Fatalf("case %d: %+v", i, usage)
		}
		if usage.PromptDetails["estimated_tokens"] != 2 || usage.CompletionDetails["estimated_tokens"] != 2 {
			t.Fatal("missing persisted estimate marker")
		}
		update := buildRequestUsageUpdate(&usage, usage.YModel, fallbackTestCharge(&usage))
		if update.PromptDetails["estimated_tokens"] != 2 {
			t.Fatal("estimate marker was lost in billing aggregate")
		}
	}
}

func TestChatFallbackOutputIsIndependentOfEventFraming(t *testing.T) {
	request := `{"input":"hello"}`
	var split strings.Builder
	for _, char := range "hello" {
		fmt.Fprintf(&split, "data: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", string(char))
	}
	terminal := "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}]}}\n\n"
	for _, response := range []string{
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n",
		split.String(), split.String() + terminal, terminal,
		"data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n",
		"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n",
	} {
		usage := fallbackTestUsage(t, request, response, true)
		if usage.Completion != 2 {
			t.Fatalf("output counted framing or repeated terminal: %+v", usage)
		}
	}
}

func TestChatFallbackParsesMultilineAndCompressedUsage(t *testing.T) {
	request := `{"input":"hello"}`
	response := "data: {\"type\":\"response.completed\",\r\ndata: \"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":3}}}\r\n\r\n"
	usage := fallbackTestUsage(t, request, response, true)
	if usage.Prompt != 12 || usage.Completion != 3 {
		t.Fatalf("multiline usage not parsed: %+v", usage)
	}
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	_, _ = w.Write([]byte(response))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rw := &responseWriter{header: http.Header{"Content-Type": {"text/event-stream"}, "Content-Encoding": {"gzip"}}}
	got, err := calculateChatUsage(rw, true, []byte(request), compressed.Bytes(), &Usage{})
	if err != nil || got.Prompt != 12 || got.Completion != 3 {
		t.Fatalf("compressed usage: %+v, %v", got, err)
	}
}

func TestChatFallbackCountsToolArgumentsButNotToolMetadata(t *testing.T) {
	request := `{"input":[{"type":"function_call_output","output":"hello"}],"tools":[{"type":"function","name":"search","description":"search text","parameters":{"type":"object"}}]}`
	base := estimateChatRequestTextTokens([]byte(request))
	formatted := strings.ReplaceAll(request, `{"type":"object"}`, `{ "type" : "object" }`)
	if base <= 2 || base != estimateChatRequestTextTokens([]byte(formatted)) {
		t.Fatal("tool definitions were omitted or formatting changed estimate")
	}
	// Codex's freeform tools such as apply_patch stream their input as custom
	// tool deltas.
	for _, event := range []string{"response.function_call_arguments.delta", "response.custom_tool_call_input.delta"} {
		response := "data: {\"type\":\"" + event + "\",\"delta\":\"{\\\"q\\\":\\\"hi\\\"}\"}\n\n"
		usage := fallbackTestUsage(t, request, response, true)
		if usage.Completion != 3 || usage.Prompt != base {
			t.Fatalf("%s estimate: %+v", event, usage)
		}
	}
}

func TestChatFallbackEmptyUsageIsNotAuthoritativeZero(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"input_tokens":-1,"output_tokens":-1}`} {
		response := "data: {\"type\":\"response.completed\",\"response\":{\"usage\":" + raw + ",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hello\"}]}]}}\n\n"
		usage := fallbackTestUsage(t, `{"input":"hello"}`, response, true)
		if usage.Prompt != 2 || usage.Completion != 2 || usage.UsageSource != usageSourceEstimated {
			t.Fatalf("usage %s suppressed estimate: %+v", raw, usage)
		}
	}
}

func TestChatFallbackZeroReasoningReplacesEarlierSnapshot(t *testing.T) {
	response := "data: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":3,\"output_tokens_details\":{\"reasoning_tokens\":3}}}}\n\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":0,\"output_tokens\":0,\"output_tokens_details\":{\"reasoning_tokens\":0}}}}\n\n"
	usage := fallbackTestUsage(t, `{"input":"hello"}`, response, true)
	if usage.Prompt != 0 || usage.Completion != 0 || usage.Reasoning != 0 {
		t.Fatalf("zero reasoning snapshot overwritten: %+v", usage)
	}
}
