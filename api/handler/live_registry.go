package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"xsi/conf"
	"xsi/models"

	"github.com/redis/go-redis/v9"
)

// Live IDs are opaque and keep their upstream prefix. The separate namespace
// prevents a legacy rtc_yai alias from granting access to a public Live session.
func liveBindingKey(id string) string { return "live_session:" + id }

func saveLiveBinding(binding realtimeCallBinding) error {
	if conf.Redis == nil || !validRealtimeCallID(binding.UpstreamCallID) {
		return fmt.Errorf("Live session registry unavailable or invalid session ID")
	}
	body, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	created, err := conf.Redis.SetIfAbsent(liveBindingKey(binding.UpstreamCallID), body, realtimeCallBindingTTL)
	if err == nil && !created {
		return fmt.Errorf("Live session already registered")
	}
	return err
}

func loadLiveBinding(id string, user *models.User) (realtimeCallBinding, error) {
	var binding realtimeCallBinding
	if !validRealtimeCallID(id) || user == nil {
		return binding, newWSHTTPError(404, "Live session not found")
	}
	if conf.Redis == nil {
		return binding, newWSHTTPError(503, "Live session registry unavailable")
	}
	body, err := conf.Redis.Get(liveBindingKey(id))
	if err != nil && !errors.Is(err, redis.Nil) {
		return binding, newWSHTTPError(503, "Live session registry unavailable")
	}
	if err != nil || json.Unmarshal([]byte(body), &binding) != nil ||
		binding.UpstreamCallID != id || binding.UserID != user.ID || binding.OwnerID != user.OID ||
		binding.KeyID == 0 || binding.CredentialFingerprint == "" || binding.YModel != liveModel ||
		binding.ExpiresAt <= time.Now().Unix() {
		return realtimeCallBinding{}, newWSHTTPError(404, "Live session not found")
	}
	if !realtimeSidebandModelAllowed(user, binding.XModel, binding.YModel) {
		return realtimeCallBinding{}, newWSHTTPError(403, "Live model is not permitted")
	}
	return binding, nil
}

func (s *wsSession) bindLiveSession(binding realtimeCallBinding, id string, key *models.Key) (realtimeCallBinding, error) {
	binding.UpstreamCallID = id
	binding.KeyID = key.ID
	binding.Level = key.Level
	binding.CredentialFingerprint = realtimeBindingFingerprint(key)
	binding.ExpiresAt = time.Now().Add(realtimeCallBindingTTL).Unix()
	return binding, saveLiveBinding(binding)
}
