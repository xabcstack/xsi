package handler

import (
	"encoding/json"
	"math"
	"strings"
	"unsafe"

	"xsi/pkg/gjson"
)

const (
	usageSourceUpstream    = "upstream"
	usageSourceEstimated   = "estimated"
	usageSourceUnavailable = "unavailable"
)

func unavailableChatUsage(usage *Usage, reason string) Usage {
	markUnavailableChatUsage(usage, reason)
	return *usage
}

func markUnavailableChatUsage(usage *Usage, reason string) {
	usage.UsageSource = usageSourceUnavailable
	usage.FallbackReason = reason
}

// settleChatStreamUsage merges what the stream reported, adds image
// generation tool billing, and settles the text usage like every other path.
func settleChatStreamUsage(tracker *sseUsageTracker, requestBody []byte, usage *Usage) Usage {
	tracker.Apply(usage)
	if tracker.aborted && tracker.responseBytes == 0 {
		// The upstream had answered and its stream was cut, by either side,
		// before anything arrived. What the provider had done by then is
		// unknown: the request counts as started, so its input is settled like
		// that of any other interrupted stream. A stream that did deliver
		// something is judged on that alone.
		tracker.fallback.started = true
	}
	applyImageGenerationRequestFallback(usage, requestBody)
	settleChatUsage(usage, requestBody, &tracker.fallback)
	return *usage
}

// settleChatUsage is the one billing decision for chat-shaped responses.
// Provider counts win. A count that contradicts the delivered content, or a
// side the provider never reported, is estimated from observed content and the
// session's latest authoritative usage. Only a response that shows no sign of
// model work is recorded without charge.
func settleChatUsage(usage *Usage, requestBody []byte, fallback *chatUsageFallback) {
	if usage.UsageSource == usageSourceEstimated || usage.UsageSource == usageSourceUnavailable {
		return
	}
	// Provider-specific parsers predating the presence flags only set values.
	if usage.Prompt > 0 {
		usage.inputUsageKnown = true
	}
	if usage.Completion > 0 {
		usage.outputUsageKnown = true
	}
	content := fallback.contentTokens()
	reason := ""
	// Delivered output cannot cost zero output tokens; a zero input reported
	// beside it is just as unreliable.
	if usage.outputUsageKnown && usage.Completion == 0 && usage.Reasoning == 0 && content > 0 {
		usage.outputUsageKnown = false
		if usage.Prompt == 0 {
			usage.inputUsageKnown = false
		}
		reason = "zero_usage_with_output"
	}
	// An output count seen only in an early snapshot (Anthropic message_start
	// reports output_tokens:1) is a lower bound. Final usage, which every
	// provider sends in its own terminal shape (message_delta, response.failed,
	// a usage chunk), is authoritative even if the end marker never arrives.
	if usage.outputSnapshotOnly && usage.outputUsageKnown && content > usage.Completion {
		usage.outputUsageKnown = false
		reason = chatFallbackReason(usage, fallback)
	}
	if usage.inputUsageKnown && usage.outputUsageKnown {
		usage.UsageSource = usageSourceUpstream
		return
	}

	toolUsage := usage.QueryN > 0 || usage.Find > 0 || usage.PageN > 0 || usage.ImageCost > 0
	if !usage.inputUsageKnown && !usage.outputUsageKnown && content == 0 && !toolUsage {
		switch {
		case fallback.failed:
			markUnavailableChatUsage(usage, "upstream_error")
			return
		case !fallback.started:
			// An HTTP 200 carrying an error, heartbeats or HTML, or a stream cut
			// before the provider acknowledged the request: no model work.
			markUnavailableChatUsage(usage, "no_model_response")
			return
		case isPrewarmRequest(usage.RequestKind, requestBody):
			markUnavailableChatUsage(usage, "prewarm")
			return
		}
		// The provider accepted the request (it read the whole prompt) and was
		// interrupted before any visible output: the input is still billable.
	}

	if reason == "" {
		reason = chatFallbackReason(usage, fallback)
	}
	usage.FallbackReason = reason
	if !usage.outputUsageKnown {
		usage.Completion = content
	}
	if !usage.inputUsageKnown && estimateChatInput(usage, requestBody) {
		usage.FallbackReason += "/session"
	}
	markEstimatedChatUsage(usage)
}

