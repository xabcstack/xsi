package handler

import (
	"context"
	"net/http"

	"xsi/conf"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

// deepSeekTTSWSAdapter relays DeepSeek's streaming speech synthesis
// (/v1/tools/tts as a WebSocket): text frames go up, audio frames come down.
// A session is billed by the characters sent, like the HTTP endpoint.
type deepSeekTTSWSAdapter struct{}

func (deepSeekTTSWSAdapter) Name() string                  { return "deepseek-tts-ws" }
func (deepSeekTTSWSAdapter) SupportsPath(path string) bool { return deepSeekTool(path) == "tts" }
func (deepSeekTTSWSAdapter) RequiresOpenAIProvider() bool  { return false }
func (deepSeekTTSWSAdapter) WSProviderProfiles() []wsProviderProfile {
	return []wsProviderProfile{{Hosts: []string{deepSeekHost}}}
}

func (deepSeekTTSWSAdapter) Handle(ctx context.Context, s *wsSession) error {
	if s.quota == nil {
		s.quota = newRequestQuotaState(s.user)
	}
	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(s.user.OID)
	// The path names the tool and its tariff; no model mapping applies.
	model := getModelFromUrl(s.r)
	authorized, status, limitModel, err := modelAclWithConfig(s.user, model, model, s.proxy, s.quota, ownerConfig)
	if !authorized {
		return newWSHTTPError(status, err.Error())
	}
	key, _, _ := s.proxy.getKeyByRoundRobin(s.user, s.secretKey, s.proxy.getLevelWithConfig(s.user, model, ownerConfig), s.requestN, "")
	if key == nil {
		return newWSHTTPError(http.StatusInternalServerError, "No available key")
	}
	s.proxy.updateUser(s.user)

	// Dial first: a refused upstream handshake is still an HTTP error here.
	if err := s.ensureServerConnection(key); err != nil {
		return err
	}
	if err := s.upgradeClient(); err != nil {
		return err
	}

	// Each hook runs on its own reader goroutine and owns one variable; both
	// are read after the relay has ended.
	var chars float64
	failed := false
	err = s.runRelay(ctx, wsRelayHooks{
		OnClientMessage: func(kind int, payload []byte) (wsRelayOutcome, error) {
			if kind == websocket.TextMessage {
				chars += ttsChars(gjson.GetBytes(payload, "text").String())
			}
			return wsRelayOutcome{Forward: &wsFrame{MessageType: kind, Payload: payload}}, nil
		},
		OnServerMessage: func(kind int, payload []byte) (wsRelayOutcome, error) {
			frame := wsFrame{MessageType: kind, Payload: payload}
			if kind == websocket.TextMessage {
				if finish := gjson.GetManyBytes(payload, "event", "code"); finish[0].String() == "finish" {
					failed = finish[1].String() != "success"
					return wsRelayOutcome{EmitToClient: []wsFrame{frame, wsCloseFrame(websocket.CloseNormalClosure, "session closed")}}, nil
				}
			}
			return wsRelayOutcome{Forward: &frame}, nil
		},
	}, 0)

	if chars > 0 && !failed {
		s.emitUsage(Usage{
			SecretKey:          s.secretKey,
			XModel:             model,
			YModel:             model,
			LimitModel:         limitModel,
			FundingSource:      s.quota.fundingSource(),
			TrackBusinessQuota: s.quota.shouldTrackBusinessUsage(),
			User:               s.user,
			RequestN:           s.requestN,
			Level:              key.Level,
			KeyID:              key.ID,
			StatusCode:         http.StatusOK,
			Stream:             true,
			Prompt:             chars,
			PromptDetails:      map[string]float64{},
			CompletionDetails:  map[string]float64{},
			CachedDetails:      map[string]float64{},
		})
	}
	return err
}
