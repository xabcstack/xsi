package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand"
	"net/http"
	"strings"
	"testing"
)

func TestSSEEventMayCarryUsageSkipsContentDeltas(t *testing.T) {
	t.Parallel()

	fresh := newSSEUsageTracker()
	skipped := []string{
		`{"type":"response.output_text.delta","delta":"hello"}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"thinking","summary_index":0}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`,
	}
	for _, payload := range skipped {
		if fresh.eventMayCarryUsage([]byte(payload)) {
			t.Fatalf("eventMayCarryUsage(%s) = true, want false", payload)
		}
	}

	kept := []string{
		`{"type":"response.completed","response":{"usage":{"input_tokens":1}}}`,
		`{"type":"message_start","message":{"model":"claude","usage":{"input_tokens":1}}}`,
		`{"usageMetadata":{"promptTokenCount":1}}`,
		`{"details":{"finish_reason":"stop"},"num_output_tokens":3}`,
		`{"type":"response.created","response":{"model":"gpt-5"}}`,
		`{"type":"message-end","delta":{"usage":{"billed_units":{"input_tokens":2}}}}`,
	}
	for _, payload := range kept {
		if !fresh.eventMayCarryUsage([]byte(payload)) {
			t.Fatalf("eventMayCarryUsage(%s) = false, want true", payload)
		}
	}
}

// Chat Completions chunks all carry "model" and, with stream_options, a
// "usage":null placeholder. Only the first chunk (model unknown) and the final
// chunk (real usage) need decoding.
func TestSSEEventMayCarryUsageSkipsChatChunksOnceModelIsKnown(t *testing.T) {
	t.Parallel()

	tracker := newSSEUsageTracker()
	first := []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}],"usage":null}`)
	middle := []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}],"usage": null}`)
	last := []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4.1","choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)

	if !tracker.eventMayCarryUsage(first) {
		t.Fatal("first chunk must be decoded to capture the model")
	}
	tracker.WriteChunk(append(append([]byte("data: "), first...), "\n\n"...))
	if tracker.usage.ResponseModel != "gpt-4.1" {
		t.Fatalf("ResponseModel = %q after the first chunk", tracker.usage.ResponseModel)
	}

	if tracker.eventMayCarryUsage(middle) {
		t.Fatal("a content chunk with a known model and usage:null must be skipped")
	}
	if !tracker.eventMayCarryUsage(last) {
		t.Fatal("the final chunk with a real usage object must be decoded")
	}

	tracker.WriteChunk(append(append([]byte("data: "), middle...), "\n\n"...))
	tracker.WriteChunk(append(append([]byte("data: "), last...), "\n\n"...))
	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	if !tracker.Apply(usage) || usage.Prompt != 11 || usage.Completion != 7 {
		t.Fatalf("usage = (%v, %v), want (11, 7)", usage.Prompt, usage.Completion)
	}
}

func TestHasNonNullUsageKey(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		`{"usage":null}`:                                 false,
		`{"usage": null }`:                               false,
		`{"a":1,"usage":null,"b":{"usage":null}}`:        false,
		`{"usage":{"input_tokens":1}}`:                   true,
		`{"usageMetadata":{"promptTokenCount":1}}`:       true,
		`{"usage":null,"response":{"usage":{"x":1}}}`:    true,
		`{"tool_usage":{"x":1},"usage":null}`:            false,
		`{"tool_usage":null,"usage":{"x":1}}`:            true,
		`{"delta":"the word \"usage\" appears in text"}`: true, // not a key: stay conservative
		`{"delta":"no marker here"}`:                     false,
	}
	for payload, want := range cases {
		if got := hasNonNullUsageKey([]byte(payload)); got != want {
			t.Fatalf("hasNonNullUsageKey(%s) = %v, want %v", payload, got, want)
		}
	}
}

func TestSSEUsageTrackerReassemblesSplitEventsAcrossChunks(t *testing.T) {
	t.Parallel()

	full := "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n"

	for _, split := range []int{1, 7, 30, len(full) - 1} {
		tracker := newSSEUsageTracker()
		tracker.WriteChunk([]byte(full[:split]))
		tracker.WriteChunk([]byte(full[split:]))

		usage := &Usage{
			PromptDetails:     make(map[string]float64),
			CompletionDetails: make(map[string]float64),
			CachedDetails:     make(map[string]float64),
		}
		if !tracker.Apply(usage) {
			t.Fatalf("split at %d: Apply() = false, want true", split)
		}
		if usage.Prompt != 11 || usage.Completion != 7 {
			t.Fatalf("split at %d: usage = (%v, %v), want (11, 7)", split, usage.Prompt, usage.Completion)
		}
	}
}