func chatFallbackReason(usage *Usage, fallback *chatUsageFallback) string {
	switch {
	case fallback.failed:
		return "upstream_error"
	case usage.Stream && !fallback.completed:
		return "stream_interrupted"
	default:
		return "missing_usage"
	}
}

// estimateChatInput prices the prompt of a request that ended without usage.
// Request text alone undercounts (opaque reasoning and images are excluded)
// and has no cache attribution. Within one session the context only grows
// until a compaction (which clears the prior), so the latest authoritative
// input is a floor, and that prefix is what the provider served from cache.
// It reports whether the session prior was used.
func estimateChatInput(usage *Usage, requestBody []byte) bool {
	text := estimateChatRequestTextTokens(requestBody)
	usage.Prompt = text
	prior := usage.sessionPrior
	if prior == nil || prior.Input <= 0 {
		return false
	}
	input := max(text, prior.Input)
	if previousResponseIDFromPayload(requestBody) != "" {
		// An incremental continuation only carries new items; the provider
		// re-reads the referenced response's input and output as well.
		input = prior.Input + prior.Output + text
	}
	usage.Prompt = input
	if prior.Cached > 0 {
		if usage.PromptDetails == nil {
			usage.PromptDetails = make(map[string]float64)
		}
		usage.PromptDetails["cached_tokens"] = min(prior.Input, input)
	}
	return true
}

func previousResponseIDFromPayload(payload []byte) string {
	result := gjson.GetBytes(payload, "previous_response_id")
	if result.Type != gjson.String {
		return ""
	}
	return strings.TrimSpace(result.String())
}

// chatUsageFallback retains counts, never prompts or generated text. Transport
// framing, opaque reasoning, images, audio and file encodings are not tokens.
// Deltas and terminal snapshots describe the same output, so do not add them.
type chatUsageFallback struct {
	deltaBytes    int64
	snapshotBytes int64
	frames        int
	// started records evidence that the provider accepted the request and began
	// work (it then reads the whole prompt), as opposed to an error or HTML page.
	started   bool
	failed    bool
	completed bool
}

func (f *chatUsageFallback) contentTokens() float64 {
	return estimateChatTextBytes(max(f.deltaBytes, f.snapshotBytes))
}

// jsonView lets gjson read payload bytes without copying them. The view and
// its substrings borrow the buffer. Clone any text kept after buffer reuse.
func jsonView(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	return unsafe.String(unsafe.SliceData(payload), len(payload))
}

func (f *chatUsageFallback) observePayload(payload []byte) {
	if !gjson.ValidBytes(payload) {
		return
	}
	f.observeValid(payload)
}

func (f *chatUsageFallback) observeJSONValue(value interface{}) {
	if value == nil {
		return
	}
	if payload, err := json.Marshal(value); err == nil {
		f.observeValid(payload)
	}
}

// observeValid counts model-visible content in one valid JSON event. Content
// deltas and progress events dominate every stream; Responses and Anthropic
// events lead with their type, so those are classified without walking the
// rest of the payload. Everything else takes one pass over the top level.
func (f *chatUsageFallback) observeValid(payload []byte) {
	f.frames++
	view := jsonView(payload)
	if strings.HasPrefix(view, `{"type":`) && f.observeTyped(gjson.Get(view, "type").Str, view) {
		return
	}
	if strings.Contains(view, `"chat.completion.chunk"`) {
		// OpenAI-compatible stream chunks only carry content under choices.
		if choices := gjson.Get(view, "choices"); choices.IsArray() {
			f.started = true
			f.observeChoices(choices, nil)
			return
		}
	}
	f.observe(gjson.Parse(view))
}

