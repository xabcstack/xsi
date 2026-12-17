package models

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

var creditTransferTestTimeBase = time.Now().UTC().Truncate(time.Second)

func creditTransferFutureTime(months, days int) time.Time {
	return creditTransferTestTimeBase.AddDate(0, months, days)
}

func creditTransferPastTime(days int) time.Time {
	return creditTransferTestTimeBase.AddDate(0, 0, -days)
}

func TestTransferCreditBucketsPreservesSplitExpiry(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(1, 0)
	expB := creditTransferFutureTime(3, 0)
	source := CreditBalance{
		{Amount: 2000, Balance: 2000, ExpiresAt: expA},
		{Amount: 3000, Balance: 3000, ExpiresAt: expB},
	}

	remaining, transferred, err := TransferCreditBuckets(source, 2500, 1, "transfer")
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if len(remaining) != 1 {
		t.Fatalf("expected exhausted bucket to be pruned, got %d remaining buckets: %+v", len(remaining), remaining)
	}
	if got := remaining[0].Balance; !floatEquals(got, 2500) {
		t.Fatalf("expected remaining balance to be 2500, got %.6f", got)
	}

	if len(transferred) != 2 {
		t.Fatalf("expected 2 transferred buckets, got %d", len(transferred))
	}
	assertCredit(t, transferred[0], 2000, expA)
	assertCredit(t, transferred[1], 500, expB)
}

func TestTransferCreditBucketsAppliesRateScaleAndExpiryCap(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(1, 0)
	expB := creditTransferFutureTime(3, 0)
	capExpiry := creditTransferFutureTime(2, 0)
	source := CreditBalance{
		{Amount: 1000, Balance: 1000, ExpiresAt: expA},
		{Amount: 1500, Balance: 1500, ExpiresAt: expB},
	}

	remaining, transferred, err := TransferCreditBuckets(source, 2500, 2, "transfer", capExpiry)
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if !floatEquals(CalculateBalance(remaining), 0) {
		t.Fatalf("expected remaining balance to be 0, got %.6f", CalculateBalance(remaining))
	}
	if len(transferred) != 2 {
		t.Fatalf("expected 2 transferred buckets, got %d", len(transferred))
	}

	assertCredit(t, transferred[0], 2000, expA)
	assertCredit(t, transferred[1], 3000, capExpiry)
}

func TestTransferCreditBucketsReturnsErrorWhenInsufficient(t *testing.T) {
	t.Parallel()

	source := CreditBalance{
		{Amount: 100, Balance: 100, ExpiresAt: time.Now().Add(24 * time.Hour)},
	}

	_, _, err := TransferCreditBuckets(source, 200, 1, "transfer")
	if !errors.Is(err, ErrInsufficientTransferBalance) {
		t.Fatalf("expected ErrInsufficientTransferBalance, got %v", err)
	}
}

func TestTransferCreditBucketsByFundingConsumesOnlyMatchingBuckets(t *testing.T) {
	t.Parallel()

	expSub := creditTransferFutureTime(1, 0)
	expPayg := creditTransferFutureTime(2, 0)
	source := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] monthly", ExpiresAt: expSub},
		{Amount: 200, Balance: 200, Reference: "addon", ExpiresAt: expPayg},
	}

	remaining, transferred, err := TransferCreditBucketsByFunding(source, 60, 1, "Recharge through parent", FundingSourceSubscription)
	if err != nil {
		t.Fatalf("TransferCreditBucketsByFunding returned error: %v", err)
	}

	if len(transferred) != 1 {
		t.Fatalf("expected one transferred bucket, got %d", len(transferred))
	}
	if !IsSubscriptionCreditReference(transferred[0].Reference) {
		t.Fatalf("expected transferred reference to keep subscription marker, got %q", transferred[0].Reference)
	}
	assertCredit(t, transferred[0], 60, expSub)

	if got := CalculateFundingBalance(remaining, FundingSourceSubscription); !floatEquals(got, 40) {
		t.Fatalf("expected remaining subscription balance 40, got %.6f", got)
	}
	if got := CalculateFundingBalance(remaining, FundingSourcePayg); !floatEquals(got, 200) {
		t.Fatalf("expected payg balance to stay 200, got %.6f", got)
	}
}

