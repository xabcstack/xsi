package handler

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/models"

	"github.com/gorilla/websocket"
)

func TestOpenAIRealtimeWSTargetURLUsesDashScopeRealtimePath(t *testing.T) {
	cases := []struct {
		name        string
		requestPath string
		wantPath    string
	}{
		{
			name:        "v1_path",
			requestPath: "/v1/realtime?model=qwen3.5-omni-plus-realtime",
			wantPath:    "/api-ws/v1/realtime",
		},
		{
			name:        "short_path",
			requestPath: "/realtime?model=qwen3.5-omni-plus-realtime",
			wantPath:    "/api-ws/v1/realtime",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := &wsSession{
				adapter: openAIRealtimeWSAdapter{},
				r:       httptest.NewRequest("GET", tc.requestPath, nil),
			}

			targetURL, err := session.buildWSTargetURL(&models.Key{Provider: "https://dashscope.aliyuncs.com"})
			if err != nil {
				t.Fatalf("buildWSTargetURL() returned error: %v", err)
			}
			if targetURL.Scheme != "wss" {
				t.Fatalf("targetURL.Scheme = %q, want %q", targetURL.Scheme, "wss")
			}
			if targetURL.Host != "dashscope.aliyuncs.com" {
				t.Fatalf("targetURL.Host = %q, want %q", targetURL.Host, "dashscope.aliyuncs.com")
			}
			if targetURL.Path != tc.wantPath {
				t.Fatalf("targetURL.Path = %q, want %q", targetURL.Path, tc.wantPath)
			}
			if got := targetURL.Query().Get("model"); got != "qwen3.5-omni-plus-realtime" {
				t.Fatalf("targetURL model query = %q, want %q", got, "qwen3.5-omni-plus-realtime")
			}
		})
	}
}

func TestOpenAIRealtimeWSTargetURLUsesRewrittenMappedModelQuery(t *testing.T) {
	req := httptest.NewRequest("GET", "/v1/realtime?model=gpt-realtime-mini&trace=1", nil)
	if !rewriteRequestModelURL(req, "gpt-realtime") {
		t.Fatal("expected model query to be rewritten")
	}

	session := &wsSession{
		adapter: openAIRealtimeWSAdapter{},
		r:       req,
	}

	targetURL, err := session.buildWSTargetURL(&models.Key{Provider: "https://api.openai.com"})
	if err != nil {
		t.Fatalf("buildWSTargetURL() returned error: %v", err)
	}
	if got := targetURL.Query().Get("model"); got != "gpt-realtime" {
		t.Fatalf("targetURL model query = %q, want %q", got, "gpt-realtime")
	}
	if got := targetURL.Query().Get("trace"); got != "1" {
		t.Fatalf("targetURL trace query = %q, want %q", got, "1")
	}
}