// observeChoices counts streamed deltas and, when snapshot is not nil, complete
// messages of Chat Completions choices.
func (f *chatUsageFallback) observeChoices(choices gjson.Result, snapshot *int64) {
	choices.ForEach(func(_, choice gjson.Result) bool {
		choice.ForEach(func(key, value gjson.Result) bool {
			switch key.Str {
			case "delta":
				f.deltaBytes += fallbackContentBytes(value)
			case "message":
				if snapshot != nil {
					*snapshot += fallbackContentBytes(value)
				}
			case "text":
				// Legacy completions have text instead of message/delta.
				f.deltaBytes += fallbackStringBytes(value)
			case "finish_reason":
				if value.Type == gjson.String {
					f.completed = true
				}
			}
			return true
		})
		return true
	})
}

// observeTyped handles the high-volume event types and reports whether the
// event needs no further inspection.
func (f *chatUsageFallback) observeTyped(event, view string) bool {
	switch event {
	case "response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		f.started = true
		f.deltaBytes += fallbackStringBytes(gjson.Get(view, "delta"))
		return true
	case "content_block_delta":
		f.started = true
		f.deltaBytes += claudeDeltaBytes(gjson.Get(view, "delta"))
		return true
	case "response.created", "response.in_progress", "response.queued",
		"response.output_item.added", "response.output_item.done",
		"response.content_part.added", "response.content_part.done",
		"response.output_text.done", "response.refusal.done", "response.function_call_arguments.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.done", "response.reasoning_text.done",
		"response.interrupt.accepted", "response.output_item.interrupted",
		"message_start", "content_block_stop":
		// Progress only: the content they describe arrives as deltas or in
		// the terminal snapshot.
		f.started = true
		return true
	case "ping", "response.interrupt.failed":
		// A rejected interrupt is a control reply, not a failed response: the
		// response keeps streaming (some models do not support interrupts).
		return true
	default:
		return false
	}
}

func claudeDeltaBytes(delta gjson.Result) int64 {
	return fallbackStringBytes(delta.Get("text")) + fallbackStringBytes(delta.Get("thinking")) + fallbackStringBytes(delta.Get("partial_json"))
}

// chatEventFields holds the top-level members observe needs, collected in a
// single pass instead of one scan per member.
type chatEventFields struct {
	event                                     string
	status                                    string
	response, errorField, delta, contentBlock gjson.Result
	choices, candidates, token, data          gjson.Result
	content, text, generatedText              gjson.Result
	output, outputText                        gjson.Result
}

func collectChatEventFields(root gjson.Result) chatEventFields {
	var fields chatEventFields
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "type":
			fields.event = value.String()
		case "status":
			fields.status = value.String()
		case "response":
			fields.response = value
		case "error":
			fields.errorField = value
		case "delta":
			fields.delta = value
		case "content_block":
			fields.contentBlock = value
		case "choices":
			fields.choices = value
		case "candidates":
			fields.candidates = value
		case "token":
			fields.token = value
		case "data":
			fields.data = value
		case "content":
			fields.content = value
		case "text":
			fields.text = value
		case "generated_text":
			fields.generatedText = value
		case "output":
			fields.output = value
		case "output_text":
			fields.outputText = value
		}
		return true
	})
	return fields
}

