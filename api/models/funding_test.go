package models

import (
	"testing"
	"time"
)

func TestUpdateBalanceByFundingDeductsOnlyMatchingBuckets(t *testing.T) {
	expiry := time.Now().AddDate(0, 1, 0)
	credits := CreditBalance{
		{Amount: 10, Balance: 10, Reference: "[SUB] monthly", ExpiresAt: expiry},
		{Amount: 20, Balance: 20, Reference: "addon", ExpiresAt: expiry},
	}

	updated := UpdateBalanceByFunding(credits, -6, "Deduction", FundingSourceSubscription)
	if got := CalculateFundingBalance(updated, FundingSourceSubscription); got != 4 {
		t.Fatalf("expected subscription balance 4, got %.2f", got)
	}
	if got := CalculateFundingBalance(updated, FundingSourcePayg); got != 20 {
		t.Fatalf("expected payg balance 20, got %.2f", got)
	}

	updated = UpdateBalanceByFunding(updated, -5, "Deduction", FundingSourcePayg)
	if got := CalculateFundingBalance(updated, FundingSourceSubscription); got != 4 {
		t.Fatalf("expected subscription balance to stay 4, got %.2f", got)
	}
	if got := CalculateFundingBalance(updated, FundingSourcePayg); got != 15 {
		t.Fatalf("expected payg balance 15, got %.2f", got)
	}
}

func TestUpdateBalanceByFundingCreatesSourceSpecificDebtWhenBucketMissing(t *testing.T) {
	updated := UpdateBalanceByFunding(nil, -3, "Deduction", FundingSourceSubscription)
	if len(updated) != 1 {
		t.Fatalf("expected one debt bucket, got %d", len(updated))
	}
	if updated[0].Reference != debtCarryReference(FundingSourceSubscription) {
		t.Fatalf("expected dedicated subscription debt bucket, got %q", updated[0].Reference)
	}
	if got := CalculateFundingBalance(updated, FundingSourceSubscription); got != -3 {
		t.Fatalf("expected subscription balance -3, got %.2f", got)
	}
	if !updated[0].ExpiresAt.IsZero() {
		t.Fatalf("expected debt bucket to have zero expiry, got %v", updated[0].ExpiresAt)
	}
}

func TestUpdateBalancePositiveRepaysSameSourceDebtBeforeCreatingCard(t *testing.T) {
	now := time.Now()
	credits := CreditBalance{
		{Amount: -5, Balance: -5, Reference: debtCarryReference(FundingSourcePayg), GrantedAt: now.Add(-time.Hour)},
	}

	updated := UpdateBalance(credits, 3, "topup")
	if len(updated) != 1 {
		t.Fatalf("expected one remaining debt bucket, got %d", len(updated))
	}
	if updated[0].Reference != debtCarryReference(FundingSourcePayg) {
		t.Fatalf("expected payg debt bucket to remain, got %q", updated[0].Reference)
	}
	if !floatEquals(updated[0].Balance, -2) || !floatEquals(updated[0].Amount, -2) {
		t.Fatalf("expected remaining debt -2, got %+v", updated[0])
	}

	updated = UpdateBalance(updated, 10, "topup")
	if len(updated) != 1 {
		t.Fatalf("expected one positive topup bucket after debt repayment, got %d", len(updated))
	}
	if updated[0].Reference != "topup" {
		t.Fatalf("expected positive bucket reference to stay topup, got %q", updated[0].Reference)
	}
	if !floatEquals(updated[0].Balance, 8) || !floatEquals(updated[0].Amount, 8) {
		t.Fatalf("expected remaining positive balance 8, got %+v", updated[0])
	}
}

func TestUpdateBalanceByFundingPositiveRepaysOnlyMatchingDebt(t *testing.T) {
	now := time.Now()
	credits := CreditBalance{
		{Amount: -4, Balance: -4, Reference: debtCarryReference(FundingSourceSubscription), GrantedAt: now.Add(-2 * time.Hour)},
		{Amount: -6, Balance: -6, Reference: debtCarryReference(FundingSourcePayg), GrantedAt: now.Add(-time.Hour)},
	}

	updated := UpdateBalanceByFunding(credits, 5, "monthly", FundingSourceSubscription)
	if got := CalculateFundingBalance(updated, FundingSourceSubscription); !floatEquals(got, 1) {
		t.Fatalf("expected subscription balance 1 after debt repayment, got %.2f", got)
	}
	if got := CalculateFundingBalance(updated, FundingSourcePayg); !floatEquals(got, -6) {
		t.Fatalf("expected payg debt to remain -6, got %.2f", got)
	}
	if len(updated) != 2 {
		t.Fatalf("expected payg debt and one subscription bucket, got %+v", updated)
	}

	subBucketFound := false
	for _, credit := range updated {
		if credit.Reference == debtCarryReference(FundingSourcePayg) {
			continue
		}
		subBucketFound = true
		if credit.Reference != normalizeFundingReference("monthly", FundingSourceSubscription) {
			t.Fatalf("expected subscription topup reference, got %q", credit.Reference)
		}
		if !floatEquals(credit.Balance, 1) || !floatEquals(credit.Amount, 1) {
			t.Fatalf("expected subscription remainder 1, got %+v", credit)
		}
	}
	if !subBucketFound {
		t.Fatalf("expected subscription bucket to be created, got %+v", updated)
	}
}

func TestUpdateBalanceByFundingPaygRemovesStaleSubscriptionMarker(t *testing.T) {
	updated := UpdateBalanceByFunding(nil, 5, "[SUB] recharge", FundingSourcePayg)
	if len(updated) != 1 {
		t.Fatalf("expected one payg bucket, got %d", len(updated))
	}
	if updated[0].Reference != "recharge" {
		t.Fatalf("expected stale subscription marker to be removed, got %q", updated[0].Reference)
	}
	if got := CalculateFundingBalance(updated, FundingSourcePayg); !floatEquals(got, 5) {
		t.Fatalf("expected payg balance 5, got %.2f", got)
	}
}