func TestSSEUsageTrackerHandlesCRLFLineEndings(t *testing.T) {
	t.Parallel()

	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\r\n\r\n"))
	tracker.WriteChunk([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"usage\":{\"input_tokens\":3,\"output_tokens\":4}}}\r\n\r\n"))

	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	if !tracker.Apply(usage) {
		t.Fatal("Apply() = false, want true")
	}
	if usage.Prompt != 3 || usage.Completion != 4 {
		t.Fatalf("usage = (%v, %v), want (3, 4)", usage.Prompt, usage.Completion)
	}
}

// A Responses-compatible upstream may omit both usage and model from the
// completed event; its output tool calls must still be counted.
func TestSSEUsageTrackerCountsToolCallsOnUsageLessCompletedEvent(t *testing.T) {
	t.Parallel()

	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(`data: {"type":"response.completed","response":{"id":"r1","output":[{"type":"web_search_call","id":"ws1"},{"type":"web_search_call","id":"ws2"},{"type":"message","id":"m1"}]}}` + "\n\n"))

	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	tracker.Apply(usage)
	if usage.QueryN != 2 {
		t.Fatalf("QueryN = %v, want 2 web search calls counted", usage.QueryN)
	}
}

// discardingFailingWriter is a client that has already gone away: every body
// write fails with n=0.
type discardingFailingWriter struct{ header http.Header }

func (w *discardingFailingWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *discardingFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("client went away")
}
func (w *discardingFailingWriter) WriteHeader(int) {}

// The settlement estimate must include the chunk whose downstream write
// failed: the upstream produced it, and the provider bills for it.
func TestResponseWriterFeedsTrackerWhenDownstreamWriteFails(t *testing.T) {
	t.Parallel()

	rw := newResponseWriter(&discardingFailingWriter{}, true, &ContextData{})
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.WriteHeader(http.StatusOK)

	chunk := []byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello world\"}\n\n")
	n, err := rw.Write(chunk)
	if err == nil || n != 0 {
		t.Fatalf("underlying write should have failed with n=0, got n=%d err=%v", n, err)
	}
	if rw.streamTracker == nil {
		t.Fatal("stream tracker was not armed for an SSE response")
	}
	if got := rw.streamTracker.responseBytes; got != len(chunk) {
		t.Fatalf("tracker observed %d bytes, want %d (the failed chunk must still count)", got, len(chunk))
	}
}

// Chat Completions repeats "service_tier" on every chunk. Such a chunk is not
// decoded, and the speed it names is still the one the response is billed at.
func TestSSEChatChunksWithServiceTierAreReadWithoutDecoding(t *testing.T) {
	t.Parallel()

	chunk := func(tier, delta, usage string) []byte {
		return []byte(`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-4.1","service_tier":"` + tier +
			`","system_fingerprint":"fp_1","choices":[{"index":0,"delta":{"content":"` + delta + `"},"finish_reason":null}],"usage":` + usage + "}\n\n")
	}
	payload := func(event []byte) []byte { return bytes.TrimSpace(bytes.TrimPrefix(event, []byte("data: "))) }

	tracker := newSSEUsageTracker()
	tracker.WriteChunk(chunk("auto", "a", "null"))
	if tracker.usage.ResponseModel != "gpt-4.1" || tracker.usage.ResponseSpeed != "" {
		t.Fatalf("after the first chunk: model %q, speed %q", tracker.usage.ResponseModel, tracker.usage.ResponseSpeed)
	}

	middle := chunk("priority", "b", "null")
	if tracker.eventMayCarryUsage(payload(middle)) {
		t.Fatal("a content chunk must not be decoded for its service_tier")
	}
	tracker.WriteChunk(middle)
	if tracker.usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("ResponseSpeed = %q after a priority chunk, want %q", tracker.usage.ResponseSpeed, billingSpeedFast)
	}

	// An automatic tier names no speed and must not erase the observed one.
	tracker.WriteChunk(chunk("auto", "c", "null"))
	if tracker.usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("ResponseSpeed = %q after an auto chunk, want %q", tracker.usage.ResponseSpeed, billingSpeedFast)
	}

	tracker.WriteChunk(chunk("default", "", `{"prompt_tokens":11,"completion_tokens":7}`))
	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	if !tracker.Apply(usage) || usage.Prompt != 11 || usage.Completion != 7 {
		t.Fatalf("usage = (%v, %v), want (11, 7)", usage.Prompt, usage.Completion)
	}
	if tracker.usage.ResponseSpeed != billingSpeedStandard {
		t.Fatalf("ResponseSpeed = %q after the final default chunk, want %q", tracker.usage.ResponseSpeed, billingSpeedStandard)
	}
}

