package handler

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"xsi/pkg/gjson"
)

// applyStreamEventEnvelope applies what decoding a stream event applies when
// the event holds no usage and is not terminal: the response model and the
// speed the response is billed at. Chat Completions repeats "service_tier" on
// every chunk, and decoding each chunk for it costs several times what the
// rest of the usage tracking does.
//
// Two inputs resolve differently from the decode: of a member that appears
// twice the first one counts here, and a number outside the float64 range
// does not make this reject the event.
func applyStreamEventEnvelope(usage *Usage, event []byte) {
	// A malformed event fails to decode and so changes nothing.
	if !json.Valid(event) {
		return
	}

	// One pass over the event; a root that is not an object has no members.
	const (
		modelVersion = iota
		modelVersionSnake
		model
		data
		response
		message
		speed
		serviceTier
	)
	root := gjson.GetTopLevel(jsonView(event), "modelVersion", "model_version", "model", "data", "response", "message", "speed", "service_tier")

	// As updateUsageResponseModelFromResponse: the event's own model, else
	// the one of its response object.
	responseModel := streamEventModel(root[modelVersion], root[modelVersionSnake], root[model])
	if responseModel == "" && root[response].IsObject() {
		nested := root[response]
		responseModel = streamEventModel(nested.Get("modelVersion"), nested.Get("model_version"), nested.Get("model"))
	}
	if responseModel != "" && responseModel != usage.ResponseModel {
		// The event buffer is reused. Only a changed model needs to outlive
		// this call; the normalized speeds below are constants.
		usage.ResponseModel = strings.Clone(responseModel)
	}

	// As applyResponseBillingSpeed: the speed is read from the innermost of
	// data, response and message, each looked up in the one before it. Its
	// usage.speed override needs a usage object, and an event that has one is
	// decoded.
	speedValue, tierValue := root[speed], root[serviceTier]
	var body gjson.Result
	nested := false
	for _, envelope := range [...]struct {
		name   string
		atRoot gjson.Result
	}{{"data", root[data]}, {"response", root[response]}, {"message", root[message]}} {
		inner := envelope.atRoot
		if nested {
			inner = body.Get(envelope.name)
		}
		if inner.IsObject() {
			body, nested = inner, true
		}
	}
	if nested {
		speedValue, tierValue = body.Get("speed"), body.Get("service_tier")
	}

	billingSpeed := normalizeBillingSpeed(decodedString(speedValue))
	if billingSpeed == "" {
		billingSpeed = billingSpeedFromServiceTier(decodedString(tierValue))
	}
	if billingSpeed != "" {
		usage.ResponseSpeed = billingSpeed
	}
}

// streamEventModel returns the first model named by candidates, which are a
// response object's modelVersion, model_version and model.
func streamEventModel(candidates ...gjson.Result) string {
	for _, candidate := range candidates {
		if name := strings.TrimSpace(decodedString(candidate)); name != "" {
			return name
		}
	}
	return ""
}

// decodedString returns what a JSON string value is in the decoded event, and
// "" for any other value, as the decoded event's type assertions do. gjson
// unescapes an invalid surrogate pair and passes invalid UTF-8 through
// differently from encoding/json, so a string that holds an escape or invalid
// UTF-8 is decoded by encoding/json itself.
func decodedString(value gjson.Result) string {
	if value.Type != gjson.String {
		return ""
	}
	if !strings.Contains(value.Raw, `\`) && utf8.ValidString(value.Raw) {
		return value.Str
	}
	var decoded string
	if json.Unmarshal([]byte(value.Raw), &decoded) != nil {
		return ""
	}
	return decoded
}
