package handler

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/models"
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
			SecretKey:         "secret",
			XModel:            "qwen3.5-omni-plus-realtime",
			YModel:            "qwen3.5-omni-plus-realtime",
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
			CachedDetails:     map[string]float64{},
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
			SecretKey:         "secret",
			XModel:            "gpt-realtime-mini",
			YModel:            "gpt-realtime-mini",
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
			CachedDetails:     map[string]float64{},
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
			SecretKey:         "secret",
			XModel:            "gpt-realtime-mini",
			YModel:            "gpt-realtime-mini",
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
			CachedDetails:     map[string]float64{},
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

func TestOpenAIRealtimeSessionCloseStillEmitsUsage(t *testing.T) {
	usageChan := make(chan Usage, 1)
	proxy := &ProxyHandler{usageChan: usageChan}
	session := &wsSession{
		proxy: proxy,
		user:  &models.User{ID: 42, OID: 42, Rates: 1, Factor: 1},
	}
	runtime := &openAIRealtimeRuntime{
		session: session,
		baseUsage: Usage{
			SecretKey:         "secret",
			XModel:            "gpt-realtime",
			YModel:            "gpt-realtime",
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
			CachedDetails:     map[string]float64{},
		},
		inputTokens:  123,
		outputTokens: 45,
	}
	runtime.onSessionClose()
	select {
	case usage := <-usageChan:
		if usage.Prompt != 123 || usage.Completion != 45 {
			t.Fatalf("unexpected realtime usage: %+v", usage)
		}
	default:
		t.Fatal("realtime session close did not emit usage")
	}
}