func TestTransferCreditBucketsByFundingReturnsErrorWhenMatchingSourceIsInsufficient(t *testing.T) {
	t.Parallel()

	source := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] monthly", ExpiresAt: time.Now().Add(24 * time.Hour)},
		{Amount: 200, Balance: 200, Reference: "addon", ExpiresAt: time.Now().Add(48 * time.Hour)},
	}

	_, _, err := TransferCreditBucketsByFunding(source, 150, 1, "Recharge through parent", FundingSourceSubscription)
	if !errors.Is(err, ErrInsufficientTransferBalance) {
		t.Fatalf("expected ErrInsufficientTransferBalance, got %v", err)
	}
}

func TestTransferCreditBucketsPreservingFundingKeepsMixedSources(t *testing.T) {
	t.Parallel()

	expSub := creditTransferFutureTime(1, 0)
	expPayg := creditTransferFutureTime(2, 0)
	source := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] monthly", ExpiresAt: expSub},
		{Amount: 200, Balance: 200, Reference: "addon", ExpiresAt: expPayg},
	}

	remaining, transferred, err := TransferCreditBucketsPreservingFunding(source, 150, 1, "delegate")
	if err != nil {
		t.Fatalf("TransferCreditBucketsPreservingFunding returned error: %v", err)
	}

	if len(transferred) != 2 {
		t.Fatalf("expected two transferred buckets, got %d", len(transferred))
	}
	if !IsSubscriptionCreditReference(transferred[0].Reference) {
		t.Fatalf("expected first transferred bucket to keep subscription marker, got %q", transferred[0].Reference)
	}
	if IsSubscriptionCreditReference(transferred[1].Reference) {
		t.Fatalf("expected second transferred bucket to stay payg, got %q", transferred[1].Reference)
	}
	assertCredit(t, transferred[0], 100, expSub)
	assertCredit(t, transferred[1], 50, expPayg)

	if got := CalculateFundingBalance(remaining, FundingSourceSubscription); !floatEquals(got, 0) {
		t.Fatalf("expected remaining subscription balance 0, got %.6f", got)
	}
	if got := CalculateFundingBalance(remaining, FundingSourcePayg); !floatEquals(got, 150) {
		t.Fatalf("expected remaining payg balance 150, got %.6f", got)
	}
}

func TestTransferCreditBucketsMergesSameExpiryTargetBuckets(t *testing.T) {
	t.Parallel()

	expiry := creditTransferFutureTime(1, 0)
	source := CreditBalance{
		{Amount: 100, Balance: 100, ExpiresAt: expiry},
		{Amount: 50, Balance: 50, ExpiresAt: expiry},
	}

	_, transferred, err := TransferCreditBuckets(source, 150, 1, "transfer")
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if len(transferred) != 1 {
		t.Fatalf("expected 1 merged transferred bucket, got %d", len(transferred))
	}
	assertCredit(t, transferred[0], 150, expiry)
}

func TestCommonCreditExpiryReturnsZeroForMixedExpiry(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(1, 0)
	expB := creditTransferFutureTime(3, 0)
	credits := CreditBalance{
		{Balance: 100, ExpiresAt: expA},
		{Balance: 100, ExpiresAt: expB},
	}

	if expiry := CommonCreditExpiry(credits); !expiry.IsZero() {
		t.Fatalf("expected zero expiry for mixed buckets, got %v", expiry)
	}
}

func TestCommonCreditExpiryReturnsSharedExpiry(t *testing.T) {
	t.Parallel()

	expiry := creditTransferFutureTime(1, 0)
	credits := CreditBalance{
		{Balance: 100, ExpiresAt: expiry},
		{Balance: 200, ExpiresAt: expiry},
	}

	if got := CommonCreditExpiry(credits); !got.Equal(expiry) {
		t.Fatalf("expected shared expiry %v, got %v", expiry, got)
	}
}

func TestLatestActiveCreditExpiryDoesNotDependOnBucketOrder(t *testing.T) {
	t.Parallel()

	now := creditTransferTestTimeBase
	latestExpiry := now.AddDate(0, 2, 0)
	credits := CreditBalance{
		{Balance: 80, Reference: "latest-first", ExpiresAt: latestExpiry},
		{Balance: 100, Reference: "expired", ExpiresAt: now.Add(-time.Hour)},
		{Balance: -20, Reference: "debt", ExpiresAt: now.AddDate(0, 5, 0)},
		{Balance: 40, Reference: "soon-last", ExpiresAt: now.Add(24 * time.Hour)},
	}

	if got := LatestActiveCreditExpiry(credits, now); !got.Equal(latestExpiry) {
		t.Fatalf("expected latest active expiry %v, got %v", latestExpiry, got)
	}
}

