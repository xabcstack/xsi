package handler

import "encoding/json"

// firstCanonicalUsageEnvelope follows the response shapes emitted by the
// current Responses transports.  The owner is the object that contains the
// corresponding output array, so tool-use accounting remains attached to the
// same response envelope.
func firstCanonicalUsageEnvelope(root map[string]interface{}) (
	map[string]interface{},
	map[string]interface{},
	bool,
) {
	if root == nil {
		return nil, nil, false
	}
	if usage, ok := root["usage"].(map[string]interface{}); ok {
		return usage, root, true
	}
	if response, ok := root["response"].(map[string]interface{}); ok {
		if usage, ok := response["usage"].(map[string]interface{}); ok {
			return usage, response, true
		}
	}
	if data, ok := root["data"].(map[string]interface{}); ok {
		if usage, ok := data["usage"].(map[string]interface{}); ok {
			return usage, data, true
		}
		if response, ok := data["response"].(map[string]interface{}); ok {
			if usage, ok := response["usage"].(map[string]interface{}); ok {
				return usage, response, true
			}
		}
	}
	return nil, nil, false
}

type maybeFloat struct {
	set   bool
	value float64
}

type usageSnapshot struct {
	input             maybeFloat
	output            maybeFloat
	total             maybeFloat
	reasoning         maybeFloat
	queryN            maybeFloat
	searchContextSize string
	responseSpeed     string
	inputDetails      map[string]float64
	outputDetails     map[string]float64
	cacheDetails      map[string]float64
}

type usageMergeOptions struct {
	overwriteInput  bool
	overwriteOutput bool
}

func parseCanonicalUsageSnapshot(usageData map[string]interface{}) usageSnapshot {
	var snap usageSnapshot
	if usageData == nil {
		return snap
	}

	snap.input = firstUsageNumber(usageData, "input_tokens", "prompt_tokens", "promptTokens", "promptTokenCount")
	snap.output = firstUsageNumber(usageData, "output_tokens", "completion_tokens", "completionTokens", "candidatesTokenCount")
	snap.total = firstUsageNumber(usageData, "total_tokens", "totalTokenCount")
	snap.reasoning = firstUsageNumber(usageData, "reasoning_tokens")
	snap.queryN = firstUsageNumber(usageData, "num_search_queries")
	if !snap.queryN.set {
		if serverToolUse, ok := usageData["server_tool_use"].(map[string]interface{}); ok {
			snap.queryN = serverToolQueries(serverToolUse)
		}
	}
	if contextSize, ok := usageData["search_context_size"].(string); ok {
		snap.searchContextSize = contextSize
	}
	if speed, ok := usageData["speed"].(string); ok {
		snap.responseSpeed = normalizeBillingSpeed(speed)
	}

	for _, key := range []string{"input_tokens_details", "input_token_details", "prompt_tokens_details", "prompt_token_details"} {
		if details, ok := usageData[key].(map[string]interface{}); ok {
			mergeDetailMaps(&snap.inputDetails, &snap.cacheDetails, details)
		}
	}
	for _, key := range []string{"output_tokens_details", "output_token_details", "completion_tokens_details", "completion_token_details"} {
		if details, ok := usageData[key].(map[string]interface{}); ok {
			mergeDetailMaps(&snap.outputDetails, nil, details)
		}
	}
	for _, key := range []string{"cached_tokens_details", "cached_token_details"} {
		if details, ok := usageData[key].(map[string]interface{}); ok {
			flattenNumericLeaves("", details, &snap.cacheDetails)
		}
	}

	if cacheRead := firstUsageNumber(usageData, "cache_read_input_tokens"); cacheRead.set {
		setFloatDetail(&snap.cacheDetails, "cache_read_input_tokens", cacheRead.value)
	}
	if cacheCreation := firstUsageNumber(usageData, "cache_creation_input_tokens"); cacheCreation.set {
		setFloatDetail(&snap.cacheDetails, "cache_creation_input_tokens", cacheCreation.value)
	}
	if cacheCreation, ok := usageData["cache_creation"].(map[string]interface{}); ok {
		flattenNumericLeaves("cache_creation", cacheCreation, &snap.cacheDetails)
	}

	if !snap.output.set && snap.total.set && snap.input.set {
		snap.output = maybeFloat{
			set:   true,
			value: max(snap.total.value-snap.input.value, 0),
		}
	}
	if snap.total.set && snap.total.value == 0 && !snap.input.set && !snap.output.set {
		snap.input = maybeFloat{set: true}
		snap.output = maybeFloat{set: true}
	}

	return snap
}

