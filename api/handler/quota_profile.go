package handler

import (
	"xsi/models"
)

type quotaProfile string

const (
	quotaProfileDisabled                    quotaProfile = "quota_disabled"
	quotaProfileStrict                      quotaProfile = "quota_strict"
	quotaProfileSubscriptionWithAddonBypass quotaProfile = "subscription_with_addon_bypass"
)

type requestQuotaState struct {
	Profile       quotaProfile
	FundingSource models.FundingSource
}

type fundingUsageBreakdown struct {
	Subscription float64
	Payg         float64
}

func resolveQuotaProfile(user *models.User) quotaProfile {
	if user == nil {
		return quotaProfileStrict
	}

	switch user.Role {
	case 0, 1:
		return quotaProfileDisabled
	case 2:
		return quotaProfileStrict
	case 3:
		return quotaProfileSubscriptionWithAddonBypass
	default:
		// Keep undeclared roles on the legacy strict path until they get
		// their own explicit semantics.
		return quotaProfileStrict
	}
}

func newRequestQuotaState(user *models.User) *requestQuotaState {
	state := &requestQuotaState{
		Profile:       resolveQuotaProfile(user),
		FundingSource: models.FundingSourceAuto,
	}

	if state.Profile != quotaProfileSubscriptionWithAddonBypass || user == nil {
		return state
	}

	subscriptionBalance := models.CalculateFundingBalance(user.CreditBalance, models.FundingSourceSubscription)
	paygBalance := models.CalculateFundingBalance(user.CreditBalance, models.FundingSourcePayg)
	switch {
	case subscriptionBalance > 0:
		state.FundingSource = models.FundingSourceSubscription
	case paygBalance > 0:
		state.FundingSource = models.FundingSourcePayg
	default:
		state.FundingSource = models.FundingSourceSubscription
	}

	return state
}

func (s *requestQuotaState) businessQuotaEnabled() bool {
	if s == nil {
		return true
	}

	switch s.Profile {
	case quotaProfileDisabled:
		return false
	case quotaProfileSubscriptionWithAddonBypass:
		return s.FundingSource == models.FundingSourceSubscription
	default:
		return true
	}
}

func (s *requestQuotaState) fundingSource() models.FundingSource {
	if s == nil {
		return models.FundingSourceAuto
	}
	return s.FundingSource
}

func (s *requestQuotaState) shouldTrackBusinessUsage() bool {
	return s.businessQuotaEnabled()
}

func (s *requestQuotaState) canBypassWithPayg(user *models.User) bool {
	if s == nil || s.Profile != quotaProfileSubscriptionWithAddonBypass || user == nil {
		return false
	}
	return models.CalculateFundingBalance(user.CreditBalance, models.FundingSourcePayg) > 0
}

func (s *requestQuotaState) switchToPayg(user *models.User) bool {
	if !s.canBypassWithPayg(user) {
		return false
	}
	s.FundingSource = models.FundingSourcePayg
	return true
}

func (b *fundingUsageBreakdown) add(funding models.FundingSource, amount float64) {
	if b == nil || amount <= 0 {
		return
	}
	switch funding {
	case models.FundingSourceSubscription:
		b.Subscription += amount
	case models.FundingSourcePayg:
		b.Payg += amount
	}
}

func (b fundingUsageBreakdown) total() float64 {
	return b.Subscription + b.Payg
}

func fundingUsageBreakdownFromBalanceDelta(before, after models.CreditBalance, total float64) fundingUsageBreakdown {
	if total <= 0 {
		return fundingUsageBreakdown{}
	}

	breakdown := fundingUsageBreakdown{}

	subscriptionBefore := models.CalculateFundingBalance(before, models.FundingSourceSubscription)
	subscriptionAfter := models.CalculateFundingBalance(after, models.FundingSourceSubscription)
	if subscriptionBefore > subscriptionAfter {
		breakdown.Subscription = min(subscriptionBefore-subscriptionAfter, total)
	}

	remaining := total - breakdown.Subscription
	if remaining <= 0 {
		return breakdown
	}

	paygBefore := models.CalculateFundingBalance(before, models.FundingSourcePayg)
	paygAfter := models.CalculateFundingBalance(after, models.FundingSourcePayg)
	if paygBefore > paygAfter {
		breakdown.Payg = min(paygBefore-paygAfter, remaining)
	}

	return breakdown
}

func applyFundingUsageBreakdown(credits models.CreditBalance, breakdown fundingUsageBreakdown) models.CreditBalance {
	if breakdown.Subscription > 0 {
		credits = models.UpdateBalanceByFunding(credits, -breakdown.Subscription, "Deduction", models.FundingSourceSubscription)
	}
	if breakdown.Payg > 0 {
		credits = models.UpdateBalanceByFunding(credits, -breakdown.Payg, "Deduction", models.FundingSourcePayg)
	}
	return credits
}