func TestLatestActiveCreditExpiryReturnsNoFiniteCapForNonExpiringBucket(t *testing.T) {
	t.Parallel()

	now := creditTransferTestTimeBase
	credits := CreditBalance{
		{Balance: 100, Reference: "dated", ExpiresAt: now.AddDate(0, 1, 0)},
		{Balance: 20, Reference: "non-expiring"},
	}

	if got := LatestActiveCreditExpiry(credits, now); !got.IsZero() {
		t.Fatalf("expected no finite expiry cap, got %v", got)
	}
}

func TestCalculateBalanceIgnoresExpiredPositiveBuckets(t *testing.T) {
	t.Parallel()

	now := time.Now()
	credits := CreditBalance{
		{Balance: 100, ExpiresAt: now.Add(-time.Hour)},
		{Balance: 60, ExpiresAt: now.Add(24 * time.Hour)},
		{Balance: -15, ExpiresAt: now.Add(-24 * time.Hour)},
	}

	if got := CalculateBalance(credits); !floatEquals(got, 45) {
		t.Fatalf("expected active balance 45, got %.6f", got)
	}
}

func TestCalculateBalanceTreatsZeroExpiryAsActive(t *testing.T) {
	t.Parallel()

	credits := CreditBalance{
		{Balance: 100, ExpiresAt: time.Time{}},
		{Balance: -15, ExpiresAt: time.Now().Add(-24 * time.Hour)},
	}

	if got := CalculateBalance(credits); !floatEquals(got, 85) {
		t.Fatalf("expected zero-expiry balance 85, got %.6f", got)
	}
}

func TestUpdateBalanceDeductsOnlyFromActiveBuckets(t *testing.T) {
	t.Parallel()

	now := time.Now()
	credits := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "expired", ExpiresAt: now.Add(-time.Hour)},
		{Amount: 40, Balance: 40, Reference: "soon", ExpiresAt: now.Add(24 * time.Hour)},
		{Amount: 20, Balance: 20, Reference: "later", ExpiresAt: now.Add(48 * time.Hour)},
	}

	updated := UpdateBalance(credits, -50, "Deduction")

	if len(updated) != 1 {
		t.Fatalf("expected one remaining active bucket, got %d buckets: %+v", len(updated), updated)
	}
	if updated[0].Reference != "later" {
		t.Fatalf("expected later bucket to remain, got %+v", updated[0])
	}
	if !floatEquals(updated[0].Balance, 10) {
		t.Fatalf("expected later bucket balance 10, got %+v", updated[0])
	}
	if got := CalculateBalance(updated); !floatEquals(got, 10) {
		t.Fatalf("expected active balance 10 after deduction, got %.6f", got)
	}
}

func TestTransferCreditBucketsSkipsExpiredPositiveBuckets(t *testing.T) {
	t.Parallel()

	now := time.Now()
	expA := now.Add(24 * time.Hour)
	expB := now.Add(48 * time.Hour)
	source := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "expired", ExpiresAt: now.Add(-time.Hour)},
		{Amount: 80, Balance: 80, Reference: "active-a", ExpiresAt: expA},
		{Amount: 50, Balance: 50, Reference: "active-b", ExpiresAt: expB},
	}

	remaining, transferred, err := TransferCreditBuckets(source, 100, 1, "transfer")
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if len(transferred) != 2 {
		t.Fatalf("expected 2 transferred buckets, got %d", len(transferred))
	}
	assertCredit(t, transferred[0], 80, expA)
	assertCredit(t, transferred[1], 20, expB)

	if len(remaining) != 1 {
		t.Fatalf("expected one remaining active bucket, got %d buckets: %+v", len(remaining), remaining)
	}
	if remaining[0].Reference != "active-b" {
		t.Fatalf("expected active-b bucket to remain, got %+v", remaining[0])
	}
	if !floatEquals(remaining[0].Balance, 30) || !remaining[0].ExpiresAt.Equal(expB) {
		t.Fatalf("expected partially consumed active-b bucket after transfer, got %+v", remaining[0])
	}
	if got := CalculateBalance(remaining); !floatEquals(got, 30) {
		t.Fatalf("expected remaining active balance 30, got %.6f", got)
	}
}

