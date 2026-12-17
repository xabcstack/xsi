package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"xsi/models"
)

func TestCalculateVideoUsageDefaultSixSecondsAt480p(t *testing.T) {
	usage := calculateVideoUsageAndChargeForTest(t, "grok-imagine-video", `{}`, http.StatusOK)

	requireFloatEqual(t, "video cost", usage.VideoCost, 0.30)
	requireFloatEqual(t, "duration detail", usage.PromptDetails["duration_seconds"], 6)
	requireFloatEqual(t, "video seconds", usage.CompletionDetails["video_seconds"], 6)
	requireFloatEqual(t, "image count", usage.PromptDetails["image_count"], 0)
	if usage.BillableUsage {
		t.Fatal("200 video generation should not need the non-200 billing marker")
	}
}

func TestCalculateVideoUsageAt720pWithInputImages(t *testing.T) {
	body := `{
		"duration": 10,
		"resolution": "720P",
		"image": {"url": "https://example.com/start.png"},
		"reference_images": [
			{"url": "https://example.com/one.png"},
			{"url": "https://example.com/two.png"}
		]
	}`
	usage := calculateVideoUsageAndChargeForTest(t, "grok-imagine-video", body, http.StatusOK)

	// Base cost: 10 seconds * $0.07 + 3 input images * $0.002.
	requireFloatEqual(t, "video cost", usage.VideoCost, 0.706)
	requireFloatEqual(t, "duration detail", usage.PromptDetails["duration_seconds"], 10)
	requireFloatEqual(t, "image count", usage.PromptDetails["image_count"], 3)
}

func TestCalculateVideoUsage15At1080p(t *testing.T) {
	usage := calculateVideoUsageAndChargeForTest(t, "grok-imagine-video-1.5", `{"duration":15,"resolution":"1080p"}`, http.StatusOK)

	requireFloatEqual(t, "video cost", usage.VideoCost, 3.75)
}

func TestCalculateVideoUsageUnknownResolutionUsesHighestConfiguredRate(t *testing.T) {
	usage := calculateVideoUsageAndChargeForTest(t, "grok-imagine-video", `{"resolution":"4k"}`, http.StatusOK)

	requireFloatEqual(t, "video cost", usage.VideoCost, 0.42)
}

func TestCalculateVideoUsageCreatedStatusStillUsesNormalPricing(t *testing.T) {
	usage := calculateVideoUsageAndChargeForTest(t, "grok-imagine-video", `{}`, http.StatusCreated)

	if !usage.BillableUsage {
		t.Fatal("201 video generation must opt into normal model pricing")
	}
	requireFloatEqual(t, "video cost", usage.VideoCost, 0.30)
}

func TestCalculateVideoUsageRejectsInvalidRequests(t *testing.T) {
	loadTestPricing(t)
	model := getEffectivePricing(0).VideoPricing["grok-imagine-video"]

	tests := []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{`},
		{name: "duration is not numeric", body: `{"duration":"6"}`},
		{name: "zero duration", body: `{"duration":0}`},
		{name: "fractional duration", body: `{"duration":1.5}`},
		{name: "duration exceeds API maximum", body: `{"duration":16}`},
		{name: "blank resolution", body: `{"resolution":" "}`},
		{name: "references are not an array", body: `{"reference_images":{}}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			usage := &Usage{User: &models.User{Rates: 1, Factor: 1}, StatusCode: http.StatusOK}
			if _, err := calculateVideoUsage([]byte(test.body), usage, model); err == nil {
				t.Fatalf("calculateVideoUsage(%s) unexpectedly succeeded", test.body)
			}
		})
	}
}

