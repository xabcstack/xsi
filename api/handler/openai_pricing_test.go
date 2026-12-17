package handler

import (
	"encoding/json"
	"fmt"
	"testing"

	"xsi/models"
)

func TestOpenAIGPT56TerraLongContextPricingAppliesToFullSession(t *testing.T) {
	loadTestPricing(t)

	base, ok := getEffectivePricing(0).ChatPricing["gpt-5.6-terra"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-5.6-terra")
	}

	usage := &Usage{
		Prompt:            272001,
		Completion:        128,
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatal("expected long-context pricing to apply for prompts above 272K input tokens")
	}
	requireFloatEqual(t, "gpt-5.6-terra.long_context.cached_text", got.CachedText, 0.4)
	requireFloatEqual(t, "gpt-5.6-terra.long_context.input_text", got.InputText, 4)
	requireFloatEqual(t, "gpt-5.6-terra.long_context.output_text", got.OutputText, 18)
}

func TestOpenAIGPT56TerraLongContextPricingCountsCachedInputTokens(t *testing.T) {
	loadTestPricing(t)

	base, ok := getEffectivePricing(0).ChatPricing["gpt-5.6-terra"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-5.6-terra")
	}

	usage := &Usage{
		Prompt:        272500,
		Completion:    64,
		CachedDetails: map[string]float64{},
		PromptDetails: map[string]float64{
			"cached_tokens": 272000,
		},
		CompletionDetails: map[string]float64{},
	}

	got, applied := resolveChatContextTierPricing(base, usage)
	if !applied {
		t.Fatal("expected long-context pricing to apply when cached input pushes the total above 272K")
	}
	requireFloatEqual(t, "gpt-5.6-terra.cached_context.cached_text", got.CachedText, 0.4)
	requireFloatEqual(t, "gpt-5.6-terra.cached_context.input_text", got.InputText, 4)
	requireFloatEqual(t, "gpt-5.6-terra.cached_context.output_text", got.OutputText, 18)

	q := resolveChatBillingQuantities(usage)
	requireFloatEqual(t, "gpt-5.6-terra.cached_context.cached_tokens", q.CachedText, 272000)
	requireFloatEqual(t, "gpt-5.6-terra.cached_context.uncached_input_tokens", q.InputText, 500)
}

func TestOpenAIGPT56PricingMatchesConfiguredRates(t *testing.T) {
	loadTestPricing(t)

	cases := []struct {
		model               string
		cacheWrite          float64
		cachedText          float64
		inputText           float64
		outputText          float64
		fastTokenMultiplier float64
	}{
		{
			model:               "gpt-5.6-sol",
			cacheWrite:          5,
			cachedText:          0.4,
			inputText:           4,
			outputText:          20,
			fastTokenMultiplier: 1.5,
		},
		{
			model:               "gpt-5.6-terra",
			cacheWrite:          2.5,
			cachedText:          0.2,
			inputText:           2,
			outputText:          12,
			fastTokenMultiplier: 1.5,
		},
		{
			model:               "gpt-5.6-luna",
			cacheWrite:          0.25,
			cachedText:          0.02,
			inputText:           0.2,
			outputText:          1.2,
			fastTokenMultiplier: 1.5,
		},
	}

	pricing := getEffectivePricing(0).ChatPricing
	for _, tc := range cases {
		got, ok := pricing[tc.model]
		if !ok {
			t.Fatalf("expected pricing entry for %s", tc.model)
		}
		requireFloatEqual(t, tc.model+".cache_write", got.CacheWrite, tc.cacheWrite)
		requireFloatEqual(t, tc.model+".cached_text", got.CachedText, tc.cachedText)
		requireFloatEqual(t, tc.model+".input_text", got.InputText, tc.inputText)
		requireFloatEqual(t, tc.model+".output_text", got.OutputText, tc.outputText)
		requireFloatEqual(t, tc.model+".fast_token_multiplier", got.FastTokenMultiplier, tc.fastTokenMultiplier)
	}
}

