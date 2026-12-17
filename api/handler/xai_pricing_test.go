package handler

import (
	"testing"

	"xsi/models"
)

func TestXAIGrokPricingMatchesConfiguredRates(t *testing.T) {
	loadTestPricing(t)

	pricing := getEffectivePricing(0).ChatPricing
	for _, model := range []string{"grok-4.7"} {
		got, ok := pricing[model]
		if !ok {
			t.Fatalf("expected pricing entry for %s", model)
		}

		requireFloatEqual(t, model+".cached_text", got.CachedText, 0.5)
		requireFloatEqual(t, model+".cached_image", got.CachedImage, 0.5)
		requireFloatEqual(t, model+".input_text", got.InputText, 2)
		requireFloatEqual(t, model+".input_image", got.InputImage, 2)
		requireFloatEqual(t, model+".reason_text", got.ReasonText, 6)
		requireFloatEqual(t, model+".output_text", got.OutputText, 6)
		requireFloatEqual(t, model+".query", got.Query, 0.005)
		requireFloatEqual(t, model+".find", got.Find, 0.0025)

		if len(got.ContextTiers) != 1 {
			t.Fatalf("expected one context tier for %s, got %d", model, len(got.ContextTiers))
		}
		tier := got.ContextTiers[0]
		requireFloatEqual(t, model+".context_threshold", tier.InputThreshold, 200000)
		requireFloatEqual(t, model+".context_cached_text", tier.CachedText, 1)
		requireFloatEqual(t, model+".context_cached_image", tier.CachedImage, 1)
		requireFloatEqual(t, model+".context_input_text", tier.InputText, 4)
		requireFloatEqual(t, model+".context_input_image", tier.InputImage, 4)
		requireFloatEqual(t, model+".context_reason_text", tier.ReasonText, 12)
		requireFloatEqual(t, model+".context_output_text", tier.OutputText, 12)
	}
}

func TestXAIGrok47LongContextPricingAppliesToUsage(t *testing.T) {
	loadTestPricing(t)

	base, ok := getEffectivePricing(0).ChatPricing["grok-4.7"]
	if !ok {
		t.Fatal("expected pricing entry for grok-4.7")
	}

	usage := &Usage{
		User:       &models.User{Rates: 1, Factor: 1},
		Prompt:     200500,
		Completion: 1000,
		Reasoning:  100,
		PromptDetails: map[string]float64{
			"text_tokens":   200000,
			"image_tokens":  500,
			"cached_tokens": 100000,
		},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	resolved, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatal("expected grok-4.7 long-context pricing to apply above 200K input tokens")
	}

	requireFloatEqual(t, "long_context.input_text", resolved.InputText, 4)
	requireFloatEqual(t, "long_context.cached_text", resolved.CachedText, 1)
	requireFloatEqual(t, "long_context.output_text", resolved.OutputText, 12)
	requireFloatEqual(t, "long_context.reason_text", resolved.ReasonText, 12)
	requireFloatEqual(t, "long_context.credit", calculateChatCreditUsed(usage, resolved), 0.514*resolved.Rates)
}
