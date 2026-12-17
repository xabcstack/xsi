package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestApplyUsagePayloadSupportsLatestOpenAICompletionDetails(t *testing.T) {
	usage := &Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	applyUsagePayload(usage, map[string]interface{}{
		"prompt_tokens":     2006.0,
		"completion_tokens": 300.0,
		"total_tokens":      2306.0,
		"prompt_tokens_details": map[string]interface{}{
			"cached_tokens": 1920.0,
			"audio_tokens":  12.0,
		},
		"completion_tokens_details": map[string]interface{}{
			"reasoning_tokens":           64.0,
			"accepted_prediction_tokens": 7.0,
			"rejected_prediction_tokens": 3.0,
		},
	})

	requireFloatEqual(t, "prompt", usage.Prompt, 2006)
	requireFloatEqual(t, "completion", usage.Completion, 300)
	requireFloatEqual(t, "reasoning", usage.Reasoning, 64)
	requireFloatEqual(t, "prompt_cached_tokens", usage.PromptDetails["cached_tokens"], 1920)
	requireFloatEqual(t, "prompt_audio_tokens", usage.PromptDetails["audio_tokens"], 12)
	requireFloatEqual(t, "completion_reasoning_tokens", usage.CompletionDetails["reasoning_tokens"], 64)
	requireFloatEqual(t, "accepted_prediction_tokens", usage.CompletionDetails["accepted_prediction_tokens"], 7)
	requireFloatEqual(t, "rejected_prediction_tokens", usage.CompletionDetails["rejected_prediction_tokens"], 3)
}

func TestApplyUsagePayloadSupportsClaudeCacheBreakdown(t *testing.T) {
	usage := &Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	applyUsagePayload(usage, map[string]interface{}{
		"input_tokens":                248.0,
		"output_tokens":               32.0,
		"speed":                       "fast",
		"cache_creation_input_tokens": 248.0,
		"cache_read_input_tokens":     1800.0,
		"search_context_size":         "medium",
		"server_tool_use":             map[string]interface{}{"web_search_requests": 2.0},
		"cache_creation":              map[string]interface{}{"ephemeral_5m_input_tokens": 148.0, "ephemeral_1h_input_tokens": 100.0},
		"output_tokens_details":       map[string]interface{}{"reasoning_tokens": 6.0},
	})

	requireFloatEqual(t, "prompt", usage.Prompt, 248)
	requireFloatEqual(t, "completion", usage.Completion, 32)
	requireFloatEqual(t, "query_n", usage.QueryN, 2)
	requireFloatEqual(t, "reasoning", usage.Reasoning, 6)
	requireFloatEqual(t, "cache_write", usage.CachedDetails["cache_creation_input_tokens"], 248)
	requireFloatEqual(t, "cache_read", usage.CachedDetails["cache_read_input_tokens"], 1800)
	requireFloatEqual(t, "cache_creation_5m", usage.CachedDetails["cache_creation.ephemeral_5m_input_tokens"], 148)
	requireFloatEqual(t, "cache_creation_1h", usage.CachedDetails["cache_creation.ephemeral_1h_input_tokens"], 100)
	requireFloatEqual(t, "size_medium", usage.SizeMedium, 1)
	if usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("response speed = %q, want %q", usage.ResponseSpeed, billingSpeedFast)
	}
}