func TestSuccessfulVideoGenerationStatus(t *testing.T) {
	requestWithPath := func(path string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		return req.WithContext(context.WithValue(req.Context(), contextDataKey, &ContextData{OriginalPath: path}))
	}

	for _, status := range []int{http.StatusOK, http.StatusCreated, http.StatusAccepted, 299} {
		if !isSuccessfulVideoGeneration(status, requestWithPath("/v1/videos/generations")) {
			t.Fatalf("status %d was not recognized as successful video generation", status)
		}
	}
	for _, status := range []int{http.StatusMultipleChoices, http.StatusBadRequest, http.StatusBadGateway} {
		if isSuccessfulVideoGeneration(status, requestWithPath("/v1/videos/generations")) {
			t.Fatalf("status %d was incorrectly recognized as successful", status)
		}
	}
	if isSuccessfulVideoGeneration(http.StatusCreated, requestWithPath("/v1/images/generations")) {
		t.Fatal("non-video route was recognized as successful video generation")
	}
	if isSuccessfulVideoGeneration(http.StatusCreated, httptest.NewRequest(http.MethodPost, "/v1/videos/generations", nil)) {
		t.Fatal("request without trusted original path was recognized as video generation")
	}
}

func calculateVideoUsageAndChargeForTest(t *testing.T, modelName, body string, statusCode int) Usage {
	t.Helper()
	loadTestPricing(t)

	pricing := getEffectivePricing(0)
	model, ok := pricing.VideoPricing[modelName]
	if !ok {
		t.Fatalf("missing VideoPricing entry for %s", modelName)
	}
	user := &models.User{Rates: 1, Factor: 1}
	usage, err := calculateVideoUsage([]byte(body), &Usage{
		XModel:     modelName,
		YModel:     modelName,
		User:       user,
		StatusCode: statusCode,
	}, model)
	if err != nil {
		t.Fatalf("calculateVideoUsage: %v", err)
	}

	credit, rates, call := calculateUsageCharge(&usage, modelName, pricing)
	requireFloatEqual(t, "model rates", rates, model.Rates)
	requireFloatEqual(t, "call", call, model.Call)
	requireFloatEqual(t, "charged credit", credit, (usage.VideoCost+model.Call)*model.Rates*user.Rates*user.Factor)
	return usage
}

func TestVideoUsageSelectsVideoPricingWhenModelCategoriesOverlap(t *testing.T) {
	const modelName = "owner-overlapping-model"
	const modelRates = 2.5
	pricing := &EffectivePricing{
		ChatPricing: map[string]ChatModel{
			modelName: {Call: 9, Rates: 1},
		},
		VideoPricing: map[string]VideoModel{
			modelName: {Rates: modelRates, Resolutions: map[string]float64{"480p": 0.05}},
		},
	}
	usage, err := calculateVideoUsage([]byte(`{"duration":6,"resolution":"480p"}`), &Usage{
		User:       &models.User{Rates: 1, Factor: 1},
		StatusCode: http.StatusAccepted,
	}, pricing.VideoPricing[modelName])
	if err != nil {
		t.Fatalf("calculateVideoUsage: %v", err)
	}

	credit, rates, call := calculateUsageCharge(&usage, modelName, pricing)
	requireFloatEqual(t, "overlapping model credit", credit, 0.30*modelRates)
	requireFloatEqual(t, "overlapping model rates", rates, modelRates)
	requireFloatEqual(t, "overlapping model call", call, 0)

	chatCredit, _, _ := calculateUsageCharge(&Usage{
		User:       &models.User{Rates: 1, Factor: 1},
		StatusCode: http.StatusOK,
	}, modelName, pricing)
	requireFloatEqual(t, "overlapping chat credit", chatCredit, 9)

	zeroPriceModel := VideoModel{
		Call:        0.2,
		Rates:       2,
		Resolutions: map[string]float64{"480p": 0},
	}
	pricing.VideoPricing[modelName] = zeroPriceModel
	zeroPriceUsage, err := calculateVideoUsage([]byte(`{}`), &Usage{
		User:       &models.User{Rates: 1, Factor: 1},
		StatusCode: http.StatusOK,
	}, zeroPriceModel)
	if err != nil {
		t.Fatalf("calculate zero-price video usage: %v", err)
	}
	zeroPriceCredit, zeroPriceRates, zeroPriceCall := calculateUsageCharge(&zeroPriceUsage, modelName, pricing)
	requireFloatEqual(t, "zero-price overlapping video credit", zeroPriceCredit, 0.4)
	requireFloatEqual(t, "zero-price overlapping video rates", zeroPriceRates, 2)
	requireFloatEqual(t, "zero-price overlapping video call", zeroPriceCall, 0.2)
}