// A chunk that spells a name with \u escapes is decoded as before: the byte
// markers cannot see a usage object whose key is written "\u0075sage".
func TestSSEChunkWithEscapedNamesIsStillDecoded(t *testing.T) {
	t.Parallel()

	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(`data: {"model":"gpt-4.1","service_tier":"auto","choices":[]}` + "\n\n"))
	tracker.WriteChunk([]byte(`data: {"service_tier":"priority","\u0075sage":{"speed":"standard","prompt_tokens":10,"completion_tokens":20}}` + "\n\n"))

	usage := &Usage{
		PromptDetails:     make(map[string]float64),
		CompletionDetails: make(map[string]float64),
		CachedDetails:     make(map[string]float64),
	}
	if !tracker.Apply(usage) || usage.Prompt != 10 || usage.Completion != 20 {
		t.Fatalf("usage = (%v, %v), want (10, 20)", usage.Prompt, usage.Completion)
	}
	if tracker.usage.ResponseSpeed != billingSpeedStandard {
		t.Fatalf("ResponseSpeed = %q, want the usage object's %q", tracker.usage.ResponseSpeed, billingSpeedStandard)
	}
}

// No plain model, usage or tier marker need be present for an event to
// contain authoritative counts and prices.
func TestSSEChunkWithOnlyEscapedNames(t *testing.T) {
	t.Parallel()

	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(`data: {"\u0073ervice_tier":"priority"}` + "\n\n"))
	tracker.WriteChunk([]byte(`data: {"\u0075sage":{"prompt_tokens":17,"completion_tokens":42}}` + "\n\n"))
	var usage Usage
	if !tracker.Apply(&usage) || usage.Prompt != 17 || usage.Completion != 42 || usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("escaped names: usage = (%v, %v), speed = %q", usage.Prompt, usage.Completion, usage.ResponseSpeed)
	}
}

func TestStreamEventEnvelopeRetainsModelWhenBufferIsReused(t *testing.T) {
	t.Parallel()

	usage := Usage{ResponseModel: "old"}
	event := []byte(`{"response":{"model":"updated","service_tier":"priority"}}`)
	applyStreamEventEnvelope(&usage, event)
	clear(event)
	if usage.ResponseModel != "updated" || usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("after event buffer reuse: model = %q, speed = %q", usage.ResponseModel, usage.ResponseSpeed)
	}
}