func TestSSEUsageTrackerApplyUsesCanonicalUsageParser(t *testing.T) {
	tracker := newSSEUsageTracker()
	tracker.usageInfo = map[string]interface{}{
		"input_tokens":  120.0,
		"output_tokens": 48.0,
		"speed":         "fast",
		"input_token_details": map[string]interface{}{
			"text_tokens":  20.0,
			"audio_tokens": 100.0,
			"cached_tokens_details": map[string]interface{}{
				"audio_tokens": 80.0,
			},
		},
		"output_token_details": map[string]interface{}{
			"text_tokens":                8.0,
			"audio_tokens":               40.0,
			"reasoning_tokens":           6.0,
			"accepted_prediction_tokens": 5.0,
		},
		"search_context_size": "high",
	}

	usage := Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	if !tracker.Apply(&usage) {
		t.Fatal("expected tracker to apply canonical usage data")
	}

	requireFloatEqual(t, "prompt", usage.Prompt, 120)
	requireFloatEqual(t, "completion", usage.Completion, 48)
	requireFloatEqual(t, "prompt_text_tokens", usage.PromptDetails["text_tokens"], 20)
	requireFloatEqual(t, "prompt_audio_tokens", usage.PromptDetails["audio_tokens"], 100)
	requireFloatEqual(t, "cached_audio_tokens", usage.CachedDetails["audio_tokens"], 80)
	requireFloatEqual(t, "completion_text_tokens", usage.CompletionDetails["text_tokens"], 8)
	requireFloatEqual(t, "completion_audio_tokens", usage.CompletionDetails["audio_tokens"], 40)
	requireFloatEqual(t, "completion_reasoning_tokens", usage.CompletionDetails["reasoning_tokens"], 6)
	requireFloatEqual(t, "accepted_prediction_tokens", usage.CompletionDetails["accepted_prediction_tokens"], 5)
	requireFloatEqual(t, "size_high", usage.SizeHigh, 1)
	if usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("response speed = %q, want %q", usage.ResponseSpeed, billingSpeedFast)
	}
}

func TestUsageSnapshotDoesNotEraseKnownResponseSpeedWhenLaterUsageOmitsIt(t *testing.T) {
	usage := &Usage{ResponseSpeed: billingSpeedFast}
	mergeUsageSnapshot(usage, parseCanonicalUsageSnapshot(map[string]interface{}{
		"output_tokens": 10.0,
	}), usageMergeOptions{overwriteOutput: true})

	if usage.ResponseSpeed != billingSpeedFast {
		t.Fatalf("response speed = %q, want retained %q", usage.ResponseSpeed, billingSpeedFast)
	}
}

func TestSSEUsageTrackerReadsClaudeResponseSpeedFromMessageStart(t *testing.T) {
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte("data: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-opus-5\",\"usage\":{\"input_tokens\":2,\"output_tokens\":1,\"speed\":\"standard\"}}}\n\n"))
	usage := Usage{
		RequestedSpeed:    billingSpeedFast,
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	if !tracker.Apply(&usage) {
		t.Fatal("expected tracker to apply Claude message_start usage")
	}
	if usage.ResponseSpeed != billingSpeedStandard {
		t.Fatalf("response speed = %q, want %q", usage.ResponseSpeed, billingSpeedStandard)
	}
	resolved := resolveFastBilling(&usage, opus5FastPricingFixture())
	if resolved.Speed != billingSpeedStandard || resolved.Multiplier != 1 {
		t.Fatalf("response standard must override request fast, got %#v", resolved)
	}
}

func TestExtractUsageFromJSONUsesCanonicalParserAndOutputFallback(t *testing.T) {
	usage := &Usage{
		YModel:            "gpt-5.4",
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	got, err := extractUsageFromJSON(map[string]interface{}{
		"prompt_tokens":     100.0,
		"completion_tokens": 40.0,
		"completion_tokens_details": map[string]interface{}{
			"reasoning_tokens":           5.0,
			"accepted_prediction_tokens": 2.0,
		},
		"prompt_cache_hit_tokens": 60.0,
	}, []byte("hello"), usage, map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{"type": "web_search_call", "id": "ws_1"},
		},
	})
	if err != nil {
		t.Fatalf("extractUsageFromJSON returned error: %v", err)
	}

	requireFloatEqual(t, "prompt", got.Prompt, 100)
	requireFloatEqual(t, "completion", got.Completion, 40)
	requireFloatEqual(t, "reasoning", got.Reasoning, 5)
	requireFloatEqual(t, "accepted_prediction_tokens", got.CompletionDetails["accepted_prediction_tokens"], 2)
	requireFloatEqual(t, "cached_tokens", got.CachedDetails["cached_tokens"], 60)
	requireFloatEqual(t, "query_n", got.QueryN, 1)
}

