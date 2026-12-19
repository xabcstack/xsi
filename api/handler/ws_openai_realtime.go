package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

type openAIRealtimeWSAdapter struct{}

const wsPathMapperDashScopeRealtime = 20

var wsDashScopeRealtimeMaxConnDuration = conf.GetEnvDuration("WS_DASHSCOPE_REALTIME_MAX_CONN_DURATION", 120*time.Minute, 5*time.Minute)
var realtimeTranscriptionNeedle = []byte("transcription")
var realtimeTranscriptionModelPaths = [...]string{
	"session.audio.input.transcription.model",
	"session.input_audio_transcription.model",
	"audio.input.transcription.model",
	"input_audio_transcription.model",
}

func (openAIRealtimeWSAdapter) Name() string {
	return "openai-realtime-ws"
}

func (openAIRealtimeWSAdapter) SupportsPath(path string) bool {
	return normalizeRealtimeIngressPath(path) == wsPathRealtime
}

func (openAIRealtimeWSAdapter) RequiresOpenAIProvider() bool {
	return false
}

func (openAIRealtimeWSAdapter) WSProviderProfiles() []wsProviderProfile {
	return []wsProviderProfile{
		{
			Hosts: []string{"api.openai.com"},
		},
		{
			Hosts: []string{
				"dashscope.aliyuncs.com",
				"dashscope-intl.aliyuncs.com",
			},
			PathMapperID:    wsPathMapperDashScopeRealtime,
			MaxConnDuration: wsDashScopeRealtimeMaxConnDuration,
		},
	}
}

type openAIRealtimeRuntime struct {
	session   *wsSession
	baseUsage Usage
	usageSent bool // Set by the upstream reader, checked after the relay stops.

	mu                 sync.Mutex
	transcriptionModel string
}

