package handler

import "testing"

func TestResolveChatBillingQuantitiesUsesPromptCachedTokensFallback(t *testing.T) {
	usage := &Usage{
		Prompt:        1449,
		Completion:    5,
		CachedDetails: map[string]float64{},
		PromptDetails: map[string]float64{
			"cached_tokens": 1280,
		},
		CompletionDetails: map[string]float64{},
	}

	q := resolveChatBillingQuantities(usage)

	if q.CachedText != 1280 {
		t.Fatalf("expected cached text 1280, got %v", q.CachedText)
	}
	if q.InputText != 169 {
		t.Fatalf("expected uncached input text 169, got %v", q.InputText)
	}
}

func TestResolveChatBillingQuantitiesUsesCachedDetailsCachedTokensFallback(t *testing.T) {
	usage := &Usage{
		Prompt:     1000,
		Completion: 10,
		CachedDetails: map[string]float64{
			"cached_tokens": 300,
		},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	q := resolveChatBillingQuantities(usage)

	if q.CachedText != 300 {
		t.Fatalf("expected cached text 300, got %v", q.CachedText)
	}
	if q.InputText != 700 {
		t.Fatalf("expected uncached input text 700, got %v", q.InputText)
	}
}

func TestResolveChatBillingQuantitiesSubtractsDetailedCachedTextOnce(t *testing.T) {
	usage := &Usage{
		Prompt:     900,
		Completion: 20,
		CachedDetails: map[string]float64{
			"text_tokens": 600,
		},
		PromptDetails: map[string]float64{
			"text_tokens":   900,
			"cached_tokens": 600,
		},
		CompletionDetails: map[string]float64{},
	}

	q := resolveChatBillingQuantities(usage)

	if q.CachedText != 600 {
		t.Fatalf("expected cached text 600, got %v", q.CachedText)
	}
	if q.InputText != 300 {
		t.Fatalf("expected uncached input text 300, got %v", q.InputText)
	}
}

func TestParseUsageMetadataFallsBackToCachedContentTokenCount(t *testing.T) {
	usage := &Usage{
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	parseUsageMetadata(map[string]interface{}{
		"promptTokenCount":        100.0,
		"cachedContentTokenCount": 80.0,
	}, usage)

	if usage.CachedDetails["cached_tokens"] != 80 {
		t.Fatalf("expected cached tokens 80, got %v", usage.CachedDetails["cached_tokens"])
	}

	q := resolveChatBillingQuantities(usage)
	if q.CachedText != 80 {
		t.Fatalf("expected cached text 80, got %v", q.CachedText)
	}
	if q.InputText != 20 {
		t.Fatalf("expected uncached input text 20, got %v", q.InputText)
	}
}