func TestExtractUsageFromJSONDoesNotCountDeclaredWebSearchToolAsUsage(t *testing.T) {
	usage := &Usage{
		YModel:            "gpt-5.4",
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	got, err := extractUsageFromJSON(map[string]interface{}{
		"prompt_tokens":     100.0,
		"completion_tokens": 40.0,
	}, []byte("hello"), usage, map[string]interface{}{
		"tools": []interface{}{
			map[string]interface{}{"type": "web_search_preview"},
		},
	})
	if err != nil {
		t.Fatalf("extractUsageFromJSON returned error: %v", err)
	}

	requireFloatEqual(t, "query_n", got.QueryN, 0)
}

func TestHandleSingleJSONResponseTracksGPTImage2TokenUsage(t *testing.T) {
	usage := &Usage{
		XModel:            "gpt-image-2",
		YModel:            "gpt-image-2",
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	got, err := handleSingleJSONResponse(map[string]interface{}{
		"model": "gpt-image-2-preview",
		"usage": map[string]interface{}{
			"input_tokens":  560.0,
			"output_tokens": 1120.0,
			"input_tokens_details": map[string]interface{}{
				"text_tokens":  48.0,
				"image_tokens": 512.0,
			},
			"output_tokens_details": map[string]interface{}{
				"image_tokens": 1120.0,
			},
		},
	}, []byte(`{"model":"gpt-image-2","prompt":"edit this image"}`), usage)
	if err != nil {
		t.Fatalf("handleSingleJSONResponse returned error: %v", err)
	}

	requireFloatEqual(t, "prompt", got.Prompt, 560)
	requireFloatEqual(t, "completion", got.Completion, 1120)
	requireFloatEqual(t, "prompt_text_tokens", got.PromptDetails["text_tokens"], 48)
	requireFloatEqual(t, "prompt_image_tokens", got.PromptDetails["image_tokens"], 512)
	requireFloatEqual(t, "output_image_tokens", got.CompletionDetails["image_tokens"], 1120)
	if got.ResponseModel != "gpt-image-2-preview" {
		t.Fatalf("expected concrete GPT image response model, got %q", got.ResponseModel)
	}
	if billingModel := resolveBillingModelFor(0, got.XModel, got.YModel, got.ResponseModel); billingModel != "gpt-image-2" {
		t.Fatalf("resolveBillingModelFor returned %q, want %q", billingModel, "gpt-image-2")
	}
}

func TestHandleSingleJSONResponseSupportsNestedUsageEnvelopes(t *testing.T) {
	tests := []struct {
		name                       string
		body                       map[string]interface{}
		wantPrompt, wantCompletion float64
	}{
		{
			name: "response usage",
			body: map[string]interface{}{
				"response": map[string]interface{}{
					"model": "gpt-5.4",
					"usage": map[string]interface{}{"input_tokens": 11.0, "output_tokens": 7.0},
				},
			},
			wantPrompt: 11, wantCompletion: 7,
		},
		{
			name: "data usage",
			body: map[string]interface{}{
				"data": map[string]interface{}{
					"usage": map[string]interface{}{"prompt_tokens": 13.0, "completion_tokens": 5.0},
				},
			},
			wantPrompt: 13, wantCompletion: 5,
		},
		{
			name: "data response usage",
			body: map[string]interface{}{
				"data": map[string]interface{}{
					"response": map[string]interface{}{
						"usage": map[string]interface{}{"input_tokens": 17.0, "output_tokens": 9.0},
					},
				},
			},
			wantPrompt: 17, wantCompletion: 9,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := &Usage{
				PromptDetails:     map[string]float64{},
				CompletionDetails: map[string]float64{},
				CachedDetails:     map[string]float64{},
			}
			got, err := handleSingleJSONResponse(tt.body, []byte(`{"input":"hello"}`), usage)
			if err != nil {
				t.Fatalf("handleSingleJSONResponse returned error: %v", err)
			}
			requireFloatEqual(t, "prompt", got.Prompt, tt.wantPrompt)
			requireFloatEqual(t, "completion", got.Completion, tt.wantCompletion)
		})
	}
}

func TestHandleSingleJSONResponsePreservesResponseUsagePrecedence(t *testing.T) {
	usage := &Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}
	body := map[string]interface{}{
		"response": map[string]interface{}{
			"usage": map[string]interface{}{"input_tokens": 11.0, "output_tokens": 5.0},
		},
		"data": map[string]interface{}{
			"usage": map[string]interface{}{"prompt_tokens": 100.0, "completion_tokens": 50.0},
		},
	}

	got, err := handleSingleJSONResponse(body, []byte(`{"input":"hello"}`), usage)
	if err != nil {
		t.Fatalf("handleSingleJSONResponse returned error: %v", err)
	}
	requireFloatEqual(t, "prompt", got.Prompt, 11)
	requireFloatEqual(t, "completion", got.Completion, 5)
}

