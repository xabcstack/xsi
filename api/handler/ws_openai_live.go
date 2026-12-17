package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"xsi/models"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

type openAILiveWSAdapter struct{}

func (openAILiveWSAdapter) Name() string                  { return "openai-live-ws" }
func (openAILiveWSAdapter) SupportsPath(path string) bool { return isLiveSessionPath(path) }
func (openAILiveWSAdapter) RequiresOpenAIProvider() bool  { return false }
func (openAILiveWSAdapter) WSProviderProfiles() []wsProviderProfile {
	return []wsProviderProfile{{Hosts: []string{"api.openai.com"}}, {ProviderType: "openai-live"}}
}

type openAILiveRuntime struct {
	session  *wsSession
	key      *models.Key
	binding  realtimeCallBinding
	attached bool
	meter    *liveUsageMeter
}

func (a openAILiveWSAdapter) Handle(ctx context.Context, s *wsSession) (err error) {
	defer func() {
		if err != nil && s.clientConn != nil {
			_ = s.writeClientMessage(websocket.TextMessage, encodeWSErrorEvent(err.Error()))
			_ = s.writeClientClose(websocket.ClosePolicyViolation, "Live session ended")
		}
	}()
	if s.quota == nil {
		s.quota = newRequestQuotaState(s.user)
	}
	id, err := liveAttachID(s.r)
	if err != nil {
		return err
	}
	rt := &openAILiveRuntime{session: s, attached: id != ""}
	if rt.attached {
		rt.binding, err = loadLiveBinding(id, s.user)
		if err != nil {
			return err
		}
		rt.key = s.proxy.pinnedRealtimeKey(s.user, s.secretKey, rt.binding)
		if rt.key == nil || !liveProviderKey(rt.key) {
			return newWSHTTPError(http.StatusConflict, "Live session key is no longer available")
		}
		if s.quota.Profile == quotaProfileSubscriptionWithAddonBypass {
			s.quota.FundingSource = models.FundingSource(rt.binding.FundingSource)
		}
		if err = s.ensureServerConnection(rt.key); err != nil {
			return err
		}
		if err = s.upgradeClient(); err != nil {
			return err
		}
	} else {
		if err = s.upgradeClient(); err != nil {
			return err
		}
		// Routing cannot happen until the first frame supplies session.model.
		// Bound both its size and arrival time before allocating an upstream.
		s.clientConn.SetReadLimit(realtimeCallBodyLimit)
		_ = s.clientConn.SetReadDeadline(time.Now().Add(30 * time.Second))
		kind, body, readErr := readWSMessage(s.clientConn, realtimeCallBodyLimit)
		if readErr != nil {
			return readErr
		}
		if kind != websocket.TextMessage {
			return newWSHTTPError(400, "Live session.start must be JSON text")
		}
		root, config, parseErr := parseLiveStart(body, false)
		if parseErr != nil {
			return parseErr
		}
		rt.binding, err = s.admitLiveStart(config)
		if err != nil {
			return err
		}
		rt.key, _, _ = s.proxy.getKeyByRoundRobin(s.user, s.secretKey, rt.binding.Level, s.requestN, "")
		if !liveProviderKey(rt.key) || rt.key.Level != rt.binding.Level {
			return newWSHTTPError(503, "No OpenAI Live project key at the configured model level")
		}
		if err = s.ensureServerConnection(rt.key); err != nil {
			return err
		}
		body, err = json.Marshal(root)
		if err != nil {
			return err
		}
		if err = s.writeServerMessage(websocket.TextMessage, body); err != nil {
			return err
		}
		_ = s.clientConn.SetReadDeadline(time.Time{})
		s.clientConn.SetReadLimit(wsMaxMessageBytes)
		rt.meter = newLiveUsageMeter(s, rt.binding, rt.key.ID)
		defer rt.meter.finish()
	}
	return s.runRelay(ctx, wsRelayHooks{
		OnClientMessage: rt.onClientMessage,
		OnServerMessage: rt.onServerMessage,
	}, min(wsMaxConnDuration, time.Hour))
}

func (rt *openAILiveRuntime) onClientMessage(kind int, body []byte) (outcome wsRelayOutcome, err error) {
	defer func() {
		if err != nil && rt.session.clientConn != nil {
			_ = rt.session.writeClientMessage(websocket.TextMessage, encodeWSErrorEvent(err.Error()))
		}
	}()
	if kind != websocket.TextMessage || !gjson.ValidBytes(body) {
		return wsRelayOutcome{}, newWSHTTPError(400, "Live commands must be JSON text")
	}
	switch gjson.GetBytes(body, "type").String() {
	case "session.start":
		return wsRelayOutcome{}, newWSHTTPError(400, "session.start cannot be repeated or sent on a sideband")
	case "session.input_audio.append":
		if rt.attached {
			return wsRelayOutcome{}, newWSHTTPError(400, "Send microphone audio over the primary Live connection")
		}
	case "session.update":
		var root map[string]interface{}
		if json.Unmarshal(body, &root) != nil {
			return wsRelayOutcome{}, newWSHTTPError(400, "Invalid Live session.update")
		}
		config, _ := root["session"].(map[string]interface{})
		if err := rt.session.prepareLiveDelegation(config, rt.key.Level, false); err != nil {
			return wsRelayOutcome{}, err
		}
		var err error
		body, err = json.Marshal(root)
		if err != nil {
			return wsRelayOutcome{}, err
		}
	}
	return wsRelayOutcome{Forward: &wsFrame{MessageType: kind, Payload: body}}, nil
}

func (rt *openAILiveRuntime) onServerMessage(kind int, body []byte) (wsRelayOutcome, error) {
	if kind != websocket.TextMessage {
		return wsRelayOutcome{Forward: &wsFrame{MessageType: kind, Payload: body}}, nil
	}
	event := gjson.GetBytes(body, "type").String()
	if event == "session.started" && !rt.attached {
		var err error
		rt.binding, err = rt.session.bindLiveSession(rt.binding, gjson.GetBytes(body, "session.id").String(), rt.key)
		if err != nil {
			return wsRelayOutcome{}, err
		}
	}
	if rt.meter != nil {
		switch event {
		case "session.usage.updated", "session.closed", "response.event":
			if err := rt.meter.observe(event, body); err != nil {
				return wsRelayOutcome{}, err
			}
		case "session.updated", "session.started":
			// WebRTC data-channel commands bypass the proxy. Inspect resolved
			// configuration as well and close on a disallowed backend change.
			model := gjson.GetBytes(body, "session.delegation.responses.model").String()
			user := rt.session.currentLiveUser()
			if model != "" {
				if !rt.session.liveBackendAllowed(user, model, rt.key.Level) {
					return wsRelayOutcome{}, newWSHTTPError(403, "Live backend model is not permitted on this provider level")
				}
			}
		}
	}
	if event == "session.closed" {
		return wsRelayOutcome{EmitToClient: []wsFrame{{MessageType: kind, Payload: body}, wsCloseFrame(websocket.CloseNormalClosure, "session closed")}}, nil
	}
	return wsRelayOutcome{Forward: &wsFrame{MessageType: kind, Payload: body}}, nil
}

func writeLiveHTTPError(w http.ResponseWriter, err error) {
	status, message := http.StatusBadGateway, "Live upstream unavailable"
	var local *wsHTTPError
	if errors.As(err, &local) {
		status, message = local.StatusCode, local.Message
	}
	http.Error(w, message, status)
}
