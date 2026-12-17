package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"xsi/models"
)

func TestPublicPricingUsesIssuedPublicKey(t *testing.T) {
	env := newHandlerTestEnv(t)
	owner := env.createUser(t, testUserSeed{name: "pricetenant", email: "tenant@example.test", pid: 1, dna: ".1."})
	handler := PublicPricingHandler(env.p)
	for _, tc := range []struct {
		key    string
		status int
	}{
		{owner.PublicKey, http.StatusOK},
		{testPublicKey("unknown"), http.StatusNotFound},
		{owner.PublicKey[:31], http.StatusBadRequest},
		{owner.SecretKey, http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/x-pricing?public_key="+tc.key, nil))
		if rec.Code != tc.status {
			t.Fatalf("public pricing status = %d, want %d", rec.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			var catalog pricingCatalogResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
				t.Fatal(err)
			}
			if !catalog.Public || catalog.User != nil || catalog.OID != owner.ID || catalog.OID == publicPricingDefaultOwnerID {
				t.Fatal("expected the requested tenant's public pricing without account metadata")
			}
		}
	}
}

func TestBuildPricingCatalogRecordAppliesChatBillingMultipliers(t *testing.T) {
	record := makePricingCatalogRecord(
		"chat-call",
		"ChatPricing",
		"chat",
		"per_1m_tokens",
		ChatModel{InputText: 1, Call: 0.25, Rates: 1},
		true,
		ChatModel{InputText: 2, CachedText: 0.5, OutputText: 8, Call: 0.25, Rates: 3},
		3,
		2,
		4,
		8,
	)

	if got := record.Rates.Effective; got != 24 {
		t.Fatalf("effective multiplier = %v, want 24", got)
	}
	if got := record.Final["InputText"]; got != 48.0 {
		t.Fatalf("final InputText = %v, want 48", got)
	}
	if got := record.Final["CachedText"]; got != 12.0 {
		t.Fatalf("final CachedText = %v, want 12", got)
	}
	if got := record.Final["OutputText"]; got != 192.0 {
		t.Fatalf("final OutputText = %v, want 192", got)
	}
	if got := record.Final["Call"]; got != 2.0 {
		t.Fatalf("final Chat Call = %v, want 2", got)
	}
	if !record.Override || record.Custom {
		t.Fatalf("override/custom flags mismatch: override=%v custom=%v", record.Override, record.Custom)
	}
}

func TestBuildPricingCatalogResponseUsesAuthenticatedUserMultiplier(t *testing.T) {
	response := buildPricingCatalogResponse(0, &models.User{
		ID:     9,
		OID:    1,
		Rates:  1.5,
		Factor: 2,
	}, true)

	if response.Public {
		t.Fatal("authenticated pricing response should not be marked public")
	}
	if response.Currency != "CNY" {
		t.Fatalf("settlement currency = %q, want CNY", response.Currency)
	}
	if response.User == nil {
		t.Fatal("expected user metadata in authenticated pricing response")
	}
	if got := response.User.Multiplier; got != 3 {
		t.Fatalf("user multiplier = %v, want 3", got)
	}
	if len(response.Data) == 0 {
		t.Fatal("expected pricing records")
	}
}

func TestFinalPricingNumberDoesNotScaleFastTokenMultiplier(t *testing.T) {
	if got := finalPricingNumber("ChatPricing", "FastTokenMultiplier", 2, 3, 8); got != 2 {
		t.Fatalf("FastTokenMultiplier = %v, want raw value 2", got)
	}
}

func TestDefaultPricingSeparatesOriginalPricesFromCNYBilling(t *testing.T) {
	fixture := loadDefaultPricingFixture(t)
	pricing := &EffectivePricing{
		ChatPricing:       fixture.ChatPricing,
		ImgPricing:        fixture.ImgPricing,
		VideoPricing:      fixture.VideoPricing,
		AudioPricing:      fixture.AudioPricing,
		CallPricing:       fixture.CallPricing,
		RerankPricing:     fixture.RerankPricing,
		FineTuningPricing: fixture.FineTuningPricing,
	}
	// Account multipliers are independent of the model's currency conversion,
	// and each model converts at whatever Rates it is configured with:
	// original is the catalog price and charge the cost of usage at that price.
	const accountMultiplier = 1.5 * 2
	user := &models.User{Rates: 1.5, Factor: 2}
	records := buildPricingCatalogRecords(pricing, pricing, 1.5, 2, accountMultiplier)
	for _, tc := range []struct {
		model, field, group string
		original, charge    float64
		usage               Usage
	}{
		{model: "glm-5.3", field: "InputText", original: 8, charge: 0.008, usage: Usage{Prompt: 1000}},
		{model: "gpt-6.1-sol", field: "InputText", original: 2, charge: 0.002, usage: Usage{Prompt: 1000}},
		{model: "gpt-6-luna", field: "InputText", original: 0.1, charge: 0.0001, usage: Usage{Prompt: 1000}},
		{model: "claude-fable-5-2", field: "InputText", original: 8, charge: 0.008, usage: Usage{Prompt: 1000}},
		{model: liveModel, field: "Input", original: 0.05, charge: 0.05, usage: Usage{PromptDetails: map[string]float64{"duration_seconds": 60}}},
		{model: "grok-imagine-image-quality", field: "1k", group: "Sizes", original: 0.05, charge: 0.05, usage: Usage{ImageCost: 0.05}},
		{model: "grok-imagine-video-1.5", field: "1080p", group: "Resolutions", original: 0.25, charge: 0.25, usage: Usage{VideoCost: 0.25}},
		{model: "qwen3-rerank", field: "InputText", original: 0.5, charge: 0.0005, usage: Usage{Prompt: 1000}},
		{model: "omni-moderation-latest"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			var record *pricingCatalogRecord
			for i := range records {
				if records[i].ID == tc.model {
					record = &records[i]
					break
				}
			}
			if record == nil {
				t.Fatalf("missing pricing record for %s", tc.model)
			}
			tc.usage.User = user
			tc.usage.StatusCode = http.StatusOK
			charge, rates, _ := calculateUsageCharge(&tc.usage, tc.model, pricing)
			// The catalog shows the conversion rate that billing applies.
			requireFloatEqual(t, "original currency rate", record.Base["Rates"].(float64), rates)
			if tc.field != "" {
				base, effective, final := record.Base, record.Effective, record.Final
				if tc.group != "" {
					base = base[tc.group].(map[string]interface{})
					effective = effective[tc.group].(map[string]interface{})
					final = final[tc.group].(map[string]interface{})
				}
				requireFloatEqual(t, "original price", base[tc.field].(float64), tc.original)
				requireFloatEqual(t, "effective original price", effective[tc.field].(float64), tc.original)
				requireFloatEqual(t, "CNY catalog price", final[tc.field].(float64), tc.original*rates*accountMultiplier)
			}
			requireFloatEqual(t, "CNY charge", charge, tc.charge*rates*accountMultiplier)
		})
	}
}
