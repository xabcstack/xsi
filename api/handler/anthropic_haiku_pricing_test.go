package handler

import (
	"net/http"
	"testing"

	"xsi/models"
)

func TestHaiku55PricingBillsWholeRequestAtInputContextTier(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	effective := &EffectivePricing{ChatPricing: pricing.ChatPricing}

	// Official USD / MTok prices, verified 2026-10-08:
	// https://platform.claude.com/docs/en/about-claude/pricing
	// Keep the service's unified 1h cache-write rate for both cache TTLs.
	// Output tokens do not count toward the 100K input threshold.
	cases := []struct {
		name                                        string
		prompt, cacheRead, cacheWrite, ttl5m, ttl1h float64
		imageTokens, wantTokenCost                  float64
		wantLongContext                             bool
	}{
		{name: "below threshold", prompt: 99999, wantTokenCost: 0.0104999},
		{name: "at threshold", prompt: 100000, wantTokenCost: 0.0105},
		{name: "above threshold", prompt: 100001, wantTokenCost: 0.0525005, wantLongContext: true},
		{
			name: "cache reads and writes at threshold", prompt: 1000,
			cacheRead: 98000, cacheWrite: 1000, ttl5m: 400, ttl1h: 600,
			wantTokenCost: 0.00178,
		},
		{
			name: "cache reads cross threshold", prompt: 1000,
			cacheRead: 98001, cacheWrite: 1000,
			wantTokenCost: 0.00890005, wantLongContext: true,
		},
		{
			name: "cache writes cross threshold", prompt: 1000,
			cacheRead: 98000, cacheWrite: 1001,
			wantTokenCost: 0.008901, wantLongContext: true,
		},
		{
			name: "cache TTL breakdown crosses threshold without aggregate", prompt: 1000,
			cacheRead: 98000, ttl5m: 400, ttl1h: 601,
			wantTokenCost: 0.008901, wantLongContext: true,
		},
		{
			name: "image tokens use the input rate", prompt: 100001, imageTokens: 20000,
			wantTokenCost: 0.0525005, wantLongContext: true,
		},
	}
	for _, model := range []string{"claude-haiku-5-5"} {
		t.Run(model, func(t *testing.T) {
			configured, ok := pricing.ChatPricing[model]
			if !ok {
				t.Fatalf("missing pricing for %s", model)
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					usage := &Usage{
						Prompt: tc.prompt, Completion: 1000, QueryN: 2,
						CachedDetails: map[string]float64{
							"cache_read_input_tokens":                  tc.cacheRead,
							"cache_creation_input_tokens":              tc.cacheWrite,
							"cache_creation.ephemeral_5m_input_tokens": tc.ttl5m,
							"cache_creation.ephemeral_1h_input_tokens": tc.ttl1h,
						},
						PromptDetails:     map[string]float64{"image_tokens": tc.imageTokens},
						CompletionDetails: map[string]float64{},
						User:              &models.User{Rates: 1, Factor: 1},
						StatusCode:        http.StatusOK,
					}
					resolved, tiered := resolveChatContextTierPricing(configured, usage)
					if tiered != tc.wantLongContext {
						t.Fatalf("long context applied = %v, want %v", tiered, tc.wantLongContext)
					}
					credit, rates, call := calculateUsageCharge(usage, model, effective)
					// Search calls remain $0.01 each in either context tier.
					requireFloatEqual(t, "credit", credit, (tc.wantTokenCost+0.02)*resolved.Rates)
					requireFloatEqual(t, "rates", rates, resolved.Rates)
					requireFloatEqual(t, "call", call, 0)
				})
			}
		})
	}
}
