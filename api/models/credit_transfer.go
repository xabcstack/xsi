package models

import (
	"errors"
	"math"
	"sort"
	"time"
)

var (
	ErrInsufficientTransferBalance = errors.New("insufficient transfer balance")
	ErrInvalidTransferScale        = errors.New("invalid transfer scale")
)

const creditTransferEpsilon = 1e-9

// TransferCreditBuckets deducts a positive amount from the source balance in expiry order
// and returns target-side credits that preserve the consumed expiry buckets.
func TransferCreditBuckets(source CreditBalance, sourceAmount float64, targetScale float64, reference string, expiryCap ...time.Time) (CreditBalance, CreditBalance, error) {
	return transferCreditBucketsSelected(source, sourceAmount, targetScale, func(Credit) string {
		return reference
	}, nil, expiryCap...)
}

func TransferCreditBucketsByFunding(source CreditBalance, sourceAmount float64, targetScale float64, reference string, funding FundingSource, expiryCap ...time.Time) (CreditBalance, CreditBalance, error) {
	if funding == FundingSourceAuto {
		return TransferCreditBuckets(source, sourceAmount, targetScale, reference, expiryCap...)
	}
	return transferCreditBucketsSelected(source, sourceAmount, targetScale, func(Credit) string {
		return normalizeFundingReference(reference, funding)
	}, func(credit Credit) bool {
		return CreditMatchesFundingSource(credit, funding)
	}, expiryCap...)
}

// TransferCreditBucketsPreservingFunding deducts a positive amount from the source balance
// in expiry order and keeps the transferred bucket funding source aligned with the source buckets.
func TransferCreditBucketsPreservingFunding(source CreditBalance, sourceAmount float64, targetScale float64, reference string, expiryCap ...time.Time) (CreditBalance, CreditBalance, error) {
	return transferCreditBucketsSelected(source, sourceAmount, targetScale, func(credit Credit) string {
		return normalizeFundingReference(reference, fundingSourceFromReference(credit.Reference))
	}, nil, expiryCap...)
}

func transferCreditBucketsSelected(source CreditBalance, sourceAmount float64, targetScale float64, referenceFor func(Credit) string, match func(Credit) bool, expiryCap ...time.Time) (CreditBalance, CreditBalance, error) {
	if sourceAmount < 0 {
		sourceAmount = -sourceAmount
	}
	if sourceAmount <= creditTransferEpsilon {
		return append(CreditBalance(nil), source...), nil, nil
	}
	if targetScale <= 0 {
		return nil, nil, ErrInvalidTransferScale
	}

	var capExpiry time.Time
	if len(expiryCap) > 0 {
		capExpiry = expiryCap[0]
	}

	transferTime := time.Now()
	remaining := pruneInactiveCreditBuckets(append(CreditBalance(nil), source...), transferTime)
	sortCreditBucketsByExpiry(remaining)

	transferred := make(CreditBalance, 0, len(remaining))
	left := sourceAmount
	for i := 0; i < len(remaining) && left > creditTransferEpsilon; i++ {
		if match != nil && !match(remaining[i]) {
			continue
		}
		if remaining[i].Balance <= creditTransferEpsilon || isExpiredPositiveCreditBucket(remaining[i], transferTime) {
			continue
		}

		take := min(remaining[i].Balance, left)
		remaining[i].Balance -= take
		if math.Abs(remaining[i].Balance) <= creditTransferEpsilon {
			remaining[i].Balance = 0
		}

		left -= take
		if math.Abs(left) <= creditTransferEpsilon {
			left = 0
		}

		expiresAt := remaining[i].ExpiresAt
		if !capExpiry.IsZero() && capExpiry.Before(expiresAt) {
			expiresAt = capExpiry
		}

		targetAmount := take * targetScale
		if math.Abs(targetAmount) <= creditTransferEpsilon {
			continue
		}
		reference := ""
		if referenceFor != nil {
			reference = referenceFor(remaining[i])
		}

		appendTransferredCredit(&transferred, Credit{
			Amount:    targetAmount,
			Balance:   targetAmount,
			Reference: reference,
			GrantedAt: transferTime,
			ExpiresAt: expiresAt,
		})
	}

	if left > creditTransferEpsilon {
		return nil, nil, ErrInsufficientTransferBalance
	}

	remaining = pruneInactiveCreditBuckets(remaining, transferTime)
	sortCreditBucketsByExpiry(remaining)
	return remaining, transferred, nil
}

func AppendCreditBuckets(base CreditBalance, additions CreditBalance) CreditBalance {
	now := time.Now()
	merged := pruneInactiveCreditBuckets(append(CreditBalance(nil), base...), now)
	merged = collapseDebtBuckets(merged, now)
	sortCreditBucketsForStorage(merged)
	for _, credit := range additions {
		switch {
		case credit.Balance > creditTransferEpsilon:
			merged = applyPositiveCredit(merged, credit, now)
		case credit.Balance < -creditTransferEpsilon:
			merged = appendDebtCarry(merged, -credit.Balance, fundingSourceFromReference(credit.Reference), now)
		}
	}
	return pruneInactiveCreditBuckets(merged, now)
}

