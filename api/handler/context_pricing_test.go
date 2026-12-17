package handler

import "testing"

func TestResolveChatContextTierPricingUsesThresholdAndOverrides(t *testing.T) {
	base := ChatModel{
		CacheWrite: 10,
		CachedText: 0.5,
		InputText:  5,
		InputImage: 0.008,
		OutputText: 25,
		ContextTiers: []ChatContextPricing{{
			InputThreshold: 200000,
			CacheWrite:     20,
			CachedText:     1,
			InputText:      10,
			InputImage:     0.016,
			OutputText:     37.5,
		}},
	}

	usage := &Usage{
		Prompt:            200001,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatalf("expected long-context pricing to apply")
	}
	requireFloatEqual(t, "cache_write", got.CacheWrite, 20)
	requireFloatEqual(t, "cached_text", got.CachedText, 1)
	requireFloatEqual(t, "input_text", got.InputText, 10)
	requireFloatEqual(t, "input_image", got.InputImage, 0.016)
	requireFloatEqual(t, "output_text", got.OutputText, 37.5)
}

func TestResolveChatContextTierPricingCountsCacheReadWriteInThreshold(t *testing.T) {
	base := ChatModel{
		CacheWrite: 6,
		CachedText: 0.3,
		InputText:  3,
		OutputText: 15,
		ContextTiers: []ChatContextPricing{{
			InputThreshold: 200000,
			CacheWrite:     12,
			CachedText:     0.6,
			InputText:      6,
			OutputText:     22.5,
		}},
	}

	usage := &Usage{
		Prompt: 1000,
		CachedDetails: map[string]float64{
			"cache_creation_input_tokens": 500,
			"cache_read_input_tokens":     199000,
		},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatalf("expected long-context pricing to apply when cached input pushes total over threshold")
	}
	requireFloatEqual(t, "input_text", got.InputText, 6)
	requireFloatEqual(t, "output_text", got.OutputText, 22.5)
}

func TestResolveChatContextTierPricingDoesNotApplyAtThresholdOrBelow(t *testing.T) {
	base := ChatModel{
		CacheWrite: 6,
		CachedText: 0.3,
		InputText:  3,
		OutputText: 15,
		ContextTiers: []ChatContextPricing{{
			InputThreshold: 200000,
			CacheWrite:     12,
			CachedText:     0.6,
			InputText:      6,
			OutputText:     22.5,
		}},
	}

	usage := &Usage{
		Prompt:            200000,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if applied {
		t.Fatalf("expected long-context pricing not to apply at threshold")
	}
	requireFloatEqual(t, "input_text", got.InputText, 3)
	requireFloatEqual(t, "output_text", got.OutputText, 15)
}

func TestResolveChatContextTierPricingUsesHighestMatchingContextTier(t *testing.T) {
	base := ChatModel{
		InputText:  2.5,
		OutputText: 15,
		ContextTiers: []ChatContextPricing{
			{
				InputThreshold: 128000,
				InputText:      5,
				OutputText:     22.5,
			},
			{
				InputThreshold: 512000,
				InputText:      7.5,
				OutputText:     30,
			},
		},
	}

	usage := &Usage{
		Prompt:            512001,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatalf("expected context tier pricing to apply")
	}
	requireFloatEqual(t, "input_text", got.InputText, 7.5)
	requireFloatEqual(t, "output_text", got.OutputText, 30)
}

func TestNormalizeChatModelSortsSingleContextTier(t *testing.T) {
	normalized := normalizeChatModel(ChatModel{
		InputText: 2.5,
		ContextTiers: []ChatContextPricing{{
			InputThreshold: 272000,
			InputText:      5,
			OutputText:     22.5,
		}},
	})

	if len(normalized.ContextTiers) != 1 {
		t.Fatalf("expected one normalized context tier, got %d", len(normalized.ContextTiers))
	}
	requireFloatEqual(t, "context_tier_threshold", normalized.ContextTiers[0].InputThreshold, 272000)
	requireFloatEqual(t, "context_tier_input", normalized.ContextTiers[0].InputText, 5)
}

func TestNormalizeChatModelContextTiersSortAndOverrideDuplicates(t *testing.T) {
	normalized := normalizeChatModel(ChatModel{
		ContextTiers: []ChatContextPricing{
			{
				InputThreshold: 400000,
				InputText:      6,
			},
			{
				InputThreshold: 200000,
				InputText:      5,
			},
		},
	})

	if len(normalized.ContextTiers) != 2 {
		t.Fatalf("expected two normalized tiers, got %d", len(normalized.ContextTiers))
	}
	requireFloatEqual(t, "tier0_threshold", normalized.ContextTiers[0].InputThreshold, 200000)
	requireFloatEqual(t, "tier0_input", normalized.ContextTiers[0].InputText, 5)
	requireFloatEqual(t, "tier1_threshold", normalized.ContextTiers[1].InputThreshold, 400000)
	requireFloatEqual(t, "tier1_input", normalized.ContextTiers[1].InputText, 6)
}

func BenchmarkResolveChatContextTierPricing(b *testing.B) {
	base := normalizeChatModel(ChatModel{
		InputText:  2.5,
		OutputText: 15,
		ContextTiers: []ChatContextPricing{
			{
				InputThreshold: 128000,
				InputText:      5,
				OutputText:     22.5,
			},
			{
				InputThreshold: 512000,
				InputText:      7.5,
				OutputText:     30,
			},
		},
	})
	usage := &Usage{
		Prompt:            512001,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = resolveChatContextTierPricing(base, usage)
	}
}
