package handler

import (
	"testing"

	"xsi/models"
)

func loadTestPricing(t *testing.T) {
	t.Helper()
	if loadPricingFromFile("../pricing.json") || loadPricingFromFile("pricing.json") {
		return
	}
	t.Fatal("failed to load pricing.json for tests")
}

func TestChatPricingBillsImageTokensNotImageCount(t *testing.T) {
	model := ChatModel{InputImage: 8, Rates: 1}
	usage := &Usage{
		ImageN:            1,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		User:              &models.User{Rates: 1, Factor: 1},
	}

	requireFloatEqual(t, "image_count_only", calculateChatCreditUsed(usage, model), 0)

	usage.Prompt = 1000
	usage.PromptDetails["image_tokens"] = 1000
	requireFloatEqual(t, "image_tokens", calculateChatCreditUsed(usage, model), 0.008)
}

func TestChatPricingTreatsImageOnlyOutputTokensAsImageTokens(t *testing.T) {
	model := ChatModel{OutputImage: 30, Rates: 1}
	usage := &Usage{
		Completion:        196,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		User:              &models.User{Rates: 1, Factor: 1},
	}

	requireFloatEqual(t, "gpt_image_2_output_tokens", calculateChatCreditUsed(usage, model), 0.00588)
}

func TestParseUsageMetadataTracksGeminiOutputImageTokensAndCount(t *testing.T) {
	usage := &Usage{
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	parseUsageMetadata(map[string]interface{}{
		"candidatesTokenCount": 1120.0,
		"candidatesTokensDetails": []interface{}{
			map[string]interface{}{
				"modality":   "IMAGE",
				"tokenCount": 1120.0,
			},
		},
	}, usage)

	requireFloatEqual(t, "completion", usage.Completion, 1120)
	requireFloatEqual(t, "output_image_tokens", usage.CompletionDetails["image_tokens"], 1120)
	requireFloatEqual(t, "output_image_count", usage.CompletionDetails["image_count"], 1)
}

func TestUpdateUsageResponseModelFromResponsePrefersGeminiModelVersion(t *testing.T) {
	usage := &Usage{
		XModel:            "gemini-flash-latest",
		YModel:            "gemini-flash-latest",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	updateUsageResponseModelFromResponse(map[string]interface{}{
		"modelVersion": "gemini-3.6-flash",
	}, usage)

	if usage.YModel != "gemini-flash-latest" {
		t.Fatalf("expected upstream request model to stay unchanged, got %q", usage.YModel)
	}
	if usage.ResponseModel != "gemini-3.6-flash" {
		t.Fatalf("expected concrete Gemini response model version, got %q", usage.ResponseModel)
	}
}

func TestHandleSingleJSONResponseUsesGeminiModelVersionForBilling(t *testing.T) {
	previousPricing := defaultEffective
	defaultEffective = &EffectivePricing{
		ChatPricing: map[string]ChatModel{"gemini-3.6-flash": {}},
	}
	t.Cleanup(func() { defaultEffective = previousPricing })

	usage := &Usage{
		XModel:            "gemini-flash-latest",
		YModel:            "gemini-flash-latest",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	responseBody := map[string]interface{}{
		"modelVersion": "gemini-3.6-flash",
		"usageMetadata": map[string]interface{}{
			"promptTokenCount":     5.0,
			"candidatesTokenCount": 7.0,
		},
	}

	if _, err := handleSingleJSONResponse(responseBody, []byte(`{"model":"gemini-flash-latest"}`), usage); err != nil {
		t.Fatalf("handleSingleJSONResponse returned error: %v", err)
	}

	if usage.YModel != "gemini-flash-latest" {
		t.Fatalf("expected upstream request model to stay unchanged after response parse, got %q", usage.YModel)
	}
	if usage.ResponseModel != "gemini-3.6-flash" {
		t.Fatalf("expected concrete Gemini response model after response parse, got %q", usage.ResponseModel)
	}
	if billingModel := resolveBillingModelFor(0, usage.XModel, usage.YModel, usage.ResponseModel); billingModel != "gemini-3.6-flash" {
		t.Fatalf("expected billing model gemini-3.6-flash, got %q", billingModel)
	}
	requireFloatEqual(t, "prompt", usage.Prompt, 5)
	requireFloatEqual(t, "completion", usage.Completion, 7)
}

func TestResolveBillingModelForPrefersKnownUpstreamModelOverResponseAlias(t *testing.T) {
	loadTestPricing(t)

	billingModel := resolveBillingModelFor(0, "MiniMax-M2.5", "MiniMax-M2.5", "minimax-2.5")
	if billingModel != "MiniMax-M2.5" {
		t.Fatalf("expected billing model MiniMax-M2.5, got %q", billingModel)
	}
}