func TestOpenAIGPT6AstraPricingMatchesConfiguredRates(t *testing.T) {
	loadTestPricing(t)

	got, ok := getEffectivePricing(0).ChatPricing["gpt-6-astra"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-6-astra")
	}

	requireFloatEqual(t, "gpt-6-astra.cache_write", got.CacheWrite, 12.5)
	requireFloatEqual(t, "gpt-6-astra.cached_text", got.CachedText, 1)
	requireFloatEqual(t, "gpt-6-astra.input_text", got.InputText, 10)
	requireFloatEqual(t, "gpt-6-astra.output_text", got.OutputText, 50)
	requireFloatEqual(t, "gpt-6-astra.fast_token_multiplier", got.FastTokenMultiplier, 2)
}

func TestOpenAIGPT6PricingBillsContextBoundaryAndFastMode(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	// Official standard prices, USD / MTok, verified 2026-12-11:
	// https://developers.openai.com/api/docs/pricing
	for _, tc := range []struct {
		model                             string
		input, cached, cacheWrite, output float64
	}{
		{"gpt-6.3-astra", 8, 0.4, 10, 40},
		{"gpt-6.2-astra", 8, 0.4, 10, 40},
		{"gpt-6.2-sol", 2, 0.1, 2.5, 10},
		{"gpt-6-sol", 2, 0.2, 2.5, 10},
		{"gpt-6.1-sol", 2, 0.1, 2.5, 10},
		{"gpt-6.1-terra", 1, 0.05, 1.25, 5},
		{"gpt-6-luna", 0.1, 0.01, 0.125, 0.5},
	} {
		t.Run(tc.model, func(t *testing.T) {
			base, ok := pricing.ChatPricing[tc.model]
			if !ok {
				t.Fatalf("missing pricing for %s", tc.model)
			}
			for _, prompt := range []float64{272000, 272001} {
				for _, fast := range []bool{false, true} {
					usage := &Usage{
						Prompt: prompt, Completion: 1000,
						PromptDetails:     map[string]float64{"cached_tokens": 72000},
						CachedDetails:     map[string]float64{},
						CompletionDetails: map[string]float64{},
						User:              &models.User{Rates: 1, Factor: 1},
					}
					if fast {
						usage.RequestedSpeed = billingSpeedFast
					}
					resolved, tiered := resolveChatContextTierPricing(base, usage)
					if tiered != (prompt > 272000) {
						t.Fatalf("prompt=%v: long context applied=%v", prompt, tiered)
					}
					inputMultiplier, outputMultiplier := 1.0, 1.0
					if tiered {
						inputMultiplier, outputMultiplier = 2, 1.5
					}
					requireFloatEqual(t, "cache write", resolved.CacheWrite, tc.cacheWrite*inputMultiplier)
					want := ((prompt-72000)*tc.input*inputMultiplier + 72000*tc.cached*inputMultiplier + 1000*tc.output*outputMultiplier) / 1e6
					if fast {
						want *= 2
					}
					requireFloatEqual(t, "context and fast charge", calculateChatCreditUsed(usage, resolved), want*resolved.Rates)
				}
			}
		})
	}
}

// The official prompt-caching example: of the input, 4,000 tokens are cache
// reads and 7,000 cache writes (3,000 kept 30 minutes, 4,000 kept 12 hours),
// all counted inside input_tokens.
func openAICacheWriteUsage(t *testing.T, input float64) *Usage {
	t.Helper()
	var raw map[string]interface{}
	body := fmt.Sprintf(`{
		"input_tokens": %v,
		"input_tokens_details": {
			"cached_tokens": 4000,
			"cache_write_tokens": 7000,
			"cache_write_tokens_details": {"ttl_30m_tokens": 3000, "ttl_12h_tokens": 4000}
		},
		"output_tokens": 1000
	}`, input)
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		t.Fatal(err)
	}
	usage := &Usage{User: &models.User{Rates: 1, Factor: 1}}
	mergeUsageSnapshot(usage, parseCanonicalUsageSnapshot(raw), usageMergeOptions{overwriteInput: true, overwriteOutput: true})
	return usage
}

