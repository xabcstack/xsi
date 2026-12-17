package handler

import (
	"strings"

	"xsi/pkg/gjson"
)

const (
	billingSpeedStandard  = "standard"
	billingSpeedFast      = "fast"
	billingSpeedUltrafast = "ultrafast"
)

// ultrafastTokenMultiplier prices the Ultrafast service tier at six times
// the standard token rates, for every model.
const ultrafastTokenMultiplier = 6

type fastBillingResolution struct {
	Speed      string
	Source     string
	Multiplier float64
}

func normalizeBillingSpeed(speed string) string {
	switch strings.ToLower(strings.TrimSpace(speed)) {
	case billingSpeedStandard:
		return billingSpeedStandard
	case billingSpeedFast:
		return billingSpeedFast
	case billingSpeedUltrafast:
		return billingSpeedUltrafast
	default:
		return ""
	}
}

func requestedSpeedFromBody(body []byte) string {
	if speed := normalizeBillingSpeed(gjson.GetBytes(body, "speed").String()); speed != "" {
		return speed
	}
	return billingSpeedFromServiceTier(gjson.GetBytes(body, "service_tier").String())
}

func billingSpeedFromServiceTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "priority", "fast":
		return billingSpeedFast
	case billingSpeedUltrafast:
		return billingSpeedUltrafast
	case "default", "standard", "flex":
		return billingSpeedStandard
	default:
		return ""
	}
}

// Response settings belong to the response envelope, while Anthropic speed
// belongs to usage. Missing or automatic tiers must not erase an observed speed.
func applyResponseBillingSpeed(usage *Usage, body map[string]interface{}) {
	if data, ok := body["data"].(map[string]interface{}); ok {
		body = data
	}
	if response, ok := body["response"].(map[string]interface{}); ok {
		body = response
	}
	if message, ok := body["message"].(map[string]interface{}); ok {
		body = message
	}
	speed, _ := body["speed"].(string)
	if details, ok := body["usage"].(map[string]interface{}); ok {
		if observed, ok := details["speed"].(string); ok && normalizeBillingSpeed(observed) != "" {
			speed = observed
		}
	}
	speed = normalizeBillingSpeed(speed)
	if speed == "" {
		tier, _ := body["service_tier"].(string)
		speed = billingSpeedFromServiceTier(tier)
	}
	if speed != "" {
		usage.ResponseSpeed = speed
	}
}

// resolveFastBilling treats the authoritative response speed as final. If an
// upstream omits it, a requested fast or ultrafast speed is charged as such so
// accounting fails closed instead of creating a loss. Ultrafast always costs
// ultrafastTokenMultiplier; models without a configured fast multiplier keep
// their normal token price at fast speed.
func resolveFastBilling(usage *Usage, model ChatModel) fastBillingResolution {
	resolution := fastBillingResolution{
		Speed:      billingSpeedStandard,
		Source:     "default",
		Multiplier: 1,
	}
	if usage == nil {
		return resolution
	}

	if responseSpeed := normalizeBillingSpeed(usage.ResponseSpeed); responseSpeed != "" {
		resolution.Speed = responseSpeed
		resolution.Source = "response"
	} else if requested := normalizeBillingSpeed(usage.RequestedSpeed); requested == billingSpeedFast || requested == billingSpeedUltrafast {
		resolution.Speed = requested
		resolution.Source = "request_fallback"
	}

	switch {
	case resolution.Speed == billingSpeedUltrafast:
		resolution.Multiplier = ultrafastTokenMultiplier
	case resolution.Speed == billingSpeedFast && model.FastTokenMultiplier > 1:
		resolution.Multiplier = model.FastTokenMultiplier
	}
	return resolution
}
