package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xsi/models"
)

const grokImagineQualityModel = "grok-imagine-image-quality"

func TestGrokImaginePricingIsDiscoverable(t *testing.T) {
	loadTestPricing(t)

	configured, ok := getEffectivePricing(0).ImgPricing[grokImagineQualityModel]
	if !ok {
		t.Fatalf("expected ImgPricing entry for %s", grokImagineQualityModel)
	}
	requireFloatEqual(t, "grok input image", configured.InputImage, 0.01)
	requireFloatEqual(t, "grok 1k", configured.Sizes["1k"], 0.05)
	requireFloatEqual(t, "grok 2k", configured.Sizes["2k"], 0.07)
	requireFloatEqual(t, "grok call", configured.Call, 0)

	if _, cached := headerCache.Load(grokImagineQualityModel); !cached {
		t.Fatalf("expected header cache entry for %s", grokImagineQualityModel)
	}

	data, err := buildModelListJSON(&models.User{})
	if err != nil {
		t.Fatalf("build model list: %v", err)
	}
	var response modelListResponse
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatalf("decode model list: %v", err)
	}
	for _, model := range response.Data {
		if model.ID == grokImagineQualityModel {
			return
		}
	}
	t.Fatalf("%s is missing from /v1/models payload", grokImagineQualityModel)
}

func TestGrokImagineInputImagePricingRejectsNegativeOwnerOverride(t *testing.T) {
	env := newHandlerTestEnv(t)
	rootKey := seedRootConfigActor(t, env, "root-grok-image-pricing")

	recorder := performConfigRequest(t, env.p, http.MethodPost, rootKey, `{
		"PRICING": "{\"ImgPricing\":{\"grok-imagine-image-quality\":{\"InputImage\":-0.01,\"Rates\":1,\"Sizes\":{\"1k\":0.05}}}}"
	}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected negative InputImage validation to fail with 400, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "InputImage") {
		t.Fatalf("expected InputImage validation error, got %s", recorder.Body.String())
	}
}

func TestGrokImagineGenerationUsesResolutionAndNWithoutCallDoubleCharge(t *testing.T) {
	loadTestPricing(t)

	usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"draw","n":2,"resolution":"1K"}`)
	requireFloatEqual(t, "output count", usage.ImageN, 2)
	requireFloatEqual(t, "output cost", usage.ImageCost, 0.10)

	pricing := getEffectivePricing(0)
	credit, rates, call := calculateUsageCharge(&usage, grokImagineQualityModel, pricing)
	requireFloatEqual(t, "credit", credit, 0.10*rates)
	requireFloatEqual(t, "rates", rates, pricing.ImgPricing[grokImagineQualityModel].Rates)
	requireFloatEqual(t, "call", call, 0)
}

func TestGrokImagineMissingResolutionDefaultsTo1K(t *testing.T) {
	loadTestPricing(t)

	usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"draw"}`)
	requireFloatEqual(t, "default 1k output cost", usage.ImageCost, 0.05)

	usage = calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"draw","size":"1K"}`)
	requireFloatEqual(t, "case-insensitive size fallback", usage.ImageCost, 0.05)
}

func TestGrokImagineEditBillsInputImages(t *testing.T) {
	loadTestPricing(t)

	t.Run("single image", func(t *testing.T) {
		usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"edit","resolution":"1k","image":{"url":"data:image/png;base64,AAAA"}}`)
		requireFloatEqual(t, "single input count", usage.PromptDetails["image_count"], 1)
		requireFloatEqual(t, "single edit cost", usage.ImageCost, 0.06)
	})

	t.Run("multiple images and 2k outputs", func(t *testing.T) {
		usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"combine","n":2,"resolution":"2k","images":[{"url":"data:image/png;base64,AAAA"},{"url":""},{"url":"https://example.com/reference.png"}]}`)
		requireFloatEqual(t, "multiple input count", usage.PromptDetails["image_count"], 2)
		requireFloatEqual(t, "multiple edit cost", usage.ImageCost, 0.16)
	})
}