func (f *chatUsageFallback) observe(root gjson.Result) {
	if !root.IsObject() {
		return
	}
	fields := collectChatEventFields(root)
	event := fields.event
	eventError := isPresentJSON(fields.errorField) || isPresentJSON(fields.response.Get("error"))
	if eventError {
		f.failed = true
	}
	switch event {
	case "error", "response.failed", "response.cancelled", "response.canceled":
		f.failed = true
	case "response.completed", "response.done", "response.incomplete", "message_stop":
		// Terminal events: an incomplete response (for example max_output_tokens)
		// still ended normally from the provider's point of view.
		f.started = true
		f.completed = true
	case "message_delta", "stream-start":
		f.started = true
	case "response.output_text.delta", "response.refusal.delta", "response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		f.started = true
		f.deltaBytes += fallbackStringBytes(fields.delta)
	case "content_block_delta":
		f.started = true
		f.deltaBytes += claudeDeltaBytes(fields.delta)
	case "content_block_start":
		f.started = true
		f.deltaBytes += fallbackContentBytes(fields.contentBlock)
	case "text-generation":
		f.started = true
		f.deltaBytes += fallbackStringBytes(fields.text)
	}
	if fields.status == "failed" || fields.response.Get("status").String() == "failed" {
		f.failed = true
	}

	var snapshot int64
	if fields.choices.IsArray() {
		f.started = true
		f.observeChoices(fields.choices, &snapshot)
	}
	if fields.candidates.IsArray() {
		f.started = true
		fields.candidates.ForEach(func(_, candidate gjson.Result) bool {
			f.deltaBytes += fallbackContentBytes(candidate.Get("content"))
			if candidate.Get("finishReason").Type == gjson.String {
				f.completed = true
			}
			return true
		})
	}
	if fields.token.IsObject() && !fields.token.Get("special").Bool() {
		f.started = true
		f.deltaBytes += fallbackStringBytes(fields.token.Get("text"))
	}

	// A terminal response can repeat every text/tool delta. Prefer the complete
	// snapshot when it is larger; never count the repeated representation twice.
	snapshot = max(snapshot, f.statusSnapshot(fields.status, fields.output, fields.outputText), f.ownerSnapshot(fields.response))
	if fields.data.IsObject() {
		snapshot = max(snapshot, f.ownerSnapshot(fields.data), f.ownerSnapshot(fields.data.Get("response")))
	}
	if !eventError && (event == "" || event == "message") {
		snapshot = max(snapshot, fallbackContentBytes(fields.content), fallbackStringBytes(fields.text), fallbackStringBytes(fields.generatedText))
	}
	if snapshot > 0 {
		f.started = true
	}
	f.snapshotBytes = max(f.snapshotBytes, snapshot)
}

func isPresentJSON(value gjson.Result) bool {
	return value.Exists() && value.Type != gjson.Null
}

// ownerSnapshot measures a nested response envelope's complete output.
func (f *chatUsageFallback) ownerSnapshot(owner gjson.Result) int64 {
	if !owner.IsObject() {
		return 0
	}
	var status string
	var output, outputText gjson.Result
	owner.ForEach(func(key, value gjson.Result) bool {
		switch key.Str {
		case "status":
			status = value.String()
		case "output":
			output = value
		case "output_text":
			outputText = value
		}
		return true
	})
	return f.statusSnapshot(status, output, outputText)
}

// statusSnapshot records an envelope's provider status (envelopes with one are
// accepted model responses) and measures its output.
func (f *chatUsageFallback) statusSnapshot(status string, output, outputText gjson.Result) int64 {
	switch status {
	case "completed":
		f.started = true
		f.completed = true
	case "in_progress", "incomplete", "queued":
		f.started = true
	}
	return max(fallbackContentBytes(output), fallbackStringBytes(outputText))
}

func fallbackStringBytes(value gjson.Result) int64 {
	if value.Type != gjson.String {
		return 0
	}
	return int64(len(value.Str))
}

// Only fields that carry model-visible text are eligible. In particular, do
// not recursively count arbitrary JSON strings such as IDs, URLs, metadata,
// signatures, encrypted_content or base64 media payloads.
func fallbackContentBytes(value gjson.Result) int64 {
	if value.Type == gjson.String {
		return fallbackStringBytes(value)
	}
	if value.IsArray() {
		var total int64
		value.ForEach(func(_, item gjson.Result) bool {
			total += fallbackContentBytes(item)
			return true
		})
		return total
	}
	if !value.IsObject() {
		return 0
	}
	var itemType string
	var total int64
	var name, arguments, input, output gjson.Result
	value.ForEach(func(key, field gjson.Result) bool {
		switch key.Str {
		case "type":
			itemType = field.String()
		case "text", "content", "parts", "refusal", "thinking", "reasoning_content", "summary", "tool_calls":
			total += fallbackContentBytes(field)
		case "function", "function_call":
			// Chat Completions function/tool calls use a nested function object.
			if field.IsObject() {
				total += fallbackStringBytes(field.Get("name")) + fallbackStringBytes(field.Get("arguments"))
			}
		case "name":
			name = field
		case "arguments":
			arguments = field
		case "input":
			input = field
		case "output":
			output = field
		}
		return true
	})
	switch itemType {
	case "input_image", "image_url", "image", "input_audio", "audio", "input_file", "file",
		"image_generation_call", "computer_screenshot":
		return 0
	case "function_call", "tool_use":
		total += fallbackStringBytes(name) + fallbackStringBytes(arguments)
		if input.IsObject() && input.Raw != "{}" {
			total += fallbackCanonicalJSONBytes(input)
		}
	case "function_call_output", "tool_result":
		total += fallbackContentBytes(output)
	}
	return total
}

