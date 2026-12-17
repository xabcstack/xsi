package handler

import (
	"log"
	"sync"

	"xsi/conf"
)

var (
	// A user is flagged once per day when estimated charges reach both an
	// absolute amount (in the user's credit units) and a share of the day.
	usageEstimateAlertCredit = conf.GetEnvFloat64("USAGE_ESTIMATE_ALERT_CREDIT", 100)
	usageEstimateAlertShare  = conf.GetEnvFloat64("USAGE_ESTIMATE_ALERT_SHARE", 0.3)
)

type estimateAlertState struct {
	mu        sync.Mutex
	date      string
	estimated float64
	alerted   bool
}

// noteEstimatedUsage surfaces a day dominated by estimated charges, such as an
// upstream that stopped reporting usage or a client that keeps cutting streams,
// as one log line per user per day instead of a later refund request.
func (p *ProxyHandler) noteEstimatedUsage(usage *Usage, creditUsed, dailyCredit float64) {
	if p == nil || usage == nil || usage.User == nil || usage.UsageSource != usageSourceEstimated || creditUsed <= 0 {
		return
	}
	value, _ := p.estimateAlerts.LoadOrStore(usage.User.ID, &estimateAlertState{})
	state := value.(*estimateAlertState)
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.date != usage.Date {
		state.date, state.estimated, state.alerted = usage.Date, 0, false
	}
	state.estimated += creditUsed
	if state.alerted || state.estimated < usageEstimateAlertCredit || dailyCredit <= 0 {
		return
	}
	share := state.estimated / dailyCredit
	if share < usageEstimateAlertShare {
		return
	}
	state.alerted = true
	log.Printf("UsageEstimateAlert: user %d (%s) estimated %.2f of %.2f credits on %s (%.0f%%); latest model %s reason %s kind %s",
		usage.User.ID, usage.User.Name, state.estimated, dailyCredit, usage.Date, share*100,
		usage.YModel, usageFallbackReasonForLog(usage), requestKindForLog(usage))
}