func (a openAIRealtimeWSAdapter) Handle(ctx context.Context, session *wsSession) error {
	callID, callIDErr := realtimeCallID(session.r)
	if callIDErr != nil {
		return newWSHTTPError(http.StatusBadRequest, callIDErr.Error())
	}
	xModel := getModelFromUrl(session.r)
	requestedModel := xModel
	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(session.user.OID)
	yModel := session.proxy.getModelWithConfig(session.user, xModel, ownerConfig)
	level := session.proxy.getLevelWithConfig(session.user, yModel, ownerConfig)
	var binding realtimeCallBinding
	if callID != "" {
		var err error
		binding, err = loadRealtimeBinding(callID)
		if err != nil {
			status := http.StatusNotFound
			message := "Realtime call not found"
			if !errors.Is(err, errRealtimeBindingNotFound) {
				status = http.StatusServiceUnavailable
				message = "Realtime call lookup is unavailable"
			}
			return newWSHTTPError(status, message)
		}
		if binding.UserID != session.user.ID || binding.OwnerID != session.user.OID {
			return newWSHTTPError(http.StatusNotFound, "Realtime call not found")
		}
		if requestedModel != "" && requestedModel != binding.XModel && requestedModel != binding.YModel {
			return newWSHTTPError(http.StatusConflict, "Realtime call model does not match the call")
		}
		if !realtimeSidebandModelAllowed(session.user, binding.XModel, binding.YModel) {
			return newWSHTTPError(http.StatusForbidden, "Realtime call model is not permitted")
		}
		xModel, yModel, level = binding.XModel, binding.YModel, binding.Level
		// The public alias must never be sent to the provider. The upstream
		// call ID is the only identifier that can attach to its session.
		query := session.r.URL.Query()
		query.Set("call_id", binding.UpstreamCallID)
		session.r.URL.RawQuery = query.Encode()
	}
	limitModel := ""
	if callID != "" {
		limitModel = binding.LimitModel
	}
	quota := session.quota
	if quota == nil {
		quota = newRequestQuotaState(session.user)
	}
	if callID != "" {
		if quota.Profile == quotaProfileSubscriptionWithAddonBypass && binding.FundingSource != "" {
			quota.FundingSource = models.FundingSource(binding.FundingSource)
		}
	}

	// Keep historical behavior: one rate-limit check per realtime websocket connection.
	if callID == "" && quota.businessQuotaEnabled() && userHasAnyRateLimit(session.user) {
		allowed, reason := session.proxy.RateLimit(session.user, quota)
		if !allowed {
			switch reason {
			case "RPM", "RPH", "RPD":
				return newWSHTTPError(http.StatusTooManyRequests,
					fmt.Sprintf("Too many requests, Rate limit %s reached, Limit: %d/%d/%d (RPM/RPH/RPD).", reason, session.user.RPM, session.user.RPH, session.user.RPD))
			default:
				return newWSHTTPError(http.StatusTooManyRequests,
					fmt.Sprintf("Too many requests, Token limit %s reached, Limit: %d/%d/%d (TPM/TPH/TPD).", reason, session.user.TPM, session.user.TPH, session.user.TPD))
			}
		}
	}

	if callID == "" && xModel != "" {
		authorized, status, resolvedLimitModel, err := modelAclWithConfig(session.user, xModel, yModel, session.proxy, quota, ownerConfig)
		if !authorized {
			return newWSHTTPError(status, err.Error())
		}
		limitModel = resolvedLimitModel
	}
	if xModel != "" && yModel != "" && xModel != yModel {
		rewriteRequestModelURL(session.r, yModel)
	}

	var key *models.Key
	if callID != "" {
		key = session.proxy.pinnedRealtimeKey(session.user, session.secretKey, binding)
		if key == nil {
			return newWSHTTPError(http.StatusConflict, "Realtime call key is no longer available")
		}
	} else {
		key, _, _ = session.proxy.getKeyByRoundRobin(session.user, session.secretKey, level, session.requestN, "")
	}
	if key == nil {
		return newWSHTTPError(http.StatusInternalServerError, "No available key")
	}
	keyProvider, err := getProviderURL(key)
	if err != nil {
		return newWSHTTPError(http.StatusInternalServerError, fmt.Sprintf("Invalid key provider URL: %v", err))
	}

	session.proxy.updateUser(session.user)

	if err := session.upgradeClient(); err != nil {
		return err
	}
	if err := session.ensureServerConnection(key); err != nil {
		return err
	}

	runtime := &openAIRealtimeRuntime{
		session: session,
		baseUsage: Usage{
			SecretKey:          session.secretKey,
			XModel:             xModel,
			YModel:             yModel,
			LimitModel:         limitModel,
			FundingSource:      quota.fundingSource(),
			TrackBusinessQuota: quota.shouldTrackBusinessUsage(),
			User:               session.user,
			RequestN:           session.requestN,
			Level:              key.Level,
			KeyID:              key.ID,
			StatusCode:         http.StatusOK,
			Stream:             true,
		},
	}

	return session.runRelay(ctx, wsRelayHooks{
		OnClientMessage: runtime.onClientMessage,
		OnServerMessage: runtime.onServerMessage,
		OnSessionClose:  runtime.onSessionClose,
	}, resolveWSMaxSessionDuration(session.adapter, keyProvider.Hostname()))
}

func (rt *openAIRealtimeRuntime) onClientMessage(messageType int, payload []byte) (wsRelayOutcome, error) {
	if messageType == websocket.TextMessage {
		rt.updateTranscriptionModelFromPayload(payload)
	}
	return wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}, nil
}

func (rt *openAIRealtimeRuntime) onServerMessage(messageType int, payload []byte) (wsRelayOutcome, error) {
	if messageType == websocket.TextMessage {
		rt.updateTranscriptionModelFromPayload(payload)
		var usage Usage
		var ok bool
		switch gjson.GetBytes(payload, "type").String() {
		case "response.done":
			usage, ok = rt.extractRealtimeFinalUsage(payload)
		case "conversation.item.input_audio_transcription.completed":
			usage, ok = rt.extractRealtimeTranscriptionUsage(payload)
		}
		if ok {
			rt.emit(usage)
		}
	}
	return wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}, nil
}

