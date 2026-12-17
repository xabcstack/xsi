package handler

import (
	"math"
	"testing"

	"xsi/repo"
)

func nearlyEqualFloat(got, want float64) bool {
	return math.Abs(got-want) < 1e-9
}

func requireFloatEqual(t *testing.T, name string, got, want float64) {
	t.Helper()
	if !nearlyEqualFloat(got, want) {
		t.Fatalf("%s: expected %.0f, got %.0f", name, want, got)
	}
}

func TestTokenSummaryOpenAIUsesCachedInputAndReasoningDetails(t *testing.T) {
	usage := &Usage{
		Prompt:        173520,
		Completion:    329,
		CachedDetails: map[string]float64{},
		PromptDetails: map[string]float64{
			"cached_tokens": 12800,
		},
		CompletionDetails: map[string]float64{
			"reasoning_tokens": 264,
		},
	}

	summary := tokenSummaryFromUsage(usage)
	requireFloatEqual(t, "input_total", summary.InputTotal, 173520)
	requireFloatEqual(t, "input_uncached", summary.InputUncached, 160720)
	requireFloatEqual(t, "cache_read", summary.CacheRead, 12800)
	requireFloatEqual(t, "cache_write", summary.CacheWrite, 0)
	requireFloatEqual(t, "output_total", summary.OutputTotal, 329)
	requireFloatEqual(t, "reasoning_output", summary.ReasoningOutput, 264)
	requireFloatEqual(t, "processed_total", summary.ProcessedTotal, 173849)
}

func TestTokenSummaryAnthropicTreatsCacheReadWriteAsInput(t *testing.T) {
	stats := &repo.UserStats{
		ModelStats: repo.ModelStats{
			Prompt:     1,
			Completion: 185,
			CachedDetails: map[string]float64{
				"cache_creation_input_tokens": 574,
				"cache_read_input_tokens":     91877,
			},
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
		},
	}

	summary := tokenSummaryFromUserStats(stats)
	requireFloatEqual(t, "input_total", summary.InputTotal, 92452)
	requireFloatEqual(t, "input_uncached", summary.InputUncached, 1)
	requireFloatEqual(t, "cache_read", summary.CacheRead, 91877)
	requireFloatEqual(t, "cache_write", summary.CacheWrite, 574)
	requireFloatEqual(t, "processed_total", summary.ProcessedTotal, 92637)
}

func TestTokenSummaryMixedAggregateCombinesOpenAICacheAndAnthropicCache(t *testing.T) {
	summary := tokenSummaryFromRaw(
		110,
		9,
		0,
		map[string]float64{
			"cache_creation_input_tokens": 2,
			"cache_read_input_tokens":     5,
		},
		map[string]float64{
			"cached_tokens":      40,
			"cache_write_tokens": 30,
		},
		map[string]float64{},
	)

	requireFloatEqual(t, "input_total", summary.InputTotal, 117)
	requireFloatEqual(t, "input_uncached", summary.InputUncached, 40)
	requireFloatEqual(t, "cache_read", summary.CacheRead, 45)
	requireFloatEqual(t, "cache_write", summary.CacheWrite, 32)
	requireFloatEqual(t, "cache_related", summary.CacheRelated, 77)
	requireFloatEqual(t, "output_total", summary.OutputTotal, 9)
	requireFloatEqual(t, "processed_total", summary.ProcessedTotal, 126)
}

func TestTokenSummaryOpenAICountsCacheWritesInsideInput(t *testing.T) {
	// OpenAI's prompt-caching example: of 12,000 input tokens, 4,000 are cache
	// reads and 7,000 cache writes, all counted inside the input.
	usage := &Usage{
		Prompt:        12000,
		Completion:    1000,
		CachedDetails: map[string]float64{},
		PromptDetails: map[string]float64{
			"cached_tokens":      4000,
			"cache_write_tokens": 7000,
			"cache_write_tokens_details.ttl_30m_tokens": 3000,
			"cache_write_tokens_details.ttl_12h_tokens": 4000,
		},
		CompletionDetails: map[string]float64{},
	}

	summary := tokenSummaryFromUsage(usage)
	requireFloatEqual(t, "input_total", summary.InputTotal, 12000)
	requireFloatEqual(t, "input_uncached", summary.InputUncached, 1000)
	requireFloatEqual(t, "cache_read", summary.CacheRead, 4000)
	requireFloatEqual(t, "cache_write", summary.CacheWrite, 7000)
	requireFloatEqual(t, "cache_related", summary.CacheRelated, 11000)
	requireFloatEqual(t, "processed_total", summary.ProcessedTotal, 13000)

	// Writes are shown as reported, which is what billing charges, even when
	// a malformed usage reports more cache tokens than input.
	summary = tokenSummaryFromRaw(100, 0, 0, map[string]float64{}, map[string]float64{"cached_tokens": 80, "cache_write_tokens": 50}, map[string]float64{})
	requireFloatEqual(t, "malformed input_total", summary.InputTotal, 100)
	requireFloatEqual(t, "malformed input_uncached", summary.InputUncached, 0)
	requireFloatEqual(t, "malformed cache_write", summary.CacheWrite, 50)
}

func TestSyncReasoningFromCompletionDetails(t *testing.T) {
	usage := &Usage{
		CompletionDetails: map[string]float64{},
	}

	usage.CompletionDetails["reasoning_tokens"] = 7
	syncReasoningFromCompletionDetails(usage)

	requireFloatEqual(t, "reasoning", usage.Reasoning, 7)
	requireFloatEqual(t, "completion_detail_reasoning", usage.CompletionDetails["reasoning_tokens"], 7)
}
