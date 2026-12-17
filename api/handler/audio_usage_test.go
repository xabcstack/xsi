package handler

import (
	"math"
	"testing"

	"xsi/models"
)

func TestCalculateAudioCreditUsedUsesTokenPricingByDefault(t *testing.T) {
	usage := &Usage{
		Prompt:        1000,
		PromptDetails: map[string]float64{},
		User: &models.User{
			Rates:  2,
			Factor: 3,
		},
	}
	model := AudioModel{
		Input: 6,
		Call:  0.25,
		Rates: 5,
	}

	got := calculateAudioCreditUsed(usage, model)
	want := (1000.0*6.0*5.0/1000000.0 + 0.25) * 2.0 * 3.0
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("audio_credit_used_tokens: expected %.9f, got %.9f", want, got)
	}
}

func TestCalculateAudioCreditUsedSupportsDurationPricing(t *testing.T) {
	usage := &Usage{
		PromptDetails: map[string]float64{
			"duration_seconds": 90,
		},
		User: &models.User{
			Rates:  2,
			Factor: 3,
		},
	}
	model := AudioModel{
		Input: 0.006,
		Call:  0.25,
		Rates: 5,
	}

	got := calculateAudioCreditUsed(usage, model)
	want := (((90.0 / 60.0) * 0.006) + 0.25) * 5 * 2 * 3
	if math.Abs(got-want) > 1e-6 {
		t.Fatalf("audio_credit_used_duration: expected %.9f, got %.9f", want, got)
	}
}