func TestCleanExpiredCreditsCollapsesDirtyNegativeCardsIntoDebtCarry(t *testing.T) {
	t.Parallel()

	now := time.Now()
	credits := CreditBalance{
		{Amount: 3, Balance: -1.5, Reference: "Sign-up bonus", GrantedAt: now.Add(-48 * time.Hour), ExpiresAt: now.AddDate(1, 0, 0)},
		{Amount: 10, Balance: -2.5, Reference: "Recharge through root", GrantedAt: now.Add(-24 * time.Hour), ExpiresAt: now.AddDate(0, 1, 0)},
		{Amount: 20, Balance: 20, Reference: "active", ExpiresAt: now.AddDate(0, 2, 0)},
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 1 {
		t.Fatalf("expected same-source positive balance to absorb dirty debt, got %+v", cleaned)
	}
	if cleaned[0].Reference != "active" {
		t.Fatalf("expected active bucket to remain, got %+v", cleaned[0])
	}
	if !floatEquals(cleaned[0].Balance, 16) || !floatEquals(cleaned[0].Amount, 20) {
		t.Fatalf("expected active bucket to absorb debt and keep granted amount, got %+v", cleaned[0])
	}
}

func TestCleanExpiredCreditsOffsetsDebtAgainstLatestSameFundingPositiveBuckets(t *testing.T) {
	t.Parallel()

	expSoon := creditTransferFutureTime(1, 0)
	expLate := creditTransferFutureTime(3, 0)
	credits := CreditBalance{
		{Amount: 3, Balance: -1.5, Reference: "Sign-up bonus", GrantedAt: time.Now().Add(-48 * time.Hour), ExpiresAt: expSoon},
		{Amount: 10, Balance: 10, Reference: "soon", ExpiresAt: expSoon},
		{Amount: 8, Balance: 8, Reference: "late", ExpiresAt: expLate},
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 2 {
		t.Fatalf("expected debt to be fully absorbed by positive balance, got %+v", cleaned)
	}
	if cleaned[0].Reference != "soon" || !floatEquals(cleaned[0].Balance, 10) {
		t.Fatalf("expected earliest positive bucket to stay untouched, got %+v", cleaned[0])
	}
	if cleaned[1].Reference != "late" || !floatEquals(cleaned[1].Balance, 6.5) {
		t.Fatalf("expected latest positive bucket to absorb debt, got %+v", cleaned[1])
	}
}

func TestCleanExpiredCreditsDoesNotCompactAtTwelveBuckets(t *testing.T) {
	t.Parallel()

	expiry := creditTransferFutureTime(1, 0)
	credits := make(CreditBalance, 0, 12)
	for i := 0; i < 12; i++ {
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: fmt.Sprintf("normal-%d", i),
			ExpiresAt: expiry,
		})
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 12 {
		t.Fatalf("expected 12 buckets to stay unmerged, got %d", len(cleaned))
	}
	for _, credit := range cleaned {
		if isAggregatedCreditReference(credit.Reference) {
			t.Fatalf("did not expect aggregation below threshold, got %+v", cleaned)
		}
	}
}

func TestCleanExpiredCreditsPreservesDelegatedBuckets(t *testing.T) {
	t.Parallel()

	expiry := creditTransferFutureTime(1, 0)
	credits := make(CreditBalance, 0, 13)
	for i := 0; i < 12; i++ {
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: fmt.Sprintf("normal-%d", i),
			ExpiresAt: expiry,
		})
	}
	credits = append(credits, Credit{
		Amount:    50,
		Balance:   50,
		Reference: "Recharge through parent [2026-03-10 00:00:00.000]",
		ExpiresAt: expiry,
	})

	cleaned := CleanExpiredCredits(credits)

	delegatedBuckets := 0
	delegatedBalance := 0.0
	normalBalance := 0.0
	for _, credit := range cleaned {
		if IsDelegatedCreditReference(credit.Reference) {
			delegatedBuckets++
			delegatedBalance += credit.Balance
			continue
		}
		normalBalance += credit.Balance
	}

	if delegatedBuckets != 1 {
		t.Fatalf("expected delegated bucket to remain separate, got %d delegated buckets", delegatedBuckets)
	}
	if !floatEquals(delegatedBalance, 50) {
		t.Fatalf("expected delegated balance 50, got %.6f", delegatedBalance)
	}
	if !floatEquals(normalBalance, 120) {
		t.Fatalf("expected normal balance 120 after merge, got %.6f", normalBalance)
	}
}