func TestGrokImagineUnknownResolutionUsesHighestConfiguredOutputPrice(t *testing.T) {
	loadTestPricing(t)

	usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"draw","resolution":"4k"}`)
	requireFloatEqual(t, "unknown resolution fallback", usage.ImageCost, 0.07)
}

func TestGrokImagineResolutionWinsAndEmptyParametersPreserveTopLevelFields(t *testing.T) {
	loadTestPricing(t)

	usage := calculateJSONImageUsageForTest(t, `{"model":"grok-imagine-image-quality","prompt":"draw","n":2,"size":"1k","resolution":"2k","parameters":{}}`)
	requireFloatEqual(t, "preserved output count", usage.ImageN, 2)
	requireFloatEqual(t, "resolution precedence", usage.ImageCost, 0.14)
}

func TestGrokImaginePricingPreservesExistingImageBilling(t *testing.T) {
	loadTestPricing(t)

	if _, ok := getEffectivePricing(0).ChatPricing["gpt-image-2"]; !ok {
		t.Fatal("gpt-image-2 must remain chat/token priced")
	}
	if _, ok := getEffectivePricing(0).ImgPricing["gpt-image-2"]; ok {
		t.Fatal("gpt-image-2 must not be moved into ImgPricing")
	}

	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"doubao-seedream-4-5","prompt":"draw","n":2}`))
	usage, err := calculateImageUsage(request, []byte(`{"model":"doubao-seedream-4-5","prompt":"draw","n":2}`), &Usage{
		YModel:        "doubao-seedream-4-5",
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate legacy image usage: %v", err)
	}
	requireFloatEqual(t, "legacy output cost", usage.ImageCost, 0.4)
	credit, rates, call := calculateUsageCharge(&usage, "doubao-seedream-4-5", getEffectivePricing(0))
	// The output cost and the call fee are both scaled by the model's Rates.
	requireFloatEqual(t, "legacy credit", credit, (0.4+0.2)*rates)
	requireFloatEqual(t, "legacy rates", rates, getEffectivePricing(0).ImgPricing["doubao-seedream-4-5"].Rates)
	requireFloatEqual(t, "legacy call", call, 0.2)
}

func TestLegacyImageParametersKeepAsteriskSizeDefault(t *testing.T) {
	loadTestPricing(t)

	pricing := getEffectivePricing(0)
	original := pricing.ImgPricing["doubao-seedream-4-5"]
	configured := original
	configured.Sizes = map[string]float64{"1024*1024": 0.3, "1k": 0.8, "2k": 0.9}
	pricing.ImgPricing["doubao-seedream-4-5"] = configured
	t.Cleanup(func() { pricing.ImgPricing["doubao-seedream-4-5"] = original })

	requestBody := `{"model":"doubao-seedream-4-5","prompt":"draw","n":2,"parameters":{}}`
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(requestBody))
	usage, err := calculateImageUsage(request, []byte(requestBody), &Usage{
		YModel:        "doubao-seedream-4-5",
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate legacy parameters usage: %v", err)
	}
	requireFloatEqual(t, "legacy parameters n", usage.ImageN, 1)
	requireFloatEqual(t, "legacy parameters size", usage.ImageCost, 0.3)

	resolutionBody := `{"model":"doubao-seedream-4-5","prompt":"draw","resolution":"2k"}`
	resolutionRequest := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(resolutionBody))
	resolutionUsage, err := calculateImageUsage(resolutionRequest, []byte(resolutionBody), &Usage{
		YModel:        "doubao-seedream-4-5",
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate legacy resolution usage: %v", err)
	}
	requireFloatEqual(t, "legacy ignores resolution", resolutionUsage.ImageCost, 0.2)

	nestedResolutionBody := `{"model":"doubao-seedream-4-5","prompt":"draw","parameters":{"resolution":"2k"}}`
	nestedResolutionRequest := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(nestedResolutionBody))
	nestedResolutionUsage, err := calculateImageUsage(nestedResolutionRequest, []byte(nestedResolutionBody), &Usage{
		YModel:        "doubao-seedream-4-5",
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate legacy nested resolution usage: %v", err)
	}
	requireFloatEqual(t, "legacy nested ignores resolution", nestedResolutionUsage.ImageCost, 0.3)

	defaultBody := `{"model":"doubao-seedream-4-5","prompt":"draw"}`
	defaultRequest := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(defaultBody))
	defaultUsage, err := calculateImageUsage(defaultRequest, []byte(defaultBody), &Usage{
		YModel:        "doubao-seedream-4-5",
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate legacy default usage: %v", err)
	}
	requireFloatEqual(t, "legacy ignores 1k catalog default", defaultUsage.ImageCost, 0.2)
}

func calculateJSONImageUsageForTest(t *testing.T, body string) Usage {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	usage, err := calculateImageUsage(request, []byte(body), &Usage{
		YModel:        grokImagineQualityModel,
		User:          &models.User{Rates: 1, Factor: 1},
		StatusCode:    http.StatusOK,
		PromptDetails: make(map[string]float64),
	})
	if err != nil {
		t.Fatalf("calculate image usage: %v", err)
	}
	return usage
}
