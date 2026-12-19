package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"xsi/conf"
	"xsi/models"
)

const liveSessionsPath = "/v1/live/sessions"

// liveModel is the only public model a Live session can map to; its
// AudioPricing entry in pricing.json must use the same name.
const liveModel = "gpt-live-1.2"

func isLiveSessionPath(path string) bool {
	if !strings.Contains(path, "/live/sessions") {
		return false
	}
	path = normalizeRealtimeIngressPath(path)
	return path == liveSessionsPath || strings.HasPrefix(path, liveSessionsPath+"/")
}

func liveAttachID(r *http.Request) (string, error) {
	if r.URL.RawQuery != "" {
		return "", newWSHTTPError(http.StatusBadRequest, "Live sessions do not accept query parameters; put the model in session.start")
	}
	path := normalizeRealtimeIngressPath(r.URL.Path)
	if path == liveSessionsPath {
		return "", nil
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, liveSessionsPath+"/"), "/attach")
	if path != liveSessionsPath+"/"+id+"/attach" || !validRealtimeCallID(id) {
		return "", newWSHTTPError(http.StatusNotFound, "Unknown Live endpoint")
	}
	return id, nil
}

// Retain unknown configuration fields so the gateway does not lose audio,
// instructions, tools, or future compatible additions while mapping models.
func parseLiveStart(body []byte, webrtc bool) (map[string]interface{}, map[string]interface{}, error) {
	var root map[string]interface{}
	if len(body) > realtimeCallBodyLimit || json.Unmarshal(body, &root) != nil {
		return nil, nil, newWSHTTPError(http.StatusBadRequest, "Invalid Live JSON body")
	}
	session, ok := root["session"].(map[string]interface{})
	model, _ := session["model"].(string)
	if !ok || strings.TrimSpace(model) == "" || len(model) > 256 {
		return nil, nil, newWSHTTPError(http.StatusBadRequest, "Live requires session.model")
	}
	if webrtc {
		transport, _ := root["transport"].(map[string]interface{})
		sdp, _ := transport["sdp"].(string)
		if transport["type"] != "webrtc" || strings.TrimSpace(sdp) == "" {
			return nil, nil, newWSHTTPError(http.StatusBadRequest, "Live requires transport.type=webrtc and transport.sdp")
		}
	} else if root["type"] != "session.start" {
		return nil, nil, newWSHTTPError(http.StatusBadRequest, "The first Live message must be session.start")
	}
	return root, session, nil
}

func (s *wsSession) admitLiveStart(config map[string]interface{}) (realtimeCallBinding, error) {
	user := s.currentLiveUser()
	quota := s.quota
	if quota == nil {
		quota = newRequestQuotaState(s.user)
		s.quota = quota
	}
	if status, err := userFilter(user, liveSessionsPath, http.MethodPost, isWebSocketRequest(s.r), s.proxy, quota); err != nil {
		return realtimeCallBinding{}, newWSHTTPError(status, err.Error())
	}
	// HTTP requests already pass the outer request rate limiter. A primary
	// WebSocket is admitted only now, when its first frame supplies the model.
	if isWebSocketRequest(s.r) && quota.businessQuotaEnabled() && userHasAnyRateLimit(user) {
		if allowed, reason := s.proxy.RateLimit(user, quota); !allowed {
			return realtimeCallBinding{}, newWSHTTPError(http.StatusTooManyRequests, "Live rate limit reached: "+reason)
		}
	}
	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	xModel, _ := config["model"].(string)
	yModel := s.proxy.getModelWithConfig(user, xModel, ownerConfig)
	if yModel != liveModel {
		return realtimeCallBinding{}, newWSHTTPError(http.StatusBadRequest, "Public Live sessions require "+liveModel)
	}
	pricing := getEffectivePricing(user.OID)
	if audio, ok := pricing.AudioPricing[yModel]; !ok || audio.Unit != "per_minute" {
		return realtimeCallBinding{}, newWSHTTPError(http.StatusBadRequest, "Configure "+liveModel+" in AudioPricing with Unit=per_minute")
	}
	if _, ambiguous := pricing.ChatPricing[yModel]; ambiguous {
		return realtimeCallBinding{}, newWSHTTPError(http.StatusBadRequest, "Remove "+liveModel+" from ChatPricing; Live voice uses AudioPricing")
	}
	allowed, status, limit, err := modelAclWithConfig(user, xModel, yModel, s.proxy, quota, ownerConfig)
	if !allowed {
		return realtimeCallBinding{}, newWSHTTPError(status, err.Error())
	}
	level := s.proxy.getLevelWithConfig(user, yModel, ownerConfig)
	if err := s.prepareLiveDelegation(config, level, true); err != nil {
		return realtimeCallBinding{}, err
	}
	config["model"] = yModel
	return realtimeCallBinding{
		UserID: s.user.ID, OwnerID: s.user.OID, XModel: xModel, YModel: yModel,
		Level: level, LimitModel: limit, FundingSource: string(quota.fundingSource()),
	}, nil
}

func (s *wsSession) prepareLiveDelegation(config map[string]interface{}, level int, initial bool) error {
	raw, exists := config["delegation"]
	if !exists || raw == nil {
		return nil // Omitted/null delegation uses the application's own backend.
	}
	delegation, ok := raw.(map[string]interface{})
	if !ok {
		return newWSHTTPError(http.StatusBadRequest, "Invalid session.delegation")
	}
	kind, _ := delegation["type"].(string)
	if initial && kind != "client" && kind != "responses" {
		return newWSHTTPError(http.StatusBadRequest, "Live delegation.type must be client or responses")
	}
	responses, _ := delegation["responses"].(map[string]interface{})
	model, _ := responses["model"].(string)
	if model == "" {
		if initial && kind == "responses" {
			return newWSHTTPError(http.StatusBadRequest, "Responses delegation requires a backend model")
		}
		return nil
	}
	user := s.currentLiveUser()
	if !user.Status || user.Suspended {
		return newWSHTTPError(http.StatusForbidden, "Live account is no longer active")
	}
	if len(model) > 256 {
		return newWSHTTPError(http.StatusBadRequest, "Invalid Live backend model")
	}
	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	mapped := s.proxy.getModelWithConfig(user, model, ownerConfig)
	quota := *s.quota
	allowed, status, _, err := modelAclWithConfig(user, model, mapped, s.proxy, &quota, ownerConfig)
	if !allowed {
		return newWSHTTPError(status, err.Error())
	}
	if s.proxy.getLevelWithConfig(user, mapped, ownerConfig) != level {
		return newWSHTTPError(http.StatusBadRequest, "Live and its delegated backend must use the same provider level; use client delegation for separate routing")
	}
	if _, priced := getEffectivePricing(user.OID).ChatPricing[mapped]; !priced {
		return newWSHTTPError(http.StatusBadRequest, fmt.Sprintf("Configure ChatPricing for Live backend model %q first", mapped))
	}
	if initial {
		*s.quota = quota
	} else if quota.fundingSource() != s.quota.fundingSource() {
		return newWSHTTPError(http.StatusPaymentRequired, "Create a new Live session to change the funding source")
	}
	responses["model"] = mapped
	return nil
}

// Only an OpenAI project key (or an explicitly marked compatible provider)
// supports the public API.
func liveProviderKey(key *models.Key) bool {
	if key == nil {
		return false
	}
	provider, err := getProviderURL(key)
	return err == nil && (strings.EqualFold(provider.Hostname(), "api.openai.com") || providerTypeOfKey(key) == "openai-live")
}
