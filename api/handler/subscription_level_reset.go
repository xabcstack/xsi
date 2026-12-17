package handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/email"
	"xsi/internal/xstring"
	"xsi/models"
)

// systemSubscriptionFulfillmentSource is an internal marker emitted by the
// current payment workers only after a paid subscription has been fulfilled.
// It deliberately is not inferred from PlanType/ReferralOrderRef because those
// fields are also used by manual administration and refund/restore workflows.
const systemSubscriptionFulfillmentSource = "system_subscription"

const subscriptionLevelResetEmailTemplate = "subscriptionLevelReset"

func subscriptionLevelResetEmailScope(event *subscriptionLevelResetEvent) string {
	if event == nil {
		return ""
	}
	// Include the owner namespace in the Redis idempotency scope. Separate YAI
	// tenants can legitimately reuse numeric user IDs and order references.
	return fmt.Sprintf("subscription-level-reset:owner:%d:%s", event.OwnerID, event.EventKey)
}

// subscriptionLevelResetEvent contains immutable scalar snapshots captured by
// the same transaction that clears and re-grants the user's credits. Keeping
// only scalar values here prevents later usage/cache updates from changing the
// audit email's before/after numbers.
type subscriptionLevelResetEvent struct {
	UserID          uint
	OwnerID         uint
	UserName        string
	UserEmail       string
	OrderRef        string
	EventKey        string
	OccurredAt      time.Time
	OldLevel        int
	NewLevel        int
	OldRole         int
	NewRole         int
	OldGear         int
	NewGear         int
	OldFactor       float64
	NewFactor       float64
	OldCreditUsed   float64
	NewCreditUsed   float64
	OldChargeAmount float64
	NewChargeAmount float64
	OldTier         int
	NewTier         int
	BeforeTotal     float64
	BeforeSub       float64
	BeforePayg      float64
	ClearedTotal    float64
	Granted         float64
	AfterTotal      float64
	AfterSub        float64
	AfterPayg       float64
}

// parseSystemSubscriptionFulfillment consumes the internal marker from the
// generic update map. The marker is intentionally strict and root-only: a
// normal owner/admin update must never be able to trigger this destructive
// balance transition accidentally.
func parseSystemSubscriptionFulfillment(updates map[string]interface{}, operator *models.User) (bool, error) {
	var found bool
	for field, raw := range updates {
		if !strings.EqualFold(strings.TrimSpace(field), "FulfillmentSource") {
			continue
		}
		delete(updates, field)
		if found {
			return false, fmt.Errorf("FulfillmentSource provided multiple times")
		}
		found = true
		if field != "FulfillmentSource" {
			return false, fmt.Errorf("FulfillmentSource field name is case-sensitive")
		}
		source, ok := raw.(string)
		if !ok || strings.TrimSpace(source) == "" {
			return false, fmt.Errorf("FulfillmentSource must be %q", systemSubscriptionFulfillmentSource)
		}
		if source != systemSubscriptionFulfillmentSource {
			return false, fmt.Errorf("FulfillmentSource must be %q", systemSubscriptionFulfillmentSource)
		}
	}
	if !found {
		return false, nil
	}
	if operator == nil || !isRoot(operator) {
		return false, fmt.Errorf("FulfillmentSource is restricted to the root payment path")
	}
	return true, nil
}

// parseExplicitSubscriptionLevel reads the exact Level field used by the
// existing update implementation. It accepts the same non-negative integer
// domain as ordinary administrative updates; the stricter system-fulfillment
// path below additionally rejects zero because payment policy levels are
// positive after order-user mapping.
func parseExplicitSubscriptionLevel(updates map[string]interface{}) (int, bool, error) {
	raw, found := updates["Level"]
	if !found {
		for field := range updates {
			if strings.EqualFold(strings.TrimSpace(field), "Level") {
				return 0, false, fmt.Errorf("Level field name is case-sensitive")
			}
		}
		return 0, false, nil
	}

	value, ok := raw.(float64)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 0 {
		return 0, false, fmt.Errorf("Level must be a non-negative integer")
	}
	level := int(value)
	if float64(level) != value {
		return 0, false, fmt.Errorf("Level is outside the supported integer range")
	}
	return level, true, nil
}

