package handler

import "xsi/repo"

func syncReasoningFromCompletionDetails(usage *Usage) {
	if usage == nil {
		return
	}
	if reasoning := usage.CompletionDetails["reasoning_tokens"]; reasoning > usage.Reasoning {
		usage.Reasoning = reasoning
	}
}

func tokenSummaryFromUsage(usage *Usage) TokenSummary {
	if usage == nil {
		return TokenSummary{}
	}
	syncReasoningFromCompletionDetails(usage)
	return tokenSummaryFromRaw(
		usage.Prompt,
		usage.Completion,
		usage.Reasoning,
		usage.CachedDetails,
		usage.PromptDetails,
		usage.CompletionDetails,
	)
}

func tokenSummaryFromUserStats(stats *repo.UserStats) TokenSummary {
	if stats == nil {
		return TokenSummary{}
	}
	return tokenSummaryFromModelStats(&stats.ModelStats)
}

func tokenSummaryFromModelStats(stats *repo.ModelStats) TokenSummary {
	if stats == nil {
		return TokenSummary{}
	}
	return tokenSummaryFromRaw(
		stats.Prompt,
		stats.Completion,
		stats.Reasoning,
		stats.CachedDetails,
		stats.PromptDetails,
		stats.CompletionDetails,
	)
}

func tokenSummaryFromRaw(
	prompt, completion, reasoning float64,
	cachedDetails, promptDetails, completionDetails map[string]float64,
) TokenSummary {
	prompt = max(prompt, 0)
	completion = max(completion, 0)
	reasoning = max(reasoning, 0)
	if detailReasoning := completionDetails["reasoning_tokens"]; detailReasoning > reasoning {
		reasoning = detailReasoning
	}

	anthropicCacheWrite := max(cachedDetails["cache_creation_input_tokens"], 0)
	if anthropicCacheWrite == 0 {
		// Match billing when an intermediary returns only the cache TTL
		// breakdown, so those input tokens still count toward context tiers.
		anthropicCacheWrite = max(cachedDetails["cache_creation.ephemeral_5m_input_tokens"], 0) +
			max(cachedDetails["cache_creation.ephemeral_1h_input_tokens"], 0)
	}
	anthropicCacheRead := max(cachedDetails["cache_read_input_tokens"], 0)
	// OpenAI-style cache reads and writes are already included in prompt
	// totals (cached_tokens counts the reads only), while Anthropic-style
	// cache read/write are tracked separately. Aggregated usage can contain
	// both styles at once, so they need to be combined instead of treated as
	// mutually exclusive.
	normalizedCacheRead := min(resolveNormalizedCacheRead(cachedDetails, promptDetails), prompt)
	normalizedCacheWrite := max(promptDetails["cache_write_tokens"], 0)
	cacheRead := anthropicCacheRead + normalizedCacheRead
	cacheWrite := anthropicCacheWrite + normalizedCacheWrite

	inputTotal := prompt + anthropicCacheRead + anthropicCacheWrite
	inputUncached := max(prompt-normalizedCacheRead-normalizedCacheWrite, 0)

	return TokenSummary{
		InputTotal:      inputTotal,
		InputUncached:   inputUncached,
		CacheRead:       cacheRead,
		CacheWrite:      cacheWrite,
		CacheRelated:    cacheRead + cacheWrite,
		OutputTotal:     completion,
		ReasoningOutput: reasoning,
		ProcessedTotal:  inputTotal + completion,
	}
}

func resolveNormalizedCacheRead(cachedDetails, promptDetails map[string]float64) float64 {
	modalityCache := max(cachedDetails["text_tokens"], 0) +
		max(cachedDetails["audio_tokens"], 0) +
		max(cachedDetails["image_tokens"], 0)
	if modalityCache > 0 {
		return modalityCache
	}
	if cached := max(cachedDetails["cached_tokens"], 0); cached > 0 {
		return cached
	}
	return max(promptDetails["cached_tokens"], 0)
}