func TestCleanExpiredCreditsDoesNotCompactRefundBucketsAtTwelve(t *testing.T) {
	t.Parallel()

	baseExpiry := creditTransferFutureTime(1, 0)
	credits := make(CreditBalance, 0, 12)
	for i := 0; i < 12; i++ {
		reference := fmt.Sprintf("Refund from child-%d [2026-03-01 00:00:00.000 %d]", i, i)
		if i%2 == 1 {
			reference = fmt.Sprintf("Refund to parent [%d]", i)
		}
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: reference,
			ExpiresAt: baseExpiry.AddDate(0, 0, i%7),
		})
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 12 {
		t.Fatalf("expected 12 refund buckets to stay unmerged, got %d", len(cleaned))
	}
	for _, credit := range cleaned {
		if strings.Contains(trimCreditReference(credit.Reference), refundAggregateMarker) {
			t.Fatalf("did not expect refund aggregation at threshold, got %+v", cleaned)
		}
	}
}

func TestCleanExpiredCreditsCompactsRefundBucketsAfterTwelve(t *testing.T) {
	t.Parallel()

	baseExpiry := creditTransferFutureTime(1, 0)
	credits := make(CreditBalance, 0, 13)
	for i := 0; i < 13; i++ {
		reference := fmt.Sprintf("Refund from child-%d [2026-03-01 00:00:00.000 %d]", i, i)
		if i%3 == 1 {
			reference = fmt.Sprintf("Refund to parent [%d]", i)
		}
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: reference,
			GrantedAt: baseExpiry.Add(-time.Duration(i) * time.Hour),
			ExpiresAt: baseExpiry.AddDate(0, 0, i%7),
		})
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 1 {
		t.Fatalf("expected refund buckets to compact into one bucket, got %+v", cleaned)
	}
	if !floatEquals(cleaned[0].Balance, 130) || !floatEquals(cleaned[0].Amount, 130) {
		t.Fatalf("expected compacted refund balance 130, got %+v", cleaned[0])
	}
	if !cleaned[0].ExpiresAt.Equal(baseExpiry) {
		t.Fatalf("expected compacted refund expiry %v, got %+v", baseExpiry, cleaned[0])
	}
	if !IsDelegatedCreditReference(cleaned[0].Reference) {
		t.Fatalf("expected compacted refund bucket to remain delegated, got %+v", cleaned[0])
	}
	if !strings.Contains(trimCreditReference(cleaned[0].Reference), refundAggregateMarker) {
		t.Fatalf("expected compacted refund reference to use aggregate marker, got %+v", cleaned[0])
	}
}

func TestCleanExpiredCreditsStillCompactsNormalBucketsAfterRefundCompaction(t *testing.T) {
	t.Parallel()

	baseExpiry := creditTransferFutureTime(1, 0)
	credits := make(CreditBalance, 0, 33)
	for i := 0; i < 20; i++ {
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: fmt.Sprintf("normal-%d", i),
			ExpiresAt: baseExpiry,
		})
	}
	for i := 0; i < 13; i++ {
		reference := fmt.Sprintf("Refund from child-%d [2026-03-01 00:00:00.000 %d]", i, i)
		if i%2 == 0 {
			reference = fmt.Sprintf("Refund to parent [%d]", i)
		}
		credits = append(credits, Credit{
			Amount:    10,
			Balance:   10,
			Reference: reference,
			ExpiresAt: baseExpiry.AddDate(0, 0, i%7),
		})
	}

	cleaned := CleanExpiredCredits(credits)
	if len(cleaned) != 2 {
		t.Fatalf("expected one compacted normal bucket and one compacted refund bucket, got %+v", cleaned)
	}

	normalBuckets := 0
	refundBuckets := 0
	for _, credit := range cleaned {
		switch {
		case isRefundCreditReference(credit.Reference):
			refundBuckets++
			if !floatEquals(credit.Balance, 130) {
				t.Fatalf("expected compacted refund balance 130, got %+v", credit)
			}
		default:
			normalBuckets++
			if !floatEquals(credit.Balance, 200) {
				t.Fatalf("expected compacted normal balance 200, got %+v", credit)
			}
			if !isAggregatedCreditReference(credit.Reference) {
				t.Fatalf("expected normal bucket to still use generic aggregate marker, got %+v", credit)
			}
		}
	}

	if normalBuckets != 1 || refundBuckets != 1 {
		t.Fatalf("expected one normal and one refund bucket, got %+v", cleaned)
	}
}