// parseExpectedCurrentLevel consumes the current payment worker's optimistic
// concurrency precondition. It remains optional for a bounded compatibility
// window with older payment workers; when present it is enforced against the
// database row lock. The value (including whether it is absent) is included in
// the recharge request hash before removal, so an order retry cannot silently
// switch between legacy and CAS semantics.
func parseExpectedCurrentLevel(updates map[string]interface{}) (int, bool, error) {
	var (
		expected int
		found    bool
	)
	for field, raw := range updates {
		if !strings.EqualFold(strings.TrimSpace(field), "ExpectedCurrentLevel") {
			continue
		}
		delete(updates, field)
		if found {
			return 0, false, fmt.Errorf("ExpectedCurrentLevel provided multiple times")
		}
		found = true
		if field != "ExpectedCurrentLevel" {
			return 0, false, fmt.Errorf("ExpectedCurrentLevel field name is case-sensitive")
		}
		value, ok := raw.(float64)
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) || math.Trunc(value) != value || value < 0 {
			return 0, false, fmt.Errorf("ExpectedCurrentLevel must be a non-negative integer")
		}
		expected = int(value)
		if float64(expected) != value {
			return 0, false, fmt.Errorf("ExpectedCurrentLevel is outside the supported integer range")
		}
	}
	return expected, found, nil
}

// rejectSystemSubscriptionSensitiveUpdates keeps the payment marker from
// being mixed with root-only manual correction operations. In particular,
// CreditUsed can add a synthetic balance after the reset and XCredit can
// restore a bucket, defeating the all-buckets-clear invariant. These fields
// are not emitted by either payment worker.
func rejectSystemSubscriptionSensitiveUpdates(updates map[string]interface{}) error {
	for field := range updates {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "creditused", "chargeamount", "xcredit", "creditbalance":
			return fmt.Errorf("%s cannot be combined with FulfillmentSource", field)
		}
	}
	return nil
}

func newSubscriptionLevelResetEvent(before, after *models.User, orderRef string, occurredAt time.Time) *subscriptionLevelResetEvent {
	if before == nil || after == nil {
		return nil
	}
	if before.Level == after.Level {
		return nil
	}
	if strings.TrimSpace(orderRef) == "" {
		return nil
	}
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	event := &subscriptionLevelResetEvent{
		UserID:          after.ID,
		OwnerID:         after.OID,
		UserName:        after.Name,
		UserEmail:       after.Email,
		OrderRef:        orderRef,
		OccurredAt:      occurredAt,
		OldLevel:        before.Level,
		NewLevel:        after.Level,
		OldRole:         before.Role,
		NewRole:         after.Role,
		OldGear:         before.Gear,
		NewGear:         after.Gear,
		OldFactor:       before.Factor,
		NewFactor:       after.Factor,
		OldCreditUsed:   before.CreditUsed,
		NewCreditUsed:   after.CreditUsed,
		OldChargeAmount: before.ChargeAmount,
		NewChargeAmount: after.ChargeAmount,
		OldTier:         before.Tier,
		NewTier:         after.Tier,
		BeforeTotal:     models.CalculateBalance(before.CreditBalance),
		BeforeSub:       models.CalculateFundingBalance(before.CreditBalance, models.FundingSourceSubscription),
		BeforePayg:      models.CalculateFundingBalance(before.CreditBalance, models.FundingSourcePayg),
		Granted:         after.CreditGranted,
		AfterTotal:      models.CalculateBalance(after.CreditBalance),
		AfterSub:        models.CalculateFundingBalance(after.CreditBalance, models.FundingSourceSubscription),
		AfterPayg:       models.CalculateFundingBalance(after.CreditBalance, models.FundingSourcePayg),
	}
	// The reset keeps debt, so only the positive balance is cleared.
	event.ClearedTotal = event.BeforeTotal - models.CalculateBalance(models.RetainDebtBuckets(before.CreditBalance))
	event.EventKey = fmt.Sprintf("subscription-level-reset:%d:%s", event.UserID, event.OrderRef)
	return event
}

func validSubscriptionLevelResetEvent(event *subscriptionLevelResetEvent, userID uint, orderRef string) bool {
	if event == nil || event.EventKey != fmt.Sprintf("subscription-level-reset:%d:%s", userID, orderRef) ||
		event.UserID != userID || event.OrderRef != orderRef || event.OccurredAt.IsZero() ||
		event.OldLevel == event.NewLevel || event.NewLevel <= 0 || event.Granted <= 0 {
		return false
	}
	for _, amount := range []float64{
		event.OldFactor, event.NewFactor,
		event.OldCreditUsed, event.NewCreditUsed,
		event.OldChargeAmount, event.NewChargeAmount,
		event.BeforeTotal, event.BeforeSub, event.BeforePayg,
		event.ClearedTotal, event.Granted, event.AfterTotal,
		event.AfterSub, event.AfterPayg,
	} {
		if math.IsNaN(amount) || math.IsInf(amount, 0) {
			return false
		}
	}
	return true
}

func (e *subscriptionLevelResetEvent) auditDetails() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf(
		"subscription level reset event=%s order=%s user=%d level=%d->%d balance=%.2f->%.2f cleared=%.2f granted=%.2f",
		e.EventKey, e.OrderRef, e.UserID, e.OldLevel, e.NewLevel,
		e.BeforeTotal, e.AfterTotal, e.ClearedTotal, e.Granted,
	)
}

