package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"time"

	"xsi/pkg/gjson"
)

// A session has exactly one meter: its primary WS relay or YAI's WebRTC
// observer. User sidebands never meter copies of the same upstream events.
type liveUsageMeter struct {
	session   *wsSession
	base      Usage
	seconds   float64
	date      string
	closed    bool
	responses map[string]struct{}
}

func newLiveUsageMeter(s *wsSession, binding realtimeCallBinding, keyID uint) *liveUsageMeter {
	return &liveUsageMeter{
		session: s,
		base: Usage{
			SecretKey: s.secretKey, User: s.user, RequestN: s.requestN,
			XModel: binding.XModel, YModel: binding.YModel, LimitModel: binding.LimitModel,
			FundingSource: s.quota.fundingSource(), TrackBusinessQuota: s.quota.shouldTrackBusinessUsage(),
			Level: binding.Level, KeyID: keyID, StatusCode: http.StatusOK, Stream: true,
		},
		responses: make(map[string]struct{}),
	}
}

func (m *liveUsageMeter) recordSeconds(seconds float64) error {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return fmt.Errorf("invalid Live duration usage")
	}
	if seconds <= m.seconds || m.closed {
		return nil
	}
	usage := m.base
	stampUsagePeriod(&usage, time.Now())
	usage.Continuation = m.seconds > 0
	usage.continuationDate = m.date
	usage.PromptDetails = map[string]float64{"duration_seconds": seconds - m.seconds}
	if err := m.emit(usage); err != nil {
		return err
	}
	m.seconds = seconds
	m.date = usage.Date
	return nil
}

func (m *liveUsageMeter) observe(kind string, payload []byte) error {
	if m.closed {
		return nil
	}
	if kind == "response.event" {
		// Most backend events are deltas; decode only the terminal ones.
		switch gjson.GetBytes(payload, "event.type").String() {
		case "response.completed", "response.failed", "response.incomplete":
		default:
			return nil
		}
	}
	var event map[string]interface{}
	if err := json.Unmarshal(payload, &event); err != nil {
		return err
	}
	switch kind {
	case "session.usage.updated", "session.closed":
		usage, _ := event["usage"].(map[string]interface{})
		seconds, ok := usage["seconds"].(float64)
		if !ok {
			return fmt.Errorf("Live duration event is missing usage.seconds")
		}
		if err := m.recordSeconds(seconds); err != nil {
			return err
		}
		m.closed = kind == "session.closed"
	case "response.event":
		nested, _ := event["event"].(map[string]interface{})
		if nested["type"] != "response.completed" && nested["type"] != "response.failed" && nested["type"] != "response.incomplete" {
			return nil
		}
		response, _ := nested["response"].(map[string]interface{})
		counts, ok := response["usage"].(map[string]interface{})
		if !ok {
			return nil
		}
		id, _ := response["id"].(string)
		model, _ := response["model"].(string)
		if id == "" || len(id) > 256 || model == "" {
			return fmt.Errorf("Live backend usage is missing response ID or model")
		}
		if _, exists := m.responses[id]; exists {
			return nil
		}
		if len(m.responses) >= 4096 {
			return fmt.Errorf("Live session backend response limit reached")
		}
		usage := m.base
		usage.XModel, usage.YModel, usage.ResponseModel = model, model, model
		usage.LimitModel = ""
		usage.PromptDetails = make(map[string]float64)
		usage.CompletionDetails = make(map[string]float64)
		usage.CachedDetails = make(map[string]float64)
		applyUsagePayload(&usage, counts)
		applyResponseOutputToolUsage(&usage, response, nil)
		applyResponseBillingSpeed(&usage, nested)
		if err := m.emit(usage); err != nil {
			return err
		}
		m.responses[id] = struct{}{}
	}
	return nil
}

func (m *liveUsageMeter) emit(usage Usage) error {
	stampUsagePeriod(&usage, time.Now())
	usage.ProxyTime = time.Since(m.session.proxyStartTime)
	usage.ResponseTime = usage.ProxyTime
	// Backpressure is preferable to pricing voice bytes as text or silently
	// dropping authoritative duration/backend usage when the queue is busy.
	timer := time.NewTimer(wsWriteTimeout)
	defer timer.Stop()
	select {
	case m.session.proxy.usageChan <- usage:
		return nil
	case <-timer.C:
		pricing := getEffectivePricing(usage.User.OID)
		model := resolveTrackedBillingModel(usage.User.OID, usage.XModel, usage.YModel, usage.ResponseModel)
		cost, _, _ := calculateUsageCharge(&usage, model, pricing)
		m.session.proxy.deductUserCreditWithFunding(usage.User, cost, usage.FundingSource, usage.TrackBusinessQuota)
		log.Printf("Live usage queue full; charged authoritative usage directly for user %d", usage.User.ID)
		return fmt.Errorf("Live usage queue unavailable")
	}
}

func (m *liveUsageMeter) finish() {
	if !m.closed {
		log.Printf("Live session disconnected before final usage; retained %.3f seconds for user %d", m.seconds, m.base.User.ID)
	}
}