func TestSSEUsageTrackerSupportsNestedResponseUsage(t *testing.T) {
	tracker := newSSEUsageTracker()
	tracker.WriteChunk([]byte(`data: {"type":"response.completed","data":{"response":{"usage":{"input_tokens":23,"output_tokens":8}}}}` + "\n\n"))
	usage := Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}
	if !tracker.Apply(&usage) {
		t.Fatal("expected nested SSE usage to be applied")
	}
	requireFloatEqual(t, "prompt", usage.Prompt, 23)
	requireFloatEqual(t, "completion", usage.Completion, 8)
}

func TestApplyResponseOutputToolUsageCountsMultipleWebSearchCalls(t *testing.T) {
	usage := &Usage{}

	applyResponseOutputToolUsage(usage, map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{"type": "web_search_call", "id": "ws_1"},
			map[string]interface{}{"type": "message", "id": "msg_1"},
			map[string]interface{}{"type": "web_search_call", "id": "ws_2"},
		},
		"tools": []interface{}{
			map[string]interface{}{"type": "web_search_preview"},
		},
	}, nil)

	requireFloatEqual(t, "query_n", usage.QueryN, 2)
}

func TestApplyResponseOutputToolUsageDoesNotCountDeclaredFileSearchToolAsUsage(t *testing.T) {
	usage := &Usage{}

	applyResponseOutputToolUsage(usage, map[string]interface{}{
		"tools": []interface{}{
			map[string]interface{}{"type": "file_search"},
		},
	}, nil)

	requireFloatEqual(t, "find", usage.Find, 0)
}

func TestApplyResponseOutputToolUsageCountsFileSearchOutputItems(t *testing.T) {
	usage := &Usage{}

	applyResponseOutputToolUsage(usage, map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{"type": "file_search_call", "id": "fs_1"},
			map[string]interface{}{"type": "message", "id": "msg_1"},
			map[string]interface{}{"type": "file_search_call", "id": "fs_2"},
		},
		"tools": []interface{}{
			map[string]interface{}{"type": "file_search"},
		},
	}, nil)

	requireFloatEqual(t, "find", usage.Find, 2)
}

func TestApplyResponseOutputToolUsageCountsXAIToolOutputItems(t *testing.T) {
	usage := &Usage{}

	applyResponseOutputToolUsage(usage, map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{"type": "x_search_call", "id": "xs_1"},
			map[string]interface{}{"type": "x_search_preview_call", "id": "xsp_1"},
			map[string]interface{}{"type": "code_execution_call", "id": "ce_1"},
			map[string]interface{}{"type": "code_interpreter_call", "id": "ci_1"},
			map[string]interface{}{"type": "collections_search_call", "id": "cs_1"},
			map[string]interface{}{"type": "message", "id": "msg_1"},
		},
	}, nil)

	requireFloatEqual(t, "query_n", usage.QueryN, 4)
	requireFloatEqual(t, "find", usage.Find, 1)
}