func TestMessagesCacheWritesMatchResponsesBilling(t *testing.T) {
	const body = `{"input_tokens":1000,"cache_read_input_tokens":4000,"cache_creation_input_tokens":7000,` +
		`"cache_creation":{"ttl_30m_tokens":3000,"ttl_12h_tokens":4000},"output_tokens":1000}`
	native := openAICacheWriteUsage(t, 12000)
	model := ChatModel{Rates: 1, InputText: 8, CachedText: 0.4, CacheWrite: 10, OutputText: 40}
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			usage := &Usage{
				User:              &models.User{Rates: 1, Factor: 1},
				PromptDetails:     map[string]float64{},
				CompletionDetails: map[string]float64{},
				CachedDetails:     map[string]float64{},
			}
			if stream {
				tracker := newSSEUsageTracker()
				tracker.WriteChunk([]byte(`data: {"type":"message_start","message":{"usage":{"input_tokens":0,"output_tokens":0}}}` + "\n\n"))
				tracker.WriteChunk([]byte(`data: {"type":"message_delta","usage":` + body + `}` + "\n\n"))
				tracker.WriteChunk([]byte(`data: {"type":"message_stop"}` + "\n\n"))
				if !tracker.Apply(usage) {
					t.Fatal("missing message_delta usage")
				}
			} else {
				var raw map[string]interface{}
				if err := json.Unmarshal([]byte(body), &raw); err != nil {
					t.Fatal(err)
				}
				applyUsagePayload(usage, raw)
			}
			q := resolveChatBillingQuantities(usage)
			requireFloatEqual(t, "fresh", q.InputText, 1000)
			requireFloatEqual(t, "read", q.CachedText, 4000)
			requireFloatEqual(t, "30m", q.InputCacheWrite, 3000)
			requireFloatEqual(t, "12h", q.InputCacheWrite12h, 4000)
			requireFloatEqual(t, "no duplicate write", q.CacheWrite, 0)
			summary := tokenSummaryFromUsage(usage)
			requireFloatEqual(t, "summary input", summary.InputTotal, 12000)
			requireFloatEqual(t, "summary fresh", summary.InputUncached, 1000)
			requireFloatEqual(t, "summary read", summary.CacheRead, 4000)
			requireFloatEqual(t, "summary write", summary.CacheWrite, 7000)
			input, cached := sessionContextTokens(usage)
			requireFloatEqual(t, "session input", input, 12000)
			requireFloatEqual(t, "session cached", cached, 11000)
			requireFloatEqual(t, "charge", calculateChatCreditUsed(usage, model), calculateChatCreditUsed(native, model))
			plain := model
			plain.CacheWrite = 0
			requireFloatEqual(t, "no write price", calculateChatCreditUsed(usage, plain), calculateChatCreditUsed(native, plain))
		})
	}
}

func TestMessagesCacheWriteTTLBoundsAndNativePricing(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		key                          string
		value, native, regular, long float64
	}{
		{"native Claude", "cache_creation.ephemeral_1h_input_tokens", 6, 6, 0, 0},
		{"30m only", "cache_creation.ttl_30m_tokens", 6, 0, 6, 0},
		{"excess 12h", "cache_creation.ttl_12h_tokens", 8, 0, 0, 6},
		{"negative 12h", "cache_creation.ttl_12h_tokens", -1, 0, 6, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := resolveChatBillingQuantities(&Usage{Prompt: 3, CachedDetails: map[string]float64{
				"cache_creation_input_tokens": 6, tc.key: tc.value,
			}})
			requireFloatEqual(t, "fresh", q.InputText, 3)
			requireFloatEqual(t, "native", q.CacheWrite, tc.native)
			requireFloatEqual(t, "regular", q.InputCacheWrite, tc.regular)
			requireFloatEqual(t, "long", q.InputCacheWrite12h, tc.long)
		})
	}
}

