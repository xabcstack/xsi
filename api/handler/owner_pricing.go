package handler

import (
	"encoding/json"
	"log"
	"slices"
	"sync"

	"xsi/conf"
	"xsi/internal/xstring"
)

// EffectivePricing 表示合并后的(系统默认 + Owner 覆盖)的价格视图
type EffectivePricing struct {
	ChatPricing       map[string]ChatModel
	ImgPricing        map[string]ImgModel
	VideoPricing      map[string]VideoModel
	AudioPricing      map[string]AudioModel
	CallPricing       map[string]CallModel
	RerankPricing     map[string]RerankModel
	FineTuningPricing map[string]ChatModel

	// 系统模型 + Owner 自定义模型的模糊匹配索引；没有自定义模型时为 nil，
	// 直接复用系统索引
	matcher *xstring.ModelMatcher
}

func (ep *EffectivePricing) modelMatcher() *xstring.ModelMatcher {
	if ep != nil && ep.matcher != nil {
		return ep.matcher
	}
	return modelMatcher
}

// ownerPricingEntry pairs the parsed pricing view with the raw JSON it was
// built from. OwnerConfig is copy-on-write, so an unchanged config keeps the
// same backing string and the equality check below short-circuits on the data
// pointer — no per-request hashing or []byte copy of the whole document.
type ownerPricingEntry struct {
	raw string
	ep  *EffectivePricing
}

var (
	// 缓存每个 OID 的有效价格
	ownerPricingCache sync.Map // map[uint]*ownerPricingEntry
	defaultEffective  = &EffectivePricing{
		ChatPricing:       ChatPricing,
		ImgPricing:        ImgPricing,
		VideoPricing:      VideoPricing,
		AudioPricing:      AudioPricing,
		CallPricing:       CallPricing,
		RerankPricing:     RerankPricing,
		FineTuningPricing: FineTuningPricing,
	}
)

func getEffectivePricing(oid uint) *EffectivePricing {
	if oid == 0 {
		return defaultEffective
	}

	cfg := conf.OwnerConfigs.GetOrLoadConfig(oid)
	raw := cfg.Pricing
	if raw == "" {
		// Drop both the parsed overlay and its raw backing string when pricing is
		// cleared; otherwise the last (potentially large) document stays retained
		// for the lifetime of the process.
		ownerPricingCache.Delete(oid)
		return defaultEffective
	}

	if v, ok := ownerPricingCache.Load(oid); ok {
		if entry := v.(*ownerPricingEntry); entry.raw == raw {
			return entry.ep
		}
	}

	// 解析覆盖内容
	var ov AllPricing
	if err := json.Unmarshal([]byte(raw), &ov); err != nil {
		log.Printf("invalid PRICING json for oid=%d: %v", oid, err)
		ownerPricingCache.Store(oid, &ownerPricingEntry{raw: raw, ep: defaultEffective})
		return defaultEffective
	}
	normalizeAllPricing(&ov)

	ep := cloneDefaults()
	// Owner 可以覆盖系统默认定价，也可以新增自定义模型定价
	// 简单清晰的完整替换逻辑：Owner 定义的模型定价完整覆盖系统默认
	if ov.ChatPricing != nil {
		for k, v := range ov.ChatPricing {
			ep.ChatPricing[k] = cloneChatModel(v)
		}
	}
	if ov.ImgPricing != nil {
		for k, v := range ov.ImgPricing {
			// 深拷贝 sizes 以免共享
			cp := v
			if v.Sizes != nil {
				cp.Sizes = make(map[string]float64, len(v.Sizes))
				for sk, sv := range v.Sizes {
					cp.Sizes[sk] = sv
				}
			}
			ep.ImgPricing[k] = cp
		}
	}
	if ov.VideoPricing != nil {
		for k, v := range ov.VideoPricing {
			ep.VideoPricing[k] = cloneVideoModel(v)
		}
	}
	if ov.AudioPricing != nil {
		for k, v := range ov.AudioPricing {
			ep.AudioPricing[k] = v
		}
	}
	if ov.CallPricing != nil {
		for k, v := range ov.CallPricing {
			ep.CallPricing[k] = v
		}
	}
	if ov.RerankPricing != nil {
		for k, v := range ov.RerankPricing {
			ep.RerankPricing[k] = v
		}
	}
	if ov.FineTuningPricing != nil {
		for k, v := range ov.FineTuningPricing {
			ep.FineTuningPricing[k] = cloneChatModel(v)
		}
	}

	// 计算 Owner 新增的自定义模型列表（不在系统默认中的），
	// 与系统 modelList 一起建模糊匹配索引
	var customModels []string
	for model := range ep.ChatPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}
	for model := range ep.ImgPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}
	for model := range ep.VideoPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}
	for model := range ep.AudioPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}
	for model := range ep.CallPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}
	for model := range ep.RerankPricing {
		if !allModels[model] {
			customModels = append(customModels, model)
		}
	}

	if len(customModels) > 0 {
		ep.matcher = xstring.NewModelMatcher(append(slices.Clone(modelList), customModels...))
	}

	ownerPricingCache.Store(oid, &ownerPricingEntry{raw: raw, ep: ep})
	return ep
}

func cloneDefaults() *EffectivePricing {
	ep := &EffectivePricing{
		ChatPricing:       make(map[string]ChatModel, len(ChatPricing)),
		ImgPricing:        make(map[string]ImgModel, len(ImgPricing)),
		VideoPricing:      make(map[string]VideoModel, len(VideoPricing)),
		AudioPricing:      make(map[string]AudioModel, len(AudioPricing)),
		CallPricing:       make(map[string]CallModel, len(CallPricing)),
		RerankPricing:     make(map[string]RerankModel, len(RerankPricing)),
		FineTuningPricing: make(map[string]ChatModel, len(FineTuningPricing)),
	}
	for k, v := range ChatPricing {
		ep.ChatPricing[k] = cloneChatModel(v)
	}
	for k, v := range ImgPricing {
		cp := v
		if v.Sizes != nil {
			cp.Sizes = make(map[string]float64, len(v.Sizes))
			for sk, sv := range v.Sizes {
				cp.Sizes[sk] = sv
			}
		}
		ep.ImgPricing[k] = cp
	}
	for k, v := range VideoPricing {
		ep.VideoPricing[k] = cloneVideoModel(v)
	}
	for k, v := range AudioPricing {
		ep.AudioPricing[k] = v
	}
	for k, v := range CallPricing {
		ep.CallPricing[k] = v
	}
	for k, v := range RerankPricing {
		ep.RerankPricing[k] = v
	}
	for k, v := range FineTuningPricing {
		ep.FineTuningPricing[k] = cloneChatModel(v)
	}
	return ep
}

func cloneVideoModel(model VideoModel) VideoModel {
	cloned := model
	if model.Resolutions != nil {
		cloned.Resolutions = make(map[string]float64, len(model.Resolutions))
		for resolution, price := range model.Resolutions {
			cloned.Resolutions[resolution] = price
		}
	}
	return cloned
}
