package handler

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"xsi/models"
)

func opus5FastPricingFixture() ChatModel {
	return ChatModel{
		CacheWrite:          10,
		CachedText:          0.5,
		InputText:           5,
		OutputText:          25,
		Query:               0.01,
		Call:                0.03,
		FastTokenMultiplier: 2,
		Rates:               1.25,
	}
}

func opus5FastUsageFixture() *Usage {
	return &Usage{
		Prompt:     1000,
		Completion: 200,
		CachedDetails: map[string]float64{
			"cache_creation_input_tokens":              300,
			"cache_creation.ephemeral_5m_input_tokens": 200,
			"cache_creation.ephemeral_1h_input_tokens": 100,
			"cache_read_input_tokens":                  400,
		},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		User:              &models.User{Rates: 1, Factor: 1},
		StatusCode:        http.StatusOK,
	}
}

func TestOpus5FastPricingUsesResponseSpeedAndRequestFallback(t *testing.T) {
	tests := []struct {
		name           string
		requestSpeed   string
		responseSpeed  string
		wantSpeed      string
		wantSource     string
		wantMultiplier float64
		wantCredit     float64
	}{
		{name: "response fast", responseSpeed: "fast", wantSpeed: "fast", wantSource: "response", wantMultiplier: 2, wantCredit: 0.033},
		{name: "response standard overrides request fast", requestSpeed: "fast", responseSpeed: "standard", wantSpeed: "standard", wantSource: "response", wantMultiplier: 1, wantCredit: 0.0165},
		{name: "request fast protects missing response speed", requestSpeed: "fast", wantSpeed: "fast", wantSource: "request_fallback", wantMultiplier: 2, wantCredit: 0.033},
		{name: "default standard", wantSpeed: "standard", wantSource: "default", wantMultiplier: 1, wantCredit: 0.0165},
	}

	model := opus5FastPricingFixture()
	model.Call = 0
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			usage := opus5FastUsageFixture()
			usage.RequestedSpeed = tt.requestSpeed
			usage.ResponseSpeed = tt.responseSpeed

			resolved := resolveFastBilling(usage, model)
			if resolved.Speed != tt.wantSpeed || resolved.Source != tt.wantSource {
				t.Fatalf("speed resolution = %#v, want speed=%q source=%q", resolved, tt.wantSpeed, tt.wantSource)
			}
			requireFloatEqual(t, "fast multiplier", resolved.Multiplier, tt.wantMultiplier)
			requireFloatEqual(t, "credit", calculateChatCreditUsed(usage, model), tt.wantCredit)
		})
	}
}

func TestFastMultiplierAppliesOnlyToTokenCharges(t *testing.T) {
	model := opus5FastPricingFixture()
	usage := opus5FastUsageFixture()
	usage.ResponseSpeed = "fast"
	usage.QueryN = 2
	usage.ImageCost = 0.04

	// Token subtotal: $0.033 after fast and Rates. Non-token subtotal remains
	// 2*$0.01*1.25 + $0.03 + $0.04 = $0.095.
	requireFloatEqual(t, "token-only fast pricing", calculateChatCreditUsed(usage, model), 0.128)
}

func TestCacheCreationUsesAggregateOnceAndFallsBackToBreakdown(t *testing.T) {
	model := opus5FastPricingFixture()
	model.Call = 0

	withAggregate := opus5FastUsageFixture()
	requireFloatEqual(t, "aggregate with breakdown", calculateChatCreditUsed(withAggregate, model), 0.0165)

	breakdownOnly := opus5FastUsageFixture()
	delete(breakdownOnly.CachedDetails, "cache_creation_input_tokens")
	requireFloatEqual(t, "breakdown fallback", calculateChatCreditUsed(breakdownOnly, model), 0.0165)
}

func TestFastPricingPreservesUserRatesAndFactor(t *testing.T) {
	model := opus5FastPricingFixture()
	model.Call = 0
	usage := opus5FastUsageFixture()
	usage.ResponseSpeed = "fast"
	usage.User.Rates = 1.5
	usage.User.Factor = 2

	requireFloatEqual(t, "fast user multipliers", calculateChatCreditUsed(usage, model), 0.099)
}

func TestFastSpeedDoesNotChangeModelsWithoutMultiplier(t *testing.T) {
	model := opus5FastPricingFixture()
	model.FastTokenMultiplier = 0
	model.Call = 0
	usage := opus5FastUsageFixture()
	usage.ResponseSpeed = "fast"

	resolved := resolveFastBilling(usage, model)
	requireFloatEqual(t, "unconfigured multiplier", resolved.Multiplier, 1)
	requireFloatEqual(t, "unconfigured credit", calculateChatCreditUsed(usage, model), 0.0165)
}