func TestOpenAIUsageBillsCacheWritesAndUltrafast(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	base, ok := pricing.ChatPricing["gpt-6.2-astra"]
	if !ok {
		t.Fatal("missing pricing for gpt-6.2-astra")
	}

	for _, tc := range []struct {
		name                 string
		input                float64
		requested, responded string
		want                 float64
	}{
		// 1,000 ordinary * $8 + 4,000 reads * $0.40 + 3,000 30-minute writes
		// * $10 + 4,000 12-hour writes * $20 + 1,000 output * $40.
		{"standard", 12000, "", "", 0.1596},
		{"fast", 12000, "priority", "priority", 0.1596 * 2},
		{"ultrafast", 12000, "ultrafast", "ultrafast", 0.1596 * 6},
		{"ultrafast requested, tier unreported", 12000, "ultrafast", "", 0.1596 * 6},
		{"ultrafast requested, standard served", 12000, "ultrafast", "default", 0.1596},
		// Above 272K the long-context rates apply to every bucket:
		// 289,000 * $16 + 4,000 * $0.80 + 3,000 * $20 + 4,000 * $40 + 1,000 * $60.
		{"long context", 300000, "", "", 4.9072},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := openAICacheWriteUsage(t, tc.input)
			usage.RequestedSpeed = billingSpeedFromServiceTier(tc.requested)
			usage.ResponseSpeed = billingSpeedFromServiceTier(tc.responded)
			resolved, _ := resolveChatContextTierPricing(base, usage)
			requireFloatEqual(t, "charge", calculateChatCreditUsed(usage, resolved), tc.want*resolved.Rates)
		})
	}

	// Without a write price, writes stay ordinary input, and Ultrafast is
	// six times the standard rate even without a fast multiplier.
	plain := ChatModel{InputText: 1, CachedText: 0.1, OutputText: 2, Rates: 1}
	usage := openAICacheWriteUsage(t, 12000)
	// 8,000 input * $1 + 4,000 reads * $0.10 + 1,000 output * $2.
	requireFloatEqual(t, "no write price", calculateChatCreditUsed(usage, plain), 0.0104)
	usage.ResponseSpeed = billingSpeedUltrafast
	requireFloatEqual(t, "ultrafast without fast multiplier", calculateChatCreditUsed(usage, plain), 0.0104*6)

	// The usage summary shows the same split the charge is computed from.
	summary, billed := tokenSummaryFromUsage(usage), resolveChatBillingQuantities(usage)
	requireFloatEqual(t, "summary input", summary.InputUncached, billed.InputText)
	requireFloatEqual(t, "summary cache reads", summary.CacheRead, billed.CachedText)
	requireFloatEqual(t, "summary cache writes", summary.CacheWrite, billed.InputCacheWrite+billed.InputCacheWrite12h)
}

func TestOpenAIGPT56SolPricingMatchesOfficialRates(t *testing.T) {
	loadTestPricing(t)

	got, ok := getEffectivePricing(0).ChatPricing["gpt-5.6-sol"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-5.6-sol")
	}

	requireFloatEqual(t, "gpt-5.6-sol.cache_write", got.CacheWrite, 5)
	requireFloatEqual(t, "gpt-5.6-sol.cached_text", got.CachedText, 0.4)
	requireFloatEqual(t, "gpt-5.6-sol.input_text", got.InputText, 4)
	requireFloatEqual(t, "gpt-5.6-sol.output_text", got.OutputText, 20)
	if len(got.ContextTiers) != 1 {
		t.Fatalf("expected one context tier for gpt-5.6-sol, got %d", len(got.ContextTiers))
	}
	requireFloatEqual(t, "gpt-5.6-sol.threshold", got.ContextTiers[0].InputThreshold, 272000)
	requireFloatEqual(t, "gpt-5.6-sol.context_cache_write", got.ContextTiers[0].CacheWrite, 10)
	requireFloatEqual(t, "gpt-5.6-sol.context_cached_text", got.ContextTiers[0].CachedText, 0.8)
	requireFloatEqual(t, "gpt-5.6-sol.context_input_text", got.ContextTiers[0].InputText, 8)
	requireFloatEqual(t, "gpt-5.6-sol.context_output_text", got.ContextTiers[0].OutputText, 30)
}