func formatResetAmount(amount float64) string {
	return fmt.Sprintf("%s%.2f", balanceCurrencySymbol, amount)
}

func sendSubscriptionLevelResetEmail(p *ProxyHandler, event *subscriptionLevelResetEvent) error {
	if event == nil {
		return fmt.Errorf("subscription level reset event is nil")
	}

	ownerEmail := getOwnerNotificationEmail(event.OwnerID)
	to := xstring.EmailStrings(ownerEmail)
	if len(to) == 0 {
		log.Printf("Subscription level reset alert has no owner recipient: event=%s user=%d owner=%d", event.EventKey, event.UserID, event.OwnerID)
		appendEmailEnqueuedLog(10000, "SubscriptionLevelReset missing recipient event=%s user=%d owner=%d", event.EventKey, event.UserID, event.OwnerID)
		return fmt.Errorf("subscription level reset alert has no owner recipient")
	}
	data := email.SubscriptionLevelResetData{
		BaseData: email.BaseData{
			Docs:   conf.XAIDocs,
			Svc:    conf.XAISvc,
			Api:    conf.XAIApi,
			Admin:  conf.XAIAdmin,
			Manage: conf.XAIManage,
			Year:   event.OccurredAt.Year(),
			Title:  "Subscription Level Reset Alert",
		},
		TargetName:          event.UserName,
		TargetEmail:         event.UserEmail,
		TargetID:            event.UserID,
		OrderRef:            event.OrderRef,
		EventKey:            event.EventKey,
		TriggeredAt:         event.OccurredAt.Format(conf.TimeFormat),
		OldLevel:            event.OldLevel,
		NewLevel:            event.NewLevel,
		OldRole:             event.OldRole,
		NewRole:             event.NewRole,
		OldGear:             event.OldGear,
		NewGear:             event.NewGear,
		OldFactor:           fmt.Sprintf("%.6f", event.OldFactor),
		NewFactor:           fmt.Sprintf("%.6f", event.NewFactor),
		OldCreditUsed:       formatResetAmount(event.OldCreditUsed),
		NewCreditUsed:       formatResetAmount(event.NewCreditUsed),
		OldChargeAmount:     formatResetAmount(event.OldChargeAmount),
		NewChargeAmount:     formatResetAmount(event.NewChargeAmount),
		OldTier:             event.OldTier,
		NewTier:             event.NewTier,
		BeforeBalance:       formatResetAmount(event.BeforeTotal),
		BeforeSubscription:  formatResetAmount(event.BeforeSub),
		BeforePayg:          formatResetAmount(event.BeforePayg),
		ClearedBalance:      formatResetAmount(event.ClearedTotal),
		GrantedSubscription: formatResetAmount(event.Granted),
		AfterBalance:        formatResetAmount(event.AfterTotal),
		AfterSubscription:   formatResetAmount(event.AfterSub),
		AfterPayg:           formatResetAmount(event.AfterPayg),
	}

	payload, err := json.Marshal(event)
	if err != nil {
		log.Printf("Failed to hash subscription level reset alert: event=%s user=%d err=%v", event.EventKey, event.UserID, err)
		return err
	}
	// The event is immutable, so a retry does not depend on the user's current
	// balance, Level, or Factor. Build the queue identity from the snapshot and
	// owner namespace; recipient/SMTP settings are looked up for that owner at
	// send time.
	mailUser := &models.User{ID: event.UserID, OID: event.OwnerID}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	deduplicated, err := SendTemplateEmailIdempotent(
		p,
		mailUser,
		to,
		"订阅 Level 变更并重置额度告警",
		subscriptionLevelResetEmailTemplate,
		data,
		subscriptionLevelResetEmailScope(event),
		digest,
		30*24*time.Hour,
	)
	if err != nil {
		// The balance transaction has already committed. The durable outbox worker
		// persists a retry and this error must never roll back a successful payment.
		log.Printf("Failed to enqueue subscription level reset alert: event=%s user=%d order=%s err=%v", event.EventKey, event.UserID, event.OrderRef, err)
		appendEmailEnqueuedLog(10000, "SubscriptionLevelReset enqueue failed event=%s user=%d order=%s err=%v", event.EventKey, event.UserID, event.OrderRef, err)
		return err
	}
	if deduplicated {
		appendEmailEnqueuedLog(10000, "SubscriptionLevelReset deduplicated event=%s user=%d order=%s", event.EventKey, event.UserID, event.OrderRef)
		return nil
	}
	appendEmailEnqueuedLog(10000, "SubscriptionLevelReset event=%s user=%d order=%s to=%s", event.EventKey, event.UserID, event.OrderRef, strings.Join(to, ","))
	return nil
}
