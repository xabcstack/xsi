package handler

import (
	"math"
	"testing"

	"xsi/repo"
)

func TestProjectUsageLogProjectionIncludesCurrentRequest(t *testing.T) {
	daily := &repo.UserStats{
		ModelStats: repo.ModelStats{
			Requests:          2,
			Prompt:            10,
			Completion:        5,
			CreditUsed:        10,
			CachedDetails:     map[string]float64{},
			PromptDetails:     map[string]float64{},
			CompletionDetails: map[string]float64{},
		},
		ModelUsage: map[string]*repo.ModelStats{},
	}
	update := repo.UpdateUsage{
		Requests:          1,
		Prompt:            7,
		Completion:        3,
		CreditUsed:        5,
		Model:             "gpt-5.4",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	projection := projectUsageLogProjection(daily, 40, 4, update, 20)

	if projection.daily.Requests != 3 {
		t.Fatalf("expected projected daily requests 3, got %d", projection.daily.Requests)
	}
	if projection.monthlyRequests != 5 {
		t.Fatalf("expected projected monthly requests 5, got %d", projection.monthlyRequests)
	}
	requireFloatEqual(t, "projected_daily_credit", projection.daily.CreditUsed, 15)
	requireFloatEqual(t, "projected_monthly_credit", projection.monthlyCreditUsed, 45)
	requireFloatEqual(t, "projected_tpd", projection.dailyTokenSummary.ProcessedTotal, 25)

	if math.Abs(projection.usagePercentage-33.3333333333) > 1e-9 {
		t.Fatalf("expected usage percentage 33.3333333333, got %.12f", projection.usagePercentage)
	}
	requireFloatEqual(t, "projected_request_percentage", projection.requestPercentage, 60)
	requireFloatEqual(t, "projected_daily_share", projection.dailyCostShare, 75)
}

func TestProjectUsageLogProjectionHandlesZeroDenominators(t *testing.T) {
	update := repo.UpdateUsage{
		Requests:          1,
		Prompt:            2,
		Completion:        1,
		CreditUsed:        3,
		Model:             "gpt-5.4",
		CachedDetails:     map[string]float64{},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
	}

	projection := projectUsageLogProjection(nil, 0, 0, update, 0)

	requireFloatEqual(t, "zero_daily_credit", projection.daily.CreditUsed, 3)
	requireFloatEqual(t, "zero_monthly_credit", projection.monthlyCreditUsed, 3)
	requireFloatEqual(t, "zero_usage_percentage", projection.usagePercentage, 100)
	requireFloatEqual(t, "zero_request_percentage", projection.requestPercentage, 100)
	requireFloatEqual(t, "zero_daily_share", projection.dailyCostShare, 0)
	requireFloatEqual(t, "zero_tpd", projection.dailyTokenSummary.ProcessedTotal, 3)
}

func TestShouldSendBalanceReminderUsesPostUpdateDailySpend(t *testing.T) {
	if !shouldSendBalanceReminder(20, 1, 10) {
		t.Fatal("expected reminder when balance is below 3x daily spend and above user min balance")
	}
	if shouldSendBalanceReminder(30, 1, 10) {
		t.Fatal("did not expect reminder when balance equals 3x daily spend")
	}
	if shouldSendBalanceReminder(0.5, 1, 10) {
		t.Fatal("did not expect reminder when balance is already at or below user min balance")
	}
	if shouldSendBalanceReminder(20, 1, 0) {
		t.Fatal("did not expect reminder when there is no daily spend")
	}
}
