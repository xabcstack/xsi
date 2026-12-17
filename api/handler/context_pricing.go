package handler

import "sort"

func resolveChatContextTierPricing(base ChatModel, usage *Usage) (ChatModel, bool) {
	tier, applied := resolveApplicableChatContextPricing(base, usage)
	if !applied {
		return base, false
	}
	return applyChatContextPricing(base, tier), true
}

func resolveApplicableChatContextPricing(base ChatModel, usage *Usage) (ChatContextPricing, bool) {
	if usage == nil {
		return ChatContextPricing{}, false
	}

	// ContextTiers are normalized when pricing is loaded or cloned, so the hot
	// path can reuse the pre-sorted slice without extra allocations.
	tiers := base.ContextTiers
	if len(tiers) == 0 {
		return ChatContextPricing{}, false
	}

	inputTotal := tokenSummaryFromUsage(usage).InputTotal
	var matched ChatContextPricing
	var applied bool
	for _, tier := range tiers {
		if tier.InputThreshold <= 0 {
			continue
		}
		if inputTotal <= tier.InputThreshold {
			break
		}
		matched = tier
		applied = true
	}

	return matched, applied
}

func applyChatContextPricing(base ChatModel, tier ChatContextPricing) ChatModel {
	resolved := base
	if tier.CacheWrite > 0 {
		resolved.CacheWrite = tier.CacheWrite
	}
	if tier.CachedText > 0 {
		resolved.CachedText = tier.CachedText
	}
	if tier.CachedAudio > 0 {
		resolved.CachedAudio = tier.CachedAudio
	}
	if tier.CachedImage > 0 {
		resolved.CachedImage = tier.CachedImage
	}
	if tier.InputText > 0 {
		resolved.InputText = tier.InputText
	}
	if tier.InputAudio > 0 {
		resolved.InputAudio = tier.InputAudio
	}
	if tier.InputImage > 0 {
		resolved.InputImage = tier.InputImage
	}
	if tier.ReasonText > 0 {
		resolved.ReasonText = tier.ReasonText
	}
	if tier.OutputText > 0 {
		resolved.OutputText = tier.OutputText
	}
	if tier.OutputAudio > 0 {
		resolved.OutputAudio = tier.OutputAudio
	}
	if tier.OutputImage > 0 {
		resolved.OutputImage = tier.OutputImage
	}
	if tier.Call > 0 {
		resolved.Call = tier.Call
	}
	if tier.Find > 0 {
		resolved.Find = tier.Find
	}
	if tier.Page > 0 {
		resolved.Page = tier.Page
	}
	if tier.Query > 0 {
		resolved.Query = tier.Query
	}
	if tier.Rates > 0 {
		resolved.Rates = tier.Rates
	}

	return resolved
}

func normalizeAllPricing(pricing *AllPricing) {
	if pricing == nil {
		return
	}
	normalizeChatPricingMap(pricing.ChatPricing)
	normalizeChatPricingMap(pricing.FineTuningPricing)
}

func normalizeChatPricingMap(pricing map[string]ChatModel) {
	for model, chatModel := range pricing {
		pricing[model] = normalizeChatModel(chatModel)
	}
}

func normalizeChatModel(model ChatModel) ChatModel {
	normalized := cloneChatModel(model)
	tiers := normalizedChatContextTiers(model)
	if len(tiers) == 0 {
		normalized.ContextTiers = nil
		return normalized
	}

	normalized.ContextTiers = tiers
	return normalized
}

func normalizedChatContextTiers(model ChatModel) []ChatContextPricing {
	tiers := cloneChatContextPricingSlice(model.ContextTiers)
	if len(tiers) == 0 {
		return nil
	}
	sort.SliceStable(tiers, func(i, j int) bool {
		return tiers[i].InputThreshold < tiers[j].InputThreshold
	})

	deduped := make([]ChatContextPricing, 0, len(tiers))
	for _, tier := range tiers {
		if n := len(deduped); n > 0 && deduped[n-1].InputThreshold == tier.InputThreshold {
			deduped[n-1] = tier
			continue
		}
		deduped = append(deduped, tier)
	}

	return deduped
}

func cloneChatModel(model ChatModel) ChatModel {
	cloned := model
	cloned.ContextTiers = cloneChatContextPricingSlice(model.ContextTiers)
	return cloned
}

func cloneChatContextPricingSlice(pricing []ChatContextPricing) []ChatContextPricing {
	if len(pricing) == 0 {
		return nil
	}
	cloned := make([]ChatContextPricing, len(pricing))
	copy(cloned, pricing)
	return cloned
}

func hasChatContextPricingOverrides(tier ChatContextPricing) bool {
	return tier.CacheWrite > 0 ||
		tier.CachedText > 0 ||
		tier.CachedAudio > 0 ||
		tier.CachedImage > 0 ||
		tier.InputText > 0 ||
		tier.InputAudio > 0 ||
		tier.InputImage > 0 ||
		tier.ReasonText > 0 ||
		tier.OutputText > 0 ||
		tier.OutputAudio > 0 ||
		tier.OutputImage > 0 ||
		tier.Call > 0 ||
		tier.Find > 0 ||
		tier.Page > 0 ||
		tier.Query > 0 ||
		tier.Rates > 0
}