// serverToolQueries is the billable count of server-side searches and fetches.
// Anthropic reports web_search_requests. DeepSeek reports the same name for
// display only and the billable counts as tool_search, tool_fetch and
// tool_image_search, which it prices alike.
func serverToolQueries(serverToolUse map[string]interface{}) maybeFloat {
	var billable maybeFloat
	for _, field := range [...]string{"tool_search", "tool_fetch", "tool_image_search"} {
		if n, ok := usageNumber(serverToolUse[field]); ok {
			billable = maybeFloat{set: true, value: billable.value + n}
		}
	}
	if billable.set {
		return billable
	}
	return firstUsageNumber(serverToolUse, "web_search_requests")
}

func mergeUsageSnapshot(dst *Usage, snap usageSnapshot, opts usageMergeOptions) {
	if dst == nil {
		return
	}

	if opts.overwriteInput && snap.input.set && validUsageNumber(snap.input.value) {
		dst.Prompt = snap.input.value
		dst.inputUsageKnown = true
	}
	if opts.overwriteOutput && snap.output.set && validUsageNumber(snap.output.value) {
		dst.Completion = snap.output.value
		dst.outputUsageKnown = true
	}
	if dst.inputUsageKnown || dst.outputUsageKnown {
		dst.UsageSource = usageSourceUpstream
	}
	if snap.reasoning.set && validUsageNumber(snap.reasoning.value) && (opts.overwriteOutput || snap.reasoning.value > dst.Reasoning) {
		dst.Reasoning = snap.reasoning.value
	}
	if snap.queryN.set && snap.queryN.value > dst.QueryN {
		dst.QueryN = snap.queryN.value
	}
	if snap.responseSpeed != "" {
		dst.ResponseSpeed = snap.responseSpeed
	}

	switch snap.searchContextSize {
	case "high":
		dst.SizeHigh = 1
	case "medium":
		dst.SizeMedium = 1
	case "low":
		dst.SizeLow = 1
	}

	if dst.PromptDetails == nil {
		dst.PromptDetails = make(map[string]float64)
	}
	if dst.CompletionDetails == nil {
		dst.CompletionDetails = make(map[string]float64)
	}
	if dst.CachedDetails == nil {
		dst.CachedDetails = make(map[string]float64)
	}

	for key, value := range snap.inputDetails {
		dst.PromptDetails[key] = value
	}
	for key, value := range snap.outputDetails {
		dst.CompletionDetails[key] = value
		if key == "reasoning_tokens" && opts.overwriteOutput && validUsageNumber(value) {
			dst.Reasoning = value
		}
	}
	for key, value := range snap.cacheDetails {
		dst.CachedDetails[key] = value
	}

	syncReasoningFromCompletionDetails(dst)
}

func firstUsageNumber(source map[string]interface{}, keys ...string) maybeFloat {
	for _, key := range keys {
		value, ok := usageNumber(source[key])
		if ok {
			return maybeFloat{set: true, value: value}
		}
	}
	return maybeFloat{}
}

func usageNumber(raw interface{}) (float64, bool) {
	switch value := raw.(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	case int8:
		return float64(value), true
	case int16:
		return float64(value), true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	case uint:
		return float64(value), true
	case uint8:
		return float64(value), true
	case uint16:
		return float64(value), true
	case uint32:
		return float64(value), true
	case uint64:
		return float64(value), true
	case json.Number:
		number, err := value.Float64()
		return number, err == nil
	default:
		return 0, false
	}
}

func mergeDetailMaps(dst, cacheDst *map[string]float64, details map[string]interface{}) {
	if details == nil {
		return
	}

	for key, raw := range details {
		if key == "cached_tokens_details" {
			if cacheDst != nil {
				if nested, ok := raw.(map[string]interface{}); ok {
					flattenNumericLeaves("", nested, cacheDst)
				}
			}
			continue
		}

		if number, ok := usageNumber(raw); ok {
			setFloatDetail(dst, key, number)
			continue
		}
		if nested, ok := raw.(map[string]interface{}); ok {
			flattenNumericLeaves(key, nested, dst)
		}
	}
}