func CommonCreditExpiry(credits CreditBalance) time.Time {
	var common time.Time
	found := false
	for _, credit := range credits {
		if credit.Balance <= creditTransferEpsilon {
			continue
		}
		if !found {
			common = credit.ExpiresAt
			found = true
			continue
		}
		if !credit.ExpiresAt.Equal(common) {
			return time.Time{}
		}
	}
	if !found {
		return time.Time{}
	}
	return common
}

// LatestActiveCreditExpiry returns the latest finite expiry among positive,
// active credit buckets. A zero return value means either that no active
// positive bucket exists or that at least one active bucket does not expire;
// callers can treat zero as "no finite parent expiry cap".
//
// CreditBalance is normally stored in expiry order, but callers that make
// authorization or delegation decisions must not rely on that storage detail:
// older snapshots and concurrent balance rewrites can legitimately arrive in a
// different order.
func LatestActiveCreditExpiry(credits CreditBalance, now time.Time) time.Time {
	var latest time.Time
	for _, credit := range credits {
		if credit.Balance <= creditTransferEpsilon || isExpiredPositiveCreditBucket(credit, now) {
			continue
		}
		if credit.ExpiresAt.IsZero() {
			return time.Time{}
		}
		if latest.IsZero() || credit.ExpiresAt.After(latest) {
			latest = credit.ExpiresAt
		}
	}
	return latest
}

// SettleDelegatedCreditsOnDelete returns the parent-side settlement result when a delegated user is deleted.
// Positive child balance is returned to the parent by bucket; negative net balance is charged back to the parent rate.
// The API fee is always deducted from the resulting parent balance.
func SettleDelegatedCreditsOnDelete(parent CreditBalance, child CreditBalance, parentRates float64, childRates float64, fee float64, reference string) (CreditBalance, float64, time.Time, error) {
	if parentRates <= 0 || childRates <= 0 {
		return nil, 0, time.Time{}, ErrInvalidTransferScale
	}

	updatedParent := append(CreditBalance(nil), parent...)
	refundGranted := 0.0
	var expiry time.Time

	childPositiveBalance := calculatePositiveBalance(child)
	if childPositiveBalance > creditTransferEpsilon {
		_, transferredCredits, err := TransferCreditBucketsPreservingFunding(child, childPositiveBalance, parentRates/childRates, reference)
		if err != nil {
			return nil, 0, time.Time{}, err
		}
		updatedParent = AppendCreditBuckets(updatedParent, transferredCredits)
		refundGranted += CalculateBalance(transferredCredits)
		expiry = CommonCreditExpiry(transferredCredits)
	}

	for _, funding := range []FundingSource{FundingSourceSubscription, FundingSourcePayg} {
		fundingDebt := calculateFundingDebt(child, funding)
		if fundingDebt <= creditTransferEpsilon {
			continue
		}
		debtCharge := fundingDebt / childRates * parentRates
		updatedParent = UpdateBalanceByFunding(updatedParent, -debtCharge, "Deduction", funding)
		refundGranted -= debtCharge
	}

	if fee > creditTransferEpsilon {
		updatedParent = UpdateBalance(updatedParent, -fee, "Deduction")
		refundGranted -= fee
	}

	return updatedParent, refundGranted, expiry, nil
}

func calculatePositiveBalance(credits CreditBalance) float64 {
	total := 0.0
	now := time.Now()
	for _, credit := range credits {
		if credit.Balance <= creditTransferEpsilon || isExpiredPositiveCreditBucket(credit, now) {
			continue
		}
		total += credit.Balance
	}
	return total
}

func calculateFundingDebt(credits CreditBalance, funding FundingSource) float64 {
	total := 0.0
	for _, credit := range credits {
		if !CreditMatchesFundingSource(credit, funding) || credit.Balance >= -creditTransferEpsilon {
			continue
		}
		total += -credit.Balance
	}
	return total
}

func appendTransferredCredit(credits *CreditBalance, credit Credit) {
	if len(*credits) == 0 {
		*credits = append(*credits, credit)
		return
	}

	last := &(*credits)[len(*credits)-1]
	if last.Reference == credit.Reference && last.ExpiresAt.Equal(credit.ExpiresAt) {
		last.Amount += credit.Amount
		last.Balance += credit.Balance
		return
	}

	*credits = append(*credits, credit)
}

func sortCreditBucketsByExpiry(credits CreditBalance) {
	sort.SliceStable(credits, func(i, j int) bool {
		return credits[i].ExpiresAt.Before(credits[j].ExpiresAt)
	})
}