func TestApplyResponseOutputToolUsageDoesNotRecordPartialImageGenerationTokenEstimate(t *testing.T) {
	usage := &Usage{}

	applyResponseOutputToolUsage(usage, map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{"type": "image_generation_call", "id": "ig_1", "quality": "high", "size": "1024x1536"},
			map[string]interface{}{"type": "image_generation_call", "id": "ig_2"},
		},
	}, nil)

	requireFloatEqual(t, "image_count", usage.ImageN, 2)
	requireFloatEqual(t, "image_generation_output_tokens", usage.CompletionDetails["image_generation_output_tokens"], 0)
}

func TestApplyResponseOutputToolUsageScopesImageTokenEstimateToGPTImage2(t *testing.T) {
	response := map[string]interface{}{
		"output": []interface{}{
			map[string]interface{}{
				"type":    "image_generation_call",
				"quality": "low",
				"size":    "1024x1024",
			},
		},
	}

	legacyUsage := &Usage{}
	applyResponseOutputToolUsage(legacyUsage, response, imageToolRequest(gptImage2Model))
	requireFloatEqual(t, "GPT Image 2 output tokens", legacyUsage.CompletionDetails["image_generation_output_tokens"], 196)

	modernUsage := &Usage{}
	applyResponseOutputToolUsage(modernUsage, response, imageToolRequest(gptImage26FlareModel))
	requireFloatEqual(t, "GPT Image 2.6 output tokens", modernUsage.CompletionDetails["image_generation_output_tokens"], 0)
}

// imageToolRequest is a request that declares the image_generation tool with model.
func imageToolRequest(model string) *requestImageModel {
	return &requestImageModel{body: []byte(`{"tools":[{"type":"image_generation","model":"` + model + `"}]}`)}
}

// The request body is decoded for the tool's model only by an image generation
// item that reports no token count; every other response leaves it alone.
func TestImageToolModelIsReadOnlyWhenAnItemNeedsIt(t *testing.T) {
	cases := []struct {
		name   string
		item   map[string]interface{}
		tokens float64
		reads  bool
	}{
		{"no image item", map[string]interface{}{"type": "web_search_call"}, 0, false},
		{"item reports its tokens", map[string]interface{}{"type": "image_generation_call", "output_tokens": 4160.0, "quality": "low", "size": "1024x1024"}, 4160, false},
		{"item reports nothing", map[string]interface{}{"type": "image_generation_call", "quality": "low", "size": "1024x1024"}, 196, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			imageModel := imageToolRequest(gptImage2Model)
			usage := &Usage{}
			applyResponseOutputToolUsage(usage, map[string]interface{}{"output": []interface{}{c.item}}, imageModel)
			requireFloatEqual(t, "image_generation_output_tokens", usage.CompletionDetails["image_generation_output_tokens"], c.tokens)
			if imageModel.resolved != c.reads {
				t.Fatalf("request body decoded = %t, want %t", imageModel.resolved, c.reads)
			}
		})
	}
}

// A streaming response keeps the request body for later instead of decoding it
// before its first byte.
func TestStreamCaptureDoesNotDecodeRequestBody(t *testing.T) {
	recorder := httptest.NewRecorder()
	body := []byte(`{"tools":[{"type":"image_generation","model":"gpt-image-2.6-flare"}]}`)
	rw := newResponseWriter(recorder, true, &ContextData{BodyBytes: body})
	defer releaseResponseWriter(rw)
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.WriteHeader(http.StatusOK)

	if rw.streamTracker == nil {
		t.Fatal("expected a stream tracker for an event stream")
	}
	if rw.streamTracker.imageModel.resolved {
		t.Fatal("request body was decoded while writing the response header")
	}
	if got := rw.streamTracker.imageModel.resolve(); got != gptImage26FlareModel {
		t.Fatalf("image model = %q, want %q", got, gptImage26FlareModel)
	}
}