func TestOpenAIRealtimeWSTargetURLRejectsUnsupportedProviderHost(t *testing.T) {
	session := &wsSession{
		adapter: openAIRealtimeWSAdapter{},
		r:       httptest.NewRequest("GET", "/v1/realtime?model=qwen3.5-omni-plus-realtime", nil),
	}

	_, err := session.buildWSTargetURL(&models.Key{Provider: "https://api.anthropic.com"})
	if err == nil {
		t.Fatal("expected unsupported provider host error")
	}
	if !strings.Contains(err.Error(), "does not support provider host") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNormalizeRealtimeIngressPath(t *testing.T) {
	for input, want := range map[string]string{
		"/realtime":         "/v1/realtime",
		"/v1/v1/realtime":   "/v1/realtime",
		"/v1/realtime/":     "/v1/realtime",
		"/live/sessions":    "/v1/live/sessions",
		"/v1/live/sessions": "/v1/live/sessions",
	} {
		if got := normalizeRealtimeIngressPath(input); got != want {
			t.Errorf("normalizeRealtimeIngressPath(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestOpenAIRealtimeRuntimeExtractsAliyunFinalUsage(t *testing.T) {
	rt := &openAIRealtimeRuntime{
		baseUsage: Usage{
			SecretKey: "secret",
			XModel:    "qwen3.5-omni-plus-realtime",
			YModel:    "qwen3.5-omni-plus-realtime",
		},
	}

	payload := []byte(`{
		"type":"response.done",
		"response":{
			"id":"resp_123",
			"model":"qwen3.5-omni-plus-realtime",
			"usage":{
				"input_tokens":120,
				"output_tokens":48,
				"input_tokens_details":{
					"text_tokens":20,
					"audio_tokens":100
				},
				"output_tokens_details":{
					"text_tokens":8,
					"audio_tokens":40
				}
			}
		}
	}`)

	usage, ok := rt.extractRealtimeFinalUsage(payload)
	if !ok {
		t.Fatal("expected realtime final usage to be extracted")
	}

	requireFloatEqual(t, "prompt", usage.Prompt, 120)
	requireFloatEqual(t, "completion", usage.Completion, 48)
	requireFloatEqual(t, "prompt_text_tokens", usage.PromptDetails["text_tokens"], 20)
	requireFloatEqual(t, "prompt_audio_tokens", usage.PromptDetails["audio_tokens"], 100)
	requireFloatEqual(t, "completion_text_tokens", usage.CompletionDetails["text_tokens"], 8)
	requireFloatEqual(t, "completion_audio_tokens", usage.CompletionDetails["audio_tokens"], 40)
	if usage.ResponseModel != "qwen3.5-omni-plus-realtime" {
		t.Fatalf("usage.ResponseModel = %q, want %q", usage.ResponseModel, "qwen3.5-omni-plus-realtime")
	}
}

func TestExtractRealtimeTranscriptionModelSupportsSessionPayloadShapes(t *testing.T) {
	payloads := []string{
		`{"type":"session.update","session":{"audio":{"input":{"transcription":{"model":"gpt-4o-transcribe"}}}}}`,
		`{"type":"session.created","session":{"input_audio_transcription":{"model":"gpt-4o-mini-transcribe"}}}`,
	}

	gotFirst := extractRealtimeTranscriptionModel([]byte(payloads[0]))
	if gotFirst != "gpt-4o-transcribe" {
		t.Fatalf("first transcription model = %q, want %q", gotFirst, "gpt-4o-transcribe")
	}

	gotSecond := extractRealtimeTranscriptionModel([]byte(payloads[1]))
	if gotSecond != "gpt-4o-mini-transcribe" {
		t.Fatalf("second transcription model = %q, want %q", gotSecond, "gpt-4o-mini-transcribe")
	}
}

func TestExtractRealtimeTranscriptionModelSkipsUnrelatedPayload(t *testing.T) {
	payload := []byte(`{"type":"input_audio_buffer.append","audio":"abc123"}`)

	if got := extractRealtimeTranscriptionModel(payload); got != "" {
		t.Fatalf("transcription model = %q, want empty", got)
	}
}

func TestOpenAIRealtimeRuntimeExtractsTokenBasedTranscriptionUsage(t *testing.T) {
	rt := &openAIRealtimeRuntime{
		baseUsage: Usage{
			SecretKey: "secret",
			XModel:    "gpt-realtime-mini",
			YModel:    "gpt-realtime-mini",
		},
		transcriptionModel: "gpt-4o-transcribe",
	}

	payload := []byte(`{
		"type":"conversation.item.input_audio_transcription.completed",
		"item_id":"item_123",
		"transcript":"hello world",
		"usage":{
			"type":"tokens",
			"input_tokens":120,
			"output_tokens":12,
			"total_tokens":132,
			"input_token_details":{
				"audio_tokens":100,
				"text_tokens":20
			}
		}
	}`)

	usage, ok := rt.extractRealtimeTranscriptionUsage(payload)
	if !ok {
		t.Fatal("expected token-based transcription usage to be extracted")
	}

	requireFloatEqual(t, "prompt", usage.Prompt, 120)
	requireFloatEqual(t, "completion", usage.Completion, 12)
	requireFloatEqual(t, "prompt_audio_tokens", usage.PromptDetails["audio_tokens"], 100)
	requireFloatEqual(t, "prompt_text_tokens", usage.PromptDetails["text_tokens"], 20)
	if usage.YModel != "gpt-4o-transcribe" {
		t.Fatalf("usage.YModel = %q, want %q", usage.YModel, "gpt-4o-transcribe")
	}
	if usage.ResponseModel != "gpt-4o-transcribe" {
		t.Fatalf("usage.ResponseModel = %q, want %q", usage.ResponseModel, "gpt-4o-transcribe")
	}
}

func TestOpenAIRealtimeRuntimeExtractsDurationBasedTranscriptionUsage(t *testing.T) {
	rt := &openAIRealtimeRuntime{
		baseUsage: Usage{
			SecretKey: "secret",
			XModel:    "gpt-realtime-mini",
			YModel:    "gpt-realtime-mini",
		},
		transcriptionModel: "whisper-1",
	}

	payload := []byte(`{
		"type":"conversation.item.input_audio_transcription.completed",
		"item_id":"item_456",
		"transcript":"hello world",
		"usage":{
			"type":"duration",
			"seconds":30
		}
	}`)

	usage, ok := rt.extractRealtimeTranscriptionUsage(payload)
	if !ok {
		t.Fatal("expected duration-based transcription usage to be extracted")
	}

	requireFloatEqual(t, "duration_seconds", usage.PromptDetails["duration_seconds"], 30)
	if usage.Prompt != 0 {
		t.Fatalf("usage.Prompt = %.0f, want 0", usage.Prompt)
	}
	if usage.YModel != "whisper-1" {
		t.Fatalf("usage.YModel = %q, want %q", usage.YModel, "whisper-1")
	}
}

func TestOpenAIRealtimeWSAdapterUsesDashScopeDurationOverride(t *testing.T) {
	adapter := openAIRealtimeWSAdapter{}

	if got := resolveWSMaxSessionDuration(adapter, "dashscope.aliyuncs.com"); got != wsDashScopeRealtimeMaxConnDuration {
		t.Fatalf("dashscope duration = %s, want %s", got, wsDashScopeRealtimeMaxConnDuration)
	}
	if got := resolveWSMaxSessionDuration(adapter, "api.openai.com"); got != wsMaxConnDuration {
		t.Fatalf("openai duration = %s, want %s", got, wsMaxConnDuration)
	}
	if wsDashScopeRealtimeMaxConnDuration < 120*time.Minute {
		t.Fatalf("dashscope realtime duration should be at least 120m, got %s", wsDashScopeRealtimeMaxConnDuration)
	}
}

func TestRealtimeUsageNeverCountsWireBytes(t *testing.T) {
	for _, tc := range []struct {
		name, counts  string
		input, output float64
		unavailable   bool
	}{
		{"interrupted", "", 0, 0, true},
		{"empty", "{}", 0, 0, true},
		{"malformed", `{"input_tokens":-1,"output_tokens":"unknown"}`, 0, 0, true},
		{"explicit zero", `{"input_tokens":0,"output_tokens":0}`, 0, 0, false},
		{"input only", `{"input_tokens":12}`, 12, 0, false},
		{"zero input", `{"input_tokens":0,"output_tokens":7}`, 0, 7, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ch := make(chan Usage, 3)
			rt := &openAIRealtimeRuntime{
				session:   &wsSession{proxy: &ProxyHandler{usageChan: ch}, proxyStartTime: time.Now()},
				baseUsage: Usage{User: &models.User{ID: 42, OID: 42, Rates: 1, Factor: 1}, XModel: "alias", YModel: "gpt-realtime", RequestN: 42, StatusCode: 200, Stream: true},
			}
			rt.onClientMessage(websocket.TextMessage, []byte(`{"type": "session.close"}`))
			rt.onServerMessage(websocket.BinaryMessage, make([]byte, 1032492))
			rt.onServerMessage(websocket.TextMessage, []byte(`{"type":"response.output_audio.delta","delta":"AAAA"}`))
			if tc.counts != "" {
				rt.onServerMessage(websocket.TextMessage, []byte(`{"type":"response.done","response":{"usage":`+tc.counts+`}}`))
			}
			rt.onSessionClose()
			rt.onSessionClose()
			if len(ch) != 1 {
				t.Fatalf("got %d usage records", len(ch))
			}
			u := <-ch
			if u.RequestN != 42 || u.YModel != "gpt-realtime" || u.Prompt != tc.input || u.Completion != tc.output || (u.UsageSource == usageSourceUnavailable) != tc.unavailable {
				t.Fatalf("incorrect usage: input=%v output=%v source=%q", u.Prompt, u.Completion, u.UsageSource)
			}
			if tc.unavailable {
				if cost, _, _ := calculateUsageCharge(&u, u.YModel, &EffectivePricing{ChatPricing: map[string]ChatModel{u.YModel: {Call: 1}}}); cost != 0 {
					t.Fatalf("billed missing usage: %v", cost)
				}
			}
		})
	}
}

func TestRealtimeUsageIsolatedAcrossTurns(t *testing.T) {
	ch := make(chan Usage, 4)
	rt := &openAIRealtimeRuntime{session: &wsSession{proxy: &ProxyHandler{usageChan: ch}, proxyStartTime: time.Now()}}
	for _, event := range []string{
		`{"type":"response.done","response":{"usage":{"input_tokens":7,"output_tokens":3,"input_tokens_details":{"audio_tokens":6}}}}`,
		`{"type":"response.done","response":{"usage":{"input_tokens":2,"output_tokens":0}}}`,
	} {
		rt.onServerMessage(websocket.TextMessage, []byte(event))
	}
	rt.onSessionClose()
	if len(ch) != 2 {
		t.Fatalf("got %d usages", len(ch))
	}
	a, b := <-ch, <-ch
	if a.PromptDetails["audio_tokens"] != 6 || b.PromptDetails["audio_tokens"] != 0 || b.Prompt != 2 || b.Completion != 0 {
		t.Fatal("usage leaked between turns")
	}
}
