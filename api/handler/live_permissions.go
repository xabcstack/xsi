package handler

import (
	"net/http"
	"slices"

	"xsi/conf"
	"xsi/models"
)

// Model changes must pass through XSI's authenticated sideband. These are
// conversation controls only; session.update remains a trusted-server command.
func restrictLiveFrontend(config map[string]interface{}) error {
	client, ok := config["client"].(map[string]interface{})
	if config["client"] != nil && !ok {
		return newWSHTTPError(http.StatusBadRequest, "Invalid Live client configuration")
	}
	if client == nil {
		client = make(map[string]interface{})
		config["client"] = client
	}
	channel, ok := client["data_channel"].(map[string]interface{})
	if client["data_channel"] != nil && !ok {
		return newWSHTTPError(http.StatusBadRequest, "Invalid Live data_channel configuration")
	}
	if channel == nil {
		channel = make(map[string]interface{})
		client["data_channel"] = channel
	}
	allowed := []string{
		"session.close", "session.input_audio.mute", "session.input_audio.unmute",
		"session.instructions.append", "session.thinking.append", "session.commentary.append",
		"response.create", "response.item.create",
	}
	requested, exists := channel["allowed_client_events"]
	if !exists || requested == "all" {
		channel["allowed_client_events"] = allowed
		return nil
	}
	list, ok := requested.([]interface{})
	if !ok {
		return newWSHTTPError(400, "Invalid Live allowed_client_events")
	}
	filtered := make([]string, 0, len(list))
	for _, raw := range list {
		event, ok := raw.(string)
		if !ok {
			return newWSHTTPError(400, "Invalid Live allowed_client_events")
		}
		if slices.Contains(allowed, event) {
			filtered = append(filtered, event)
		}
	}
	channel["allowed_client_events"] = filtered
	return nil
}

// Reuse the admission snapshot. Rotation re-encrypts the account key even
// when the replacement credential has the same suffix as the handshake key.
func (s *wsSession) currentSessionUser() *models.User {
	user, found := getUserByID(s.user.ID, s.proxy)
	if !found || user.PartialKey != s.user.PartialKey || user.EncryptionKey != s.user.EncryptionKey {
		return nil
	}
	return user
}

func (s *wsSession) currentLiveUser() *models.User {
	if user := s.currentSessionUser(); user != nil {
		return user
	}
	// Revoked sessions are inactive. Settlement may still be updating the
	// session's balance, so never copy its handshake snapshot here.
	return &models.User{ID: s.user.ID}
}

func (s *wsSession) liveBackendAllowed(user *models.User, model string, level int) bool {
	if !user.Status || user.Suspended {
		return false
	}
	config := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if _, priced := getEffectivePricing(user.OID).ChatPricing[model]; !priced || s.proxy.getLevelWithConfig(user, model, config) != level {
		return false
	}
	if realtimeSidebandModelAllowed(user, model, model) {
		return true
	}
	if _, denied := user.AllowModels["None"]; denied {
		return false
	}
	for alias := range user.AllowModels {
		if s.proxy.getModelWithConfig(user, alias, config) == model {
			return true
		}
	}
	return false
}