func TestOpenAIGPT56TerraPricingMatchesOfficialRates(t *testing.T) {
	loadTestPricing(t)

	got, ok := getEffectivePricing(0).ChatPricing["gpt-5.6-terra"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-5.6-terra")
	}

	requireFloatEqual(t, "gpt-5.6-terra.cache_write", got.CacheWrite, 2.5)
	requireFloatEqual(t, "gpt-5.6-terra.cached_text", got.CachedText, 0.2)
	requireFloatEqual(t, "gpt-5.6-terra.input_text", got.InputText, 2)
	requireFloatEqual(t, "gpt-5.6-terra.output_text", got.OutputText, 12)
	if len(got.ContextTiers) != 1 {
		t.Fatalf("expected one context tier for gpt-5.6-terra, got %d", len(got.ContextTiers))
	}
	requireFloatEqual(t, "gpt-5.6-terra.threshold", got.ContextTiers[0].InputThreshold, 272000)
	requireFloatEqual(t, "gpt-5.6-terra.context_cache_write", got.ContextTiers[0].CacheWrite, 5)
	requireFloatEqual(t, "gpt-5.6-terra.context_cached_text", got.ContextTiers[0].CachedText, 0.4)
	requireFloatEqual(t, "gpt-5.6-terra.context_input_text", got.ContextTiers[0].InputText, 4)
	requireFloatEqual(t, "gpt-5.6-terra.context_output_text", got.ContextTiers[0].OutputText, 18)
}

func TestOpenAIGPTImage2PricingMatchesOfficialRates(t *testing.T) {
	loadTestPricing(t)

	cases := []struct {
		model       string
		cachedText  float64
		cachedImage float64
		inputText   float64
		inputImage  float64
		outputImage float64
	}{
		{
			model:       "gpt-image-2",
			cachedText:  1.25,
			cachedImage: 2,
			inputText:   5,
			inputImage:  8,
			outputImage: 30,
		},
		{
			model:       "gpt-image-2.6-sunburst",
			cachedText:  1.25,
			cachedImage: 2,
			inputText:   5,
			inputImage:  8,
			outputImage: 30,
		},
		{
			model:       "gpt-image-2.6-flare",
			cachedText:  1.25,
			cachedImage: 2,
			inputText:   5,
			inputImage:  8,
			outputImage: 30,
		},
	}

	pricing := getEffectivePricing(0).ChatPricing
	for _, tc := range cases {
		got, ok := pricing[tc.model]
		if !ok {
			t.Fatalf("expected pricing entry for %s", tc.model)
		}
		requireFloatEqual(t, tc.model+".cached_text", got.CachedText, tc.cachedText)
		requireFloatEqual(t, tc.model+".cached_image", got.CachedImage, tc.cachedImage)
		requireFloatEqual(t, tc.model+".input_text", got.InputText, tc.inputText)
		requireFloatEqual(t, tc.model+".input_image", got.InputImage, tc.inputImage)
		requireFloatEqual(t, tc.model+".output_image", got.OutputImage, tc.outputImage)
	}
}

func TestOpenAIGPTImage2BillsImageInputByTokensNotImageCount(t *testing.T) {
	loadTestPricing(t)

	m, ok := getEffectivePricing(0).ChatPricing["gpt-image-2"]
	if !ok {
		t.Fatal("expected pricing entry for gpt-image-2")
	}

	usage := &Usage{
		Prompt:     4394,
		Completion: 69,
		ImageN:     1,
		PromptDetails: map[string]float64{
			"cached_tokens": 2560,
		},
		CachedDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		User:              &models.User{Rates: 1, Factor: 7},
	}

	requireFloatEqual(t, "gpt-image-2.corrected_credit", calculateChatCreditUsed(usage, m), 0.10108*m.Rates)
}