func (rt *openAIRealtimeRuntime) emit(usage Usage) {
	usage.ProxyTime = time.Since(rt.session.proxyStartTime)
	usage.ResponseTime = usage.ProxyTime
	rt.usageSent = true
	rt.session.emitUsage(usage)
}

func (rt *openAIRealtimeRuntime) extractRealtimeFinalUsage(payload []byte) (Usage, bool) {
	var body map[string]interface{}
	if err := json.Unmarshal(payload, &body); err != nil {
		return Usage{}, false
	}

	msgType, _ := body["type"].(string)
	if msgType != "response.done" {
		return Usage{}, false
	}

	response, ok := body["response"].(map[string]interface{})
	if !ok {
		return Usage{}, false
	}
	usageMap, ok := response["usage"].(map[string]interface{})
	if !ok {
		return Usage{}, false
	}

	// Audio payload sizes and control frames are unrelated to token counts.
	// Keep an explicit zero and leave an unreported side at zero as well.
	usage := rt.baseUsage
	applyUsagePayload(&usage, usageMap)
	updateUsageResponseModelFromResponse(body, &usage)
	return usage, usage.inputUsageKnown || usage.outputUsageKnown
}

func (rt *openAIRealtimeRuntime) extractRealtimeTranscriptionUsage(payload []byte) (Usage, bool) {
	var body map[string]interface{}
	if err := json.Unmarshal(payload, &body); err != nil {
		return Usage{}, false
	}

	msgType, _ := body["type"].(string)
	if msgType != "conversation.item.input_audio_transcription.completed" {
		return Usage{}, false
	}

	usageMap, ok := body["usage"].(map[string]interface{})
	if !ok {
		return Usage{}, false
	}

	transcriptionModel := rt.currentTranscriptionModel()
	if strings.TrimSpace(transcriptionModel) == "" {
		return Usage{}, false
	}

	usage := rt.baseUsage
	usage.YModel, usage.ResponseModel = transcriptionModel, transcriptionModel
	if usageMap["type"] == "duration" {
		seconds, ok := usageMap["seconds"].(float64)
		if !ok || seconds <= 0 {
			return Usage{}, false
		}
		usage.PromptDetails = map[string]float64{"duration_seconds": seconds}
		usage.UsageSource = usageSourceUpstream
		return usage, true
	}
	applyUsagePayload(&usage, usageMap)
	return usage, usage.inputUsageKnown || usage.outputUsageKnown
}

func (rt *openAIRealtimeRuntime) updateTranscriptionModelFromPayload(payload []byte) {
	if model := extractRealtimeTranscriptionModel(payload); strings.TrimSpace(model) != "" {
		rt.mu.Lock()
		rt.transcriptionModel = strings.TrimSpace(model)
		rt.mu.Unlock()
	}
}

func (rt *openAIRealtimeRuntime) currentTranscriptionModel() string {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.transcriptionModel
}

func extractRealtimeTranscriptionModel(payload []byte) string {
	if !bytes.Contains(payload, realtimeTranscriptionNeedle) {
		return ""
	}
	for _, path := range realtimeTranscriptionModelPaths {
		if model := strings.TrimSpace(gjson.GetBytes(payload, path).String()); model != "" {
			return model
		}
	}
	return ""
}

func (rt *openAIRealtimeRuntime) onSessionClose() {
	if rt == nil || rt.session == nil || rt.usageSent {
		return
	}
	// Record the request for diagnostics without billing a call or token fee.
	usage := rt.baseUsage
	usage.UsageSource = usageSourceUnavailable
	usage.FallbackReason = "missing_usage"
	rt.emit(usage)
}
