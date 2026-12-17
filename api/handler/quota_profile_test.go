package handler

import (
	"net/http"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func newQuotaTestProxy() *ProxyHandler {
	now := time.Now()
	return &ProxyHandler{
		local: repo.NewLocal(),
		usage: repo.NewUsage(true),
		date:  now.Format(conf.DateFormat),
		month: now.Format(conf.MonthFormat),
	}
}

func TestRole3UserFilterFallsBackToPaygWhenDailyLimitReached(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	oldBalanceLimit := conf.BalanceLimit
	conf.BalanceLimit = 0
	t.Cleanup(func() {
		conf.BalanceLimit = oldBalanceLimit
	})

	p := newQuotaTestProxy()
	user := unlimitedUser()
	user.Role = 3
	user.DailyLimit = 5
	user.HardLimit = 10
	user.Requests = 1
	user.Status = true
	user.CreditBalance = splitFundingCredits()

	p.usage.GetMutableUserQuotaUsage(nil, user.ID, p.date).CreditUsed = 6
	p.usage.GetMutableUserQuotaUsage(nil, user.ID, p.month).CreditUsed = 6

	quota := newRequestQuotaState(user)
	status, err := userFilter(user, "/v1/chat/completions", http.MethodPost, false, p, quota)
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected role 3 request to fall back to payg, got status=%d err=%v", status, err)
	}
	if quota.fundingSource() != models.FundingSourcePayg {
		t.Fatalf("expected payg funding after quota fallback, got %s", quota.fundingSource())
	}
}

func TestRole0UserFilterSkipsBusinessQuotaChecks(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	oldBalanceLimit := conf.BalanceLimit
	conf.BalanceLimit = 0
	t.Cleanup(func() {
		conf.BalanceLimit = oldBalanceLimit
	})

	p := newQuotaTestProxy()
	user := unlimitedUser()
	user.Role = 0
	user.DailyLimit = 1
	user.HardLimit = 1
	user.RPD = 1
	user.Requests = 1
	user.Status = true
	user.CreditBalance = splitFundingCredits()

	p.usage.GetMutableUserUsage(nil, user.ID, p.date).CreditUsed = 99
	p.usage.GetMutableUserUsage(nil, user.ID, p.month).CreditUsed = 99
	p.local.Set(userDailyRequestKey(user.ID, p.date), 5, time.Hour)

	status, err := userFilter(user, "/v1/chat/completions", http.MethodPost, false, p, newRequestQuotaState(user))
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected role 0 request to skip business quota checks, got status=%d err=%v", status, err)
	}
}

func TestRole2UserFilterBlocksWhenDailyLimitReachedEvenWithPaygBalance(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	oldBalanceLimit := conf.BalanceLimit
	conf.BalanceLimit = 0
	t.Cleanup(func() {
		conf.BalanceLimit = oldBalanceLimit
	})

	p := newQuotaTestProxy()
	user := unlimitedUser()
	user.Role = 2
	user.DailyLimit = 5
	user.HardLimit = 10
	user.Requests = 1
	user.Status = true
	user.CreditBalance = splitFundingCredits()

	p.usage.GetMutableUserUsage(nil, user.ID, p.date).CreditUsed = 6
	p.usage.GetMutableUserUsage(nil, user.ID, p.month).CreditUsed = 6

	status, err := userFilter(user, "/v1/chat/completions", http.MethodPost, false, p, newRequestQuotaState(user))
	if err == nil || status != http.StatusTooManyRequests {
		t.Fatalf("expected strict role 2 request to be blocked by daily limit, got status=%d err=%v", status, err)
	}
}

func TestRole2UserFilterBlocksWhenHardLimitReachedEvenWithPaygBalance(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	oldBalanceLimit := conf.BalanceLimit
	conf.BalanceLimit = 0
	t.Cleanup(func() {
		conf.BalanceLimit = oldBalanceLimit
	})

	p := newQuotaTestProxy()
	user := unlimitedUser()
	user.Role = 2
	user.DailyLimit = 50
	user.HardLimit = 10
	user.Requests = 1
	user.Status = true
	user.CreditBalance = splitFundingCredits()

	p.usage.GetMutableUserUsage(nil, user.ID, p.date).CreditUsed = 6
	p.usage.GetMutableUserUsage(nil, user.ID, p.month).CreditUsed = 11

	status, err := userFilter(user, "/v1/chat/completions", http.MethodPost, false, p, newRequestQuotaState(user))
	if err == nil || status != http.StatusTooManyRequests {
		t.Fatalf("expected strict role 2 request to be blocked by hard limit, got status=%d err=%v", status, err)
	}
}

func TestRole3PaygUserFilterDoesNotCloneTotalUsage(t *testing.T) {
	withRateLimitConfig(t, true, nil)

	p := newQuotaTestProxy()
	user := unlimitedUser()
	user.Role = 3
	user.Status = true
	user.CreditBalance = models.CreditBalance{{
		Amount:    20,
		Balance:   20,
		Reference: "addon",
		ExpiresAt: time.Now().AddDate(0, 1, 0),
	}}

	p.usage.GetMutableUserUsage(nil, user.ID, p.date).CreditUsed = 99
	p.usage.GetMutableUserUsage(nil, user.ID, p.date).Requests = 7

	quota := newRequestQuotaState(user)
	if quota.businessQuotaEnabled() {
		t.Fatalf("expected payg-only role 3 quota to bypass business usage tracking")
	}

	_, _ = userFilter(user, "/v1/chat/completions", http.MethodPost, false, p, quota)

	strictQuota := p.usage.GetUserQuotaUsageStrict(nil, user.ID, p.date)
	if strictQuota.CreditUsed != 0 {
		t.Fatalf("expected strict quota usage to remain empty on payg path, got %.2f", strictQuota.CreditUsed)
	}
	if strictQuota.Requests != 0 {
		t.Fatalf("expected strict quota requests 0 on payg path, got %d", strictQuota.Requests)
	}
}