func flattenNumericLeaves(prefix string, src map[string]interface{}, dst *map[string]float64) {
	if src == nil {
		return
	}

	for key, raw := range src {
		flatKey := key
		if prefix != "" {
			flatKey = prefix + "." + key
		}

		if number, ok := usageNumber(raw); ok {
			setFloatDetail(dst, flatKey, number)
			continue
		}
		if nested, ok := raw.(map[string]interface{}); ok {
			flattenNumericLeaves(flatKey, nested, dst)
		}
	}
}

func setFloatDetail(dst *map[string]float64, key string, value float64) {
	if dst == nil {
		return
	}
	if *dst == nil {
		*dst = make(map[string]float64, 4)
	}
	(*dst)[key] = value
}

func applyUsagePayload(usage *Usage, usageMap map[string]interface{}) {
	snap := parseCanonicalUsageSnapshot(usageMap)
	mergeUsageSnapshot(usage, snap, usageMergeOptions{
		overwriteInput:  true,
		overwriteOutput: true,
	})
}

func applyResponseOutputToolUsage(usage *Usage, response map[string]interface{}, imageModel *requestImageModel) {
	if usage == nil || response == nil {
		return
	}
	if usage.CompletionDetails == nil {
		usage.CompletionDetails = make(map[string]float64)
	}

	if output, ok := response["output"].([]interface{}); ok {
		var webSearchCount float64
		var fileSearchCount float64
		var imageGenerationCount float64
		var imageGenerationOutputTokens float64
		var imageGenerationOutputTokenCount float64

		for _, rawItem := range output {
			item, ok := rawItem.(map[string]interface{})
			if !ok {
				continue
			}

			itemType, _ := item["type"].(string)
			switch itemType {
			case "web_search_call", "web_search_preview_call", "x_search_call", "x_search_preview_call", "code_execution_call", "code_interpreter_call":
				// DeepSeek marks its own search calls with a kind and bills them
				// through usage.server_tool_use instead.
				if kind, _ := item["kind"].(string); kind == "" || itemType != "web_search_call" {
					webSearchCount++
				}
			case "file_search_call", "collections_search_call":
				fileSearchCount++
			case "image_generation_call":
				imageGenerationCount++
				if outputTokens := responseImageGenerationItemOutputTokens(item, imageModel); outputTokens > 0 {
					imageGenerationOutputTokens += outputTokens
					imageGenerationOutputTokenCount++
				}
			}
		}

		if webSearchCount > usage.QueryN {
			usage.QueryN = webSearchCount
		}
		if fileSearchCount > usage.Find {
			usage.Find = fileSearchCount
		}
		if imageGenerationCount > usage.ImageN {
			usage.ImageN = imageGenerationCount
		}
		if imageGenerationCount > usage.CompletionDetails["image_count"] {
			usage.CompletionDetails["image_count"] = imageGenerationCount
		}
		if imageGenerationOutputTokens > 0 && imageGenerationOutputTokenCount == imageGenerationCount {
			usage.CompletionDetails["image_generation_output_tokens"] = imageGenerationOutputTokens
		}
	}
}

func responseImageGenerationItemOutputTokens(item map[string]interface{}, imageModel *requestImageModel) float64 {
	if item == nil {
		return 0
	}
	for _, key := range []string{
		"image_generation_output_tokens",
		"output_tokens",
		"image_tokens",
	} {
		if tokens, ok := usageNumber(item[key]); ok && tokens > 0 {
			return tokens
		}
	}
	if !imageModelHasTokenFallback(imageModel.resolve()) {
		return 0
	}

	quality := getStringValue(item, "quality")
	size := getStringValue(item, "size")
	if quality == "" && size == "" {
		return 0
	}
	spec := defaultImageGenerationToolSpec()
	spec.quality = firstNonEmpty(quality, spec.quality)
	spec.size = firstNonEmpty(size, spec.size)
	return estimateGPTImage2OutputTokens(spec.quality, spec.size)
}
