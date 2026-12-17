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
	session *wsSession

	mu                 sync.Mutex
	baseUsage          Usage
	transcriptionModel string
	inputTokens        float64
	outputTokens       float64
	lastBillingTime    time.Time
	finalUsageSent     bool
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
			ProxyTime:          0,
			ResponseTime:       0,
			Level:              key.Level,
			KeyID:              key.ID,
			StatusCode:         http.StatusOK,
			Stream:             true,
			PromptDetails:      map[string]float64{},
			CompletionDetails:  map[string]float64{},
			CachedDetails:      map[string]float64{},
		},
		lastBillingTime: time.Now(),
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
	rt.mu.Lock()
	rt.inputTokens += float64(len(payload))
	rt.mu.Unlock()
	return wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}, nil
}

func (rt *openAIRealtimeRuntime) onServerMessage(messageType int, payload []byte) (wsRelayOutcome, error) {
	var (
		emittedUsage *Usage
	)

	if messageType == websocket.TextMessage {
		rt.updateTranscriptionModelFromPayload(payload)

		switch gjson.GetBytes(payload, "type").String() {
		case "response.done":
			if usage, ok := rt.extractRealtimeFinalUsage(payload); ok {
				emittedUsage = &usage
			}
		case "conversation.item.input_audio_transcription.completed":
			if usage, ok := rt.extractRealtimeTranscriptionUsage(payload); ok {
				emittedUsage = &usage
			}
		}
	}

	rt.mu.Lock()
	rt.outputTokens += float64(len(payload))

	if emittedUsage != nil {
		emittedUsage.ProxyTime = time.Since(rt.session.proxyStartTime)
		emittedUsage.ResponseTime = time.Since(rt.session.proxyStartTime)
		rt.finalUsageSent = true
	}
	rt.mu.Unlock()

	if emittedUsage != nil {
		rt.session.emitUsage(*emittedUsage)
	}

	return wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}, nil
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

	rt.mu.Lock()
	usage := Usage{
		SecretKey:          rt.baseUsage.SecretKey,
		XModel:             rt.baseUsage.XModel,
		YModel:             rt.baseUsage.YModel,
		LimitModel:         rt.baseUsage.LimitModel,
		FundingSource:      rt.baseUsage.FundingSource,
		TrackBusinessQuota: rt.baseUsage.TrackBusinessQuota,
		User:               rt.baseUsage.User,
		RequestN:           rt.baseUsage.RequestN,
		Level:              rt.baseUsage.Level,
		KeyID:              rt.baseUsage.KeyID,
		StatusCode:         http.StatusOK,
		Stream:             true,
		PromptDetails:      map[string]float64{},
		CompletionDetails:  map[string]float64{},
		CachedDetails:      map[string]float64{},
	}
	inputFallback := rt.inputTokens
	outputFallback := rt.outputTokens
	rt.mu.Unlock()

	applyUsagePayload(&usage, usageMap)
	updateUsageResponseModelFromResponse(body, &usage)
	if usage.Prompt <= 0 {
		usage.Prompt = inputFallback
	}
	if usage.Completion <= 0 {
		usage.Completion = outputFallback
	}

	rt.mu.Lock()
	rt.baseUsage.PromptDetails = cloneUsageFloatMap(usage.PromptDetails)
	rt.baseUsage.CompletionDetails = cloneUsageFloatMap(usage.CompletionDetails)
	rt.baseUsage.CachedDetails = cloneUsageFloatMap(usage.CachedDetails)
	rt.inputTokens = 0
	rt.outputTokens = 0
	rt.lastBillingTime = time.Now()
	rt.mu.Unlock()

	return usage, true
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

	rt.mu.Lock()
	usage := Usage{
		SecretKey:          rt.baseUsage.SecretKey,
		XModel:             rt.baseUsage.XModel,
		YModel:             transcriptionModel,
		ResponseModel:      transcriptionModel,
		LimitModel:         rt.baseUsage.LimitModel,
		FundingSource:      rt.baseUsage.FundingSource,
		TrackBusinessQuota: rt.baseUsage.TrackBusinessQuota,
		User:               rt.baseUsage.User,
		RequestN:           rt.baseUsage.RequestN,
		Level:              rt.baseUsage.Level,
		KeyID:              rt.baseUsage.KeyID,
		StatusCode:         http.StatusOK,
		Stream:             true,
		PromptDetails:      map[string]float64{},
		CompletionDetails:  map[string]float64{},
		CachedDetails:      map[string]float64{},
	}
	rt.mu.Unlock()

	if usageType, _ := usageMap["type"].(string); usageType == "duration" {
		if seconds := getValue(usageMap, "seconds", 0.0); seconds > 0 {
			usage.PromptDetails["duration_seconds"] = seconds
			return usage, true
		}
		return Usage{}, false
	}

	applyUsagePayload(&usage, usageMap)
	return usage, usage.Prompt > 0 || usage.Completion > 0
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
	if rt == nil || rt.session == nil {
		return
	}
	rt.mu.Lock()
	if rt.finalUsageSent {
		rt.mu.Unlock()
		return
	}

	usage := Usage{
		SecretKey:          rt.baseUsage.SecretKey,
		XModel:             rt.baseUsage.XModel,
		YModel:             rt.baseUsage.YModel,
		LimitModel:         rt.baseUsage.LimitModel,
		FundingSource:      rt.baseUsage.FundingSource,
		TrackBusinessQuota: rt.baseUsage.TrackBusinessQuota,
		User:               rt.baseUsage.User,
		RequestN:           rt.baseUsage.RequestN,
		ProxyTime:          time.Since(rt.session.proxyStartTime),
		ResponseTime:       time.Since(rt.session.proxyStartTime),
		Level:              rt.baseUsage.Level,
		KeyID:              rt.baseUsage.KeyID,
		StatusCode:         http.StatusOK,
		Stream:             true,
		Prompt:             rt.inputTokens,
		Completion:         rt.outputTokens,
		PromptDetails:      cloneUsageFloatMap(rt.baseUsage.PromptDetails),
		CompletionDetails:  cloneUsageFloatMap(rt.baseUsage.CompletionDetails),
		CachedDetails:      cloneUsageFloatMap(rt.baseUsage.CachedDetails),
	}
	rt.finalUsageSent = true
	rt.mu.Unlock()

	rt.session.emitUsage(usage)
}