func fallbackCanonicalJSONBytes(value gjson.Result) int64 {
	if !value.Exists() {
		return 0
	}
	var decoded interface{}
	if json.Unmarshal([]byte(value.Raw), &decoded) != nil {
		return 0
	}
	canonical, err := json.Marshal(decoded)
	if err != nil {
		return 0
	}
	return int64(len(canonical))
}

func estimateChatRequestTextTokens(requestBody []byte) float64 {
	if !gjson.ValidBytes(requestBody) {
		return 0
	}
	root := gjson.Parse(jsonView(requestBody))
	var textBytes int64
	for _, field := range []string{"instructions", "input", "messages", "contents", "system", "systemInstruction", "system_instruction", "prompt"} {
		textBytes += fallbackContentBytes(root.Get(field))
	}
	// Function definitions are part of the input, unlike routing parameters or
	// media encodings. Canonicalize schemas so JSON formatting cannot add cost.
	for _, field := range []string{"tools", "functions"} {
		root.Get(field).ForEach(func(_, tool gjson.Result) bool {
			if function := tool.Get("function"); function.IsObject() {
				tool = function
			}
			for _, key := range []string{"name", "description"} {
				textBytes += fallbackStringBytes(tool.Get(key))
			}
			for _, key := range []string{"parameters", "input_schema"} {
				textBytes += fallbackCanonicalJSONBytes(tool.Get(key))
			}
			return true
		})
	}
	return estimateChatTextBytes(textBytes)
}

// This is deliberately a labelled text estimate, not an authoritative model
// tokenizer. Round once after aggregating text so SSE chunking cannot add cost.
func estimateChatTextBytes(textBytes int64) float64 {
	return math.Ceil(float64(textBytes) / 4)
}

func validUsageNumber(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}

func markEstimatedChatUsage(usage *Usage) {
	usage.UsageSource = usageSourceEstimated
	if usage.FallbackReason == "" {
		usage.FallbackReason = "missing_usage"
	}
	if usage.PromptDetails == nil {
		usage.PromptDetails = make(map[string]float64)
	}
	if usage.CompletionDetails == nil {
		usage.CompletionDetails = make(map[string]float64)
	}
	// Detail maps are persisted in the existing usage aggregates and exposed by
	// the billing API; these keys are informational, not additional quantities.
	if !usage.inputUsageKnown {
		usage.PromptDetails["estimated_tokens"] = usage.Prompt
	}
	if !usage.outputUsageKnown {
		usage.CompletionDetails["estimated_tokens"] = usage.Completion
	}
}

// usageLogSuffix annotates a usage log line only when it says something an
// ordinary provider-billed line does not: estimated or unavailable usage (with
// its reason and request kind), or a Codex request other than an ordinary turn
// (prewarm, compaction, memory). Ordinary lines stay as they were.
func usageLogSuffix(usage *Usage) string {
	if usage.UsageSource != "" && usage.UsageSource != usageSourceUpstream {
		return " UsageSource: " + usage.UsageSource +
			" UsageReason: " + usageFallbackReasonForLog(usage) +
			" RequestKind: " + requestKindForLog(usage)
	}
	if kind := strings.TrimSpace(usage.RequestKind); kind != "" && kind != "turn" {
		return " RequestKind: " + kind
	}
	return ""
}

func usageFallbackReasonForLog(usage *Usage) string {
	if reason := strings.TrimSpace(usage.FallbackReason); reason != "" {
		return reason
	}
	return "none"
}

func requestKindForLog(usage *Usage) string {
	if kind := strings.TrimSpace(usage.RequestKind); kind != "" {
		return kind
	}
	return "-"
}