func TestAppendCreditBucketsRepaysDebtBeforeAppendingRemainder(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(1, 0)
	expB := creditTransferFutureTime(2, 0)
	base := CreditBalance{
		{Amount: -30, Balance: -30, Reference: debtCarryReference(FundingSourcePayg), GrantedAt: time.Now().Add(-time.Hour)},
	}
	additions := CreditBalance{
		{Amount: 20, Balance: 20, Reference: "Recharge through parent", ExpiresAt: expA},
		{Amount: 20, Balance: 20, Reference: "Recharge through parent", ExpiresAt: expB},
	}

	updated := AppendCreditBuckets(base, additions)
	if len(updated) != 1 {
		t.Fatalf("expected one remaining transferred bucket, got %+v", updated)
	}
	if updated[0].Reference != "Recharge through parent" {
		t.Fatalf("expected transferred reference to remain, got %+v", updated[0])
	}
	if !updated[0].ExpiresAt.Equal(expB) {
		t.Fatalf("expected remainder to keep later expiry after debt repayment, got %+v", updated[0])
	}
	if !floatEquals(updated[0].Balance, 10) || !floatEquals(updated[0].Amount, 10) {
		t.Fatalf("expected remainder balance 10, got %+v", updated[0])
	}
}

func TestAppendCreditBucketsCompactsRefundBucketsOnWrite(t *testing.T) {
	t.Parallel()

	baseExpiry := creditTransferFutureTime(1, 0)
	base := make(CreditBalance, 0, 12)
	for i := 0; i < 12; i++ {
		reference := fmt.Sprintf("Refund from child-%d [2026-03-01 00:00:00.000 %d]", i, i)
		if i%2 == 0 {
			reference = fmt.Sprintf("Refund to parent [%d]", i)
		}
		base = append(base, Credit{
			Amount:    10,
			Balance:   10,
			Reference: reference,
			ExpiresAt: baseExpiry.AddDate(0, 0, i%7),
		})
	}

	additions := CreditBalance{
		{
			Amount:    15,
			Balance:   15,
			Reference: "Refund from child-extra [2026-03-01 00:00:00.000 99]",
			ExpiresAt: baseExpiry.AddDate(0, 0, 6),
		},
	}

	updated := AppendCreditBuckets(base, additions)
	if len(updated) != 1 {
		t.Fatalf("expected write-time refund compaction to leave one bucket, got %+v", updated)
	}
	if !floatEquals(updated[0].Balance, 135) || !floatEquals(updated[0].Amount, 135) {
		t.Fatalf("expected compacted refund balance 135, got %+v", updated[0])
	}
	if !updated[0].ExpiresAt.Equal(baseExpiry) {
		t.Fatalf("expected compacted refund expiry %v, got %+v", baseExpiry, updated[0])
	}
	if !strings.Contains(trimCreditReference(updated[0].Reference), refundAggregateMarker) {
		t.Fatalf("expected compacted refund reference to use aggregate marker, got %+v", updated[0])
	}
}

func TestDelegationRechargeUsesSoonestPaidBucketInsteadOfLatestGiftExpiry(t *testing.T) {
	t.Parallel()

	paidExpiry := creditTransferFutureTime(1, 9)
	giftExpiry := creditTransferFutureTime(12, 9)
	parent := CreditBalance{
		{Amount: 20000, Balance: 20000, Reference: "paid", ExpiresAt: paidExpiry},
		{Amount: 5, Balance: 5, Reference: "gift", ExpiresAt: giftExpiry},
	}

	remaining, transferred, err := TransferCreditBuckets(parent, 5000, 1, "delegate")
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if len(transferred) != 1 {
		t.Fatalf("expected 1 transferred bucket, got %d", len(transferred))
	}
	assertCredit(t, transferred[0], 5000, paidExpiry)

	if got := CommonCreditExpiry(transferred); !got.Equal(paidExpiry) {
		t.Fatalf("expected delegated expiry %v, got %v", paidExpiry, got)
	}

	if !floatEquals(CalculateBalance(remaining), 15005) {
		t.Fatalf("expected remaining parent balance 15005, got %.6f", CalculateBalance(remaining))
	}
	if !floatEquals(remaining[len(remaining)-1].Balance, 5) || !remaining[len(remaining)-1].ExpiresAt.Equal(giftExpiry) {
		t.Fatalf("expected gifted long-expiry bucket to remain untouched, got %+v", remaining[len(remaining)-1])
	}
}