func TestRequestedSpeedFromBodyNormalizesKnownValues(t *testing.T) {
	if got := requestedSpeedFromBody([]byte(`{"speed":" FAST "}`)); got != billingSpeedFast {
		t.Fatalf("requested speed = %q, want %q", got, billingSpeedFast)
	}
	if got := requestedSpeedFromBody([]byte(`{"speed":"turbo"}`)); got != "" {
		t.Fatalf("unknown requested speed = %q, want empty", got)
	}
	if got := requestedSpeedFromBody([]byte(`not-json`)); got != "" {
		t.Fatalf("invalid JSON requested speed = %q, want empty", got)
	}
}

func loadDefaultPricingFixture(t *testing.T) AllPricing {
	t.Helper()
	data, err := os.ReadFile("../pricing.json")
	if err != nil {
		t.Fatalf("read pricing.json: %v", err)
	}
	var pricing AllPricing
	if err := json.Unmarshal(data, &pricing); err != nil {
		t.Fatalf("decode pricing.json: %v", err)
	}
	return pricing
}

func TestDefaultSonnetPricingUsesOfficialRates(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)

	// Anthropic made the $2/$10 launch prices permanent on 2026-08-10;
	// the previously announced September price increase was cancelled.
	// Sonnet 5.5 uses the same rates, including the catalog's unified 1h cache write rate.
	// https://platform.claude.com/docs/en/about-claude/pricing
	for _, model := range []string{"claude-sonnet-5-5"} {
		configured, ok := pricing.ChatPricing[model]
		if !ok {
			t.Fatalf("expected pricing entry for %s", model)
		}
		requireFloatEqual(t, model+" cache write", configured.CacheWrite, 4)
		requireFloatEqual(t, model+" cached text", configured.CachedText, 0.2)
		requireFloatEqual(t, model+" input text", configured.InputText, 2)
		requireFloatEqual(t, model+" output text", configured.OutputText, 10)
		requireFloatEqual(t, model+" input image", configured.InputImage, 0.0032)

		usage := &Usage{
			Prompt:            204,
			Completion:        13,
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
			CachedDetails:     map[string]float64{},
			User:              &models.User{Rates: 1, Factor: 1},
		}
		requireFloatEqual(t, model+" observed sample charge", calculateChatCreditUsed(usage, configured), 0.000538*configured.Rates)
	}
}

func TestDefaultPricingConfiguresFastForCurrentOpusModels(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)

	for _, model := range []string{"claude-opus-5-5"} {
		configured, ok := pricing.ChatPricing[model]
		if !ok {
			t.Fatalf("expected %s pricing", model)
		}
		requireFloatEqual(t, model+" fast multiplier", configured.FastTokenMultiplier, 2)
	}
}

func TestDefaultOpus55PricingBillsCacheAndFastTokens(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	configured, ok := pricing.ChatPricing["claude-opus-5-5"]
	if !ok {
		t.Fatal("missing pricing for claude-opus-5-5")
	}
	usage := opus5FastUsageFixture()
	usage.QueryN = 2
	// 1,000 input * $4 + 200 output * $20 + 300 cache writes * $8
	// + 400 cache reads * $0.20 = $0.01048. CacheWrite retains the
	// catalog's unified 1h rate. Search calls are $0.01 each at either speed.
	requireFloatEqual(t, "standard charge", calculateChatCreditUsed(usage, configured), 0.03048*configured.Rates)
	usage.ResponseSpeed = billingSpeedFast
	requireFloatEqual(t, "fast tokens plus standard search", calculateChatCreditUsed(usage, configured), 0.04096*configured.Rates)
}

func TestDefaultFable52PricingBillsCacheAndFastTokens(t *testing.T) {
	pricing := loadDefaultPricingFixture(t)
	configured, ok := pricing.ChatPricing["claude-fable-5-2"]
	if !ok {
		t.Fatal("missing pricing for claude-fable-5-2")
	}
	usage := opus5FastUsageFixture()
	usage.QueryN = 2
	// 1,000 input * $8 + 200 output * $40 + 300 cache writes * $16
	// + 400 cache reads * $0.20 = $0.02088. Both cache durations use
	// the catalog's 1h write rate; two search calls add $0.02 at either speed.
	requireFloatEqual(t, "standard charge", calculateChatCreditUsed(usage, configured), 0.04088*configured.Rates)
	usage.ResponseSpeed = billingSpeedFast
	requireFloatEqual(t, "fast tokens plus standard search", calculateChatCreditUsed(usage, configured), 0.06176*configured.Rates)
}

func TestFastPricingKeepsExistingNonBillableErrorFallback(t *testing.T) {
	usage := opus5FastUsageFixture()
	usage.StatusCode = http.StatusTooManyRequests
	usage.RequestedSpeed = "fast"
	pricing := &EffectivePricing{ChatPricing: map[string]ChatModel{"claude-opus-5": opus5FastPricingFixture()}}

	credit, modelRates, call := calculateUsageCharge(usage, "claude-opus-5", pricing)
	requireFloatEqual(t, "fallback credit", credit, 0.24)
	requireFloatEqual(t, "fallback model rates", modelRates, 1)
	requireFloatEqual(t, "fallback call", call, 0)
}
