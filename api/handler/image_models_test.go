package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGPTImageSunburstAndFlareModelsAreAcceptedExactly(t *testing.T) {
	for _, model := range []string{gptImage26SunburstModel, gptImage26FlareModel} {
		if !isGPTImageModel(model) {
			t.Fatalf("expected %q to be accepted", model)
		}
		if got := imagePricingModel(model); got != model {
			t.Fatalf("pricing model = %q, want %q", got, model)
		}
		if imageModelHasTokenFallback(model) {
			t.Fatalf("%q must use upstream usage, not the GPT Image 2 estimator", model)
		}
	}
	for _, model := range []string{"gpt-image-2.5", "gpt-image-2.5-sunburst", "gpt-image-2.5-flare", "gpt-image-2.6", "gpt-image-2.6-mini", "gpt-image-2.6-sunburst-preview", "gpt-image-2.6-flare-preview"} {
		if isGPTImageModel(model) {
			t.Fatalf("unsupported model %q must not be accepted", model)
		}
	}
}

func TestGPTImageSnapshotsUseGPTImage2PricingAndFallback(t *testing.T) {
	const snapshot = "gpt-image-2-preview"
	if !isGPTImageModel(snapshot) {
		t.Fatal("expected GPT Image 2 snapshot to be accepted")
	}
	if got := imagePricingModel(snapshot); got != gptImage2Model {
		t.Fatalf("pricing model = %q, want %q", got, gptImage2Model)
	}
}

func TestImageGenerationToolKeepsGPTImage26Model(t *testing.T) {
	spec, ok := imageGenerationToolSpecFromRequest([]byte(`{"tools":[{"type":"image_generation","model":"gpt-image-2.6-flare","quality":"xhigh","size":"1536x1024"}]}`))
	if !ok {
		t.Fatal("expected image_generation tool to be detected")
	}
	if spec.model != gptImage26FlareModel || spec.quality != "xhigh" || spec.size != "1536x1024" {
		t.Fatalf("unexpected image tool spec: %+v", spec)
	}
}

func TestResponsesImageUsageAcrossTransports(t *testing.T) {
	loadTestPricing(t)
	// Synthetic payloads exercise local accounting, not upstream model availability.
	for _, tc := range []struct {
		model        string
		outputTokens float64
		wantTokens   float64
	}{
		{model: gptImage2Model, wantTokens: estimateGPTImage2OutputTokens("medium", "1024x1024")},
		{model: gptImage26SunburstModel},
		{model: gptImage26SunburstModel, outputTokens: 823, wantTokens: 823},
		{model: gptImage26FlareModel},
		{model: gptImage26FlareModel, outputTokens: 823, wantTokens: 823},
	} {
		for _, transport := range []string{"json", "sse", "buffered_sse"} {
			t.Run(tc.model+"/"+transport, func(t *testing.T) {
				requestBody, err := json.Marshal(map[string]interface{}{
					"model": "gpt-5.5",
					"input": "draw",
					"tools": []interface{}{map[string]interface{}{
						"type": "image_generation", "model": tc.model, "quality": "low",
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				responseBody, err := json.Marshal(map[string]interface{}{
					"model": "gpt-5.5",
					"usage": map[string]interface{}{"input_tokens": 17, "output_tokens": 11},
					"output": []interface{}{map[string]interface{}{
						"type": "image_generation_call", "result": "Zm9v",
						"quality": "medium", "size": "1024x1024", "output_tokens": tc.outputTokens,
					}},
				})
				if err != nil {
					t.Fatal(err)
				}
				rw := newResponseWriter(httptest.NewRecorder(), true, &ContextData{BodyBytes: requestBody})
				defer releaseResponseWriter(rw)
				if transport != "json" {
					rw.Header().Set("Content-Type", "text/event-stream")
					responseBody = []byte("data: {\"type\":\"response.completed\",\"response\":" + string(responseBody) + "}\n\n")
				}
				if transport == "sse" {
					rw.WriteHeader(http.StatusOK)
					if _, err := rw.Write(responseBody); err != nil {
						t.Fatal(err)
					}
					rw.streamTracker = cloneSSEUsageTracker(rw.streamTracker)
				}
				usage := &Usage{
					YModel:            "gpt-5.5",
					PromptDetails:     map[string]float64{},
					CompletionDetails: map[string]float64{},
					CachedDetails:     map[string]float64{},
				}
				got, err := calculateChatUsage(rw, transport != "json", requestBody, responseBody, usage)
				if err != nil {
					t.Fatal(err)
				}
				requireFloatEqual(t, "main input tokens", got.Prompt, 17)
				requireFloatEqual(t, "main output tokens", got.Completion, 11)
				requireFloatEqual(t, "image count", got.ImageN, 1)
				requireFloatEqual(t, "image output tokens", got.CompletionDetails["image_generation_output_tokens"], tc.wantTokens)
				pricing, ok := getEffectivePricing(0).ChatPricing[tc.model]
				if !ok || pricing.OutputImage <= 0 {
					t.Fatalf("missing image output pricing for %s", tc.model)
				}
				requireFloatEqual(t, "image cost", got.ImageCost, tc.wantTokens*pricing.OutputImage*pricing.Rates/1000000)
			})
		}
	}
}