// applyStreamEventEnvelope has to leave the tracker as decoding the event
// leaves it, for every event the tracker hands it: one without a usage object.
func TestStreamEventEnvelopeMatchesDecodedEvent(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewSource(1))
	pick := func(values ...string) string { return values[rng.Intn(len(values))] }
	var body func(depth int) string
	body = func(depth int) string {
		members := []string{`"id":"evt_1"`}
		if rng.Intn(2) == 0 {
			members = append(members, `"speed":`+pick(`"fast"`, `"standard"`, `" Fast "`, `"STANDARD"`, `"turbo"`, `""`, `null`, `1`, `true`, `{"speed":"fast"}`, `["fast"]`, `"fast"`))
		}
		if rng.Intn(2) == 0 {
			members = append(members, `"service_tier":`+pick(`"priority"`, `"default"`, `"flex"`, `"fast"`, `"standard"`, `"auto"`, `" Priority "`, `"scale"`, `""`, `null`, `2`, `{"service_tier":"priority"}`, `"priority"`))
		}
		for _, name := range []string{"model", "modelVersion", "model_version"} {
			if rng.Intn(4) == 0 {
				// The last three decode differently in gjson and in encoding/json: an
				// invalid surrogate before another escape, one at the end, and invalid UTF-8.
				members = append(members, `"`+name+`":`+pick(`"gpt-4.1"`, `"gemini-3"`, `" claude "`, `""`, `"  "`, `null`, `5`, `{"model":"nested"}`,
					`"m\ud800\u0031"`, `"m\ud800"`, "\"m\xff1\""))
			}
		}
		if rng.Intn(4) == 0 {
			members = append(members, `"usage":null`)
		}
		if depth < 3 {
			for _, envelope := range []string{"data", "response", "message"} {
				switch rng.Intn(6) {
				case 0:
					members = append(members, `"`+envelope+`":`+body(depth+1))
				case 1:
					members = append(members, `"`+envelope+`":`+pick(`null`, `"priority"`, `[{"service_tier":"priority"}]`, `7`))
				}
			}
		}
		rng.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
		return "{" + strings.Join(members, ",") + "}"
	}

	var speeds, models, malformed int
	for i := 0; i < 20000; i++ {
		event := []byte(body(0))
		switch rng.Intn(40) {
		case 0:
			event = []byte(pick(`null`, `[]`, `"priority"`, `[{"service_tier":"priority"}]`, `7`))
		case 1:
			event = event[:rng.Intn(len(event))]
		}
		before := Usage{ResponseSpeed: pick("", billingSpeedFast, billingSpeedStandard), ResponseModel: pick("", "gpt-4.1")}

		want := before
		var decoded map[string]interface{}
		if err := json.Unmarshal(event, &decoded); err == nil {
			updateUsageResponseModelFromResponse(decoded, &want)
			applyResponseBillingSpeed(&want, decoded)
		} else {
			malformed++
		}
		got := before
		applyStreamEventEnvelope(&got, event)

		if got.ResponseSpeed != want.ResponseSpeed || got.ResponseModel != want.ResponseModel {
			t.Fatalf("applyStreamEventEnvelope left speed %q, model %q; decoding leaves speed %q, model %q\n%s",
				got.ResponseSpeed, got.ResponseModel, want.ResponseSpeed, want.ResponseModel, event)
		}
		if want.ResponseSpeed != before.ResponseSpeed {
			speeds++
		}
		if want.ResponseModel != before.ResponseModel {
			models++
		}
	}
	// Every outcome has to be reached, or the comparison shows nothing.
	if speeds < 1000 || models < 1000 || malformed < 100 {
		t.Fatalf("generator coverage too thin: %d speed changes, %d model changes, %d malformed events", speeds, models, malformed)
	}

	escaped := []byte(`{"service_tier":"priority","\u0075sage":{"prompt_tokens":10}}`)
	if !newSSEUsageTracker().eventMayCarryUsage(escaped) {
		t.Fatalf("an event that spells a name with escapes must be decoded\n%s", escaped)
	}
}

var benchmarkChatChunk = []byte(`{"id":"chatcmpl-B9MHDbslfkBeAs8l4bebGdFOJ6PeG","object":"chat.completion.chunk","created":1741570283,"model":"gpt-4.1-2025-04-14","service_tier":"default","system_fingerprint":"fp_06737a9306","choices":[{"index":0,"delta":{"content":" token"},"logprobs":null,"finish_reason":null}],"usage":null}`)

func BenchmarkStreamEventEnvelope(b *testing.B) {
	usage := &Usage{ResponseModel: "gpt-4.1-2025-04-14"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		applyStreamEventEnvelope(usage, benchmarkChatChunk)
	}
}

func BenchmarkSSEUsageTrackerTierChat(b *testing.B) {
	stream := strings.Repeat("data: "+string(benchmarkChatChunk)+"\n\n", 2000)
	stream += `data: {"model":"gpt-4.1-2025-04-14","service_tier":"default","choices":[],"usage":{"prompt_tokens":900,"completion_tokens":4000,"total_tokens":4900}}` + "\n\ndata: [DONE]\n\n"
	payload := []byte(stream)
	b.ResetTimer()
	benchmarkSSEUsageTracker(b, payload, func(u Usage) bool {
		return u.Prompt == 900 && u.Completion == 4000 && u.ResponseSpeed == billingSpeedStandard
	})
}

func BenchmarkStreamEventDecode(b *testing.B) {
	usage := &Usage{ResponseModel: "gpt-4.1-2025-04-14"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var decoded map[string]interface{}
		if err := json.Unmarshal(benchmarkChatChunk, &decoded); err != nil {
			b.Fatal(err)
		}
		updateUsageResponseModelFromResponse(decoded, usage)
		applyResponseBillingSpeed(usage, decoded)
	}
}