func TestDelegationRefundReturnsParentBucketsWithRateScale(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(2, 0)
	expB := creditTransferFutureTime(4, 0)
	child := CreditBalance{
		{Amount: 2000, Balance: 2000, Reference: "from-parent-a", ExpiresAt: expA},
		{Amount: 3000, Balance: 3000, Reference: "from-parent-b", ExpiresAt: expB},
	}

	updatedChild, returnedToParent, err := TransferCreditBuckets(child, 2500, 0.5, "refund")
	if err != nil {
		t.Fatalf("TransferCreditBuckets returned error: %v", err)
	}

	if !floatEquals(CalculateBalance(updatedChild), 2500) {
		t.Fatalf("expected child remaining balance 2500, got %.6f", CalculateBalance(updatedChild))
	}
	if len(returnedToParent) != 2 {
		t.Fatalf("expected 2 returned buckets, got %d", len(returnedToParent))
	}
	assertCredit(t, returnedToParent[0], 1000, expA)
	assertCredit(t, returnedToParent[1], 250, expB)

	if expiry := CommonCreditExpiry(returnedToParent); !expiry.IsZero() {
		t.Fatalf("expected mixed refund expiry to be zero, got %v", expiry)
	}
}

func TestSettleDelegatedCreditsOnDeleteReturnsBucketsAndDeductsFee(t *testing.T) {
	t.Parallel()

	expA := creditTransferFutureTime(2, 0)
	expB := creditTransferFutureTime(4, 0)
	parentExpiry := creditTransferFutureTime(8, 0)
	parent := CreditBalance{
		{Amount: 500, Balance: 500, Reference: "parent", ExpiresAt: parentExpiry},
	}
	child := CreditBalance{
		{Amount: 2000, Balance: 2000, Reference: "child-a", ExpiresAt: expA},
		{Amount: 3000, Balance: 3000, Reference: "child-b", ExpiresAt: expB},
	}

	updatedParent, granted, expiry, err := SettleDelegatedCreditsOnDelete(parent, child, 1, 2, 10, "delete")
	if err != nil {
		t.Fatalf("SettleDelegatedCreditsOnDelete returned error: %v", err)
	}

	if !expiry.IsZero() {
		t.Fatalf("expected mixed returned expiry to be zero, got %v", expiry)
	}
	if !floatEquals(granted, 2490) {
		t.Fatalf("expected parent credit granted 2490, got %.6f", granted)
	}
	if !floatEquals(CalculateBalance(updatedParent), 2990) {
		t.Fatalf("expected parent final balance 2990, got %.6f", CalculateBalance(updatedParent))
	}

	if len(updatedParent) != 3 {
		t.Fatalf("expected 3 parent buckets after delete settlement, got %d", len(updatedParent))
	}
	if !updatedParent[0].ExpiresAt.Equal(expA) || !floatEquals(updatedParent[0].Balance, 990) {
		t.Fatalf("expected fee to be deducted from earliest returned bucket, got %+v", updatedParent[0])
	}
}

func TestSettleDelegatedCreditsOnDeleteChargesDebtAndFee(t *testing.T) {
	t.Parallel()

	parentExpiry := creditTransferFutureTime(8, 0)
	parent := CreditBalance{
		{Amount: 1000, Balance: 1000, Reference: "parent", ExpiresAt: parentExpiry},
	}
	child := CreditBalance{
		{Amount: -200, Balance: -200, Reference: "debt", ExpiresAt: creditTransferPastTime(30)},
	}

	updatedParent, granted, expiry, err := SettleDelegatedCreditsOnDelete(parent, child, 1, 2, 10, "delete")
	if err != nil {
		t.Fatalf("SettleDelegatedCreditsOnDelete returned error: %v", err)
	}

	if !expiry.IsZero() {
		t.Fatalf("expected zero expiry for debt settlement, got %v", expiry)
	}
	if !floatEquals(granted, -110) {
		t.Fatalf("expected parent credit granted -110, got %.6f", granted)
	}
	if !floatEquals(CalculateBalance(updatedParent), 890) {
		t.Fatalf("expected parent final balance 890, got %.6f", CalculateBalance(updatedParent))
	}
}

func TestSettleDelegatedCreditsOnDeletePreservesFundingSources(t *testing.T) {
	t.Parallel()

	expSub := creditTransferFutureTime(2, 0)
	expPayg := creditTransferFutureTime(4, 0)
	parentExpiry := creditTransferFutureTime(8, 0)
	parent := CreditBalance{
		{Amount: 500, Balance: 500, Reference: "parent", ExpiresAt: parentExpiry},
	}
	child := CreditBalance{
		{Amount: 200, Balance: 200, Reference: "[SUB] child-sub", ExpiresAt: expSub},
		{Amount: 300, Balance: 300, Reference: "child-payg", ExpiresAt: expPayg},
	}

	updatedParent, granted, expiry, err := SettleDelegatedCreditsOnDelete(parent, child, 1, 1, 0, "delete")
	if err != nil {
		t.Fatalf("SettleDelegatedCreditsOnDelete returned error: %v", err)
	}

	if !expiry.IsZero() {
		t.Fatalf("expected mixed returned expiry to be zero, got %v", expiry)
	}
	if !floatEquals(granted, 500) {
		t.Fatalf("expected parent credit granted 500, got %.6f", granted)
	}
	if got := CalculateFundingBalance(updatedParent, FundingSourceSubscription); !floatEquals(got, 200) {
		t.Fatalf("expected parent subscription balance 200, got %.6f", got)
	}
	if got := CalculateFundingBalance(updatedParent, FundingSourcePayg); !floatEquals(got, 800) {
		t.Fatalf("expected parent payg balance 800, got %.6f", got)
	}
}

func TestSettleDelegatedCreditsOnDeleteChargesDebtByFunding(t *testing.T) {
	t.Parallel()

	parentExpiry := creditTransferFutureTime(8, 0)
	parent := CreditBalance{
		{Amount: 100, Balance: 100, Reference: "[SUB] parent-sub", ExpiresAt: parentExpiry},
		{Amount: 200, Balance: 200, Reference: "parent-payg", ExpiresAt: parentExpiry},
	}
	child := CreditBalance{
		{Amount: -80, Balance: -80, Reference: debtCarryReference(FundingSourceSubscription)},
		{Amount: -60, Balance: -60, Reference: debtCarryReference(FundingSourcePayg)},
	}

	updatedParent, granted, expiry, err := SettleDelegatedCreditsOnDelete(parent, child, 1, 1, 0, "delete")
	if err != nil {
		t.Fatalf("SettleDelegatedCreditsOnDelete returned error: %v", err)
	}

	if !expiry.IsZero() {
		t.Fatalf("expected zero expiry for debt settlement, got %v", expiry)
	}
	if !floatEquals(granted, -140) {
		t.Fatalf("expected parent credit granted -140, got %.6f", granted)
	}
	if got := CalculateFundingBalance(updatedParent, FundingSourceSubscription); !floatEquals(got, 20) {
		t.Fatalf("expected parent subscription balance 20, got %.6f", got)
	}
	if got := CalculateFundingBalance(updatedParent, FundingSourcePayg); !floatEquals(got, 140) {
		t.Fatalf("expected parent payg balance 140, got %.6f", got)
	}
}

func assertCredit(t *testing.T, credit Credit, expectedAmount float64, expectedExpiry time.Time) {
	t.Helper()
	if !floatEquals(credit.Amount, expectedAmount) {
		t.Fatalf("expected amount %.6f, got %.6f", expectedAmount, credit.Amount)
	}
	if !floatEquals(credit.Balance, expectedAmount) {
		t.Fatalf("expected balance %.6f, got %.6f", expectedAmount, credit.Balance)
	}
	if !credit.ExpiresAt.Equal(expectedExpiry) {
		t.Fatalf("expected expiry %v, got %v", expectedExpiry, credit.ExpiresAt)
	}
}

func floatEquals(a, b float64) bool {
	return math.Abs(a-b) <= 1e-6
}
