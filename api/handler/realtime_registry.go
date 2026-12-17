package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"xsi/conf"
	"xsi/models"

	"github.com/redis/go-redis/v9"
)

const realtimeCallBindingTTL = 65 * time.Minute

var errRealtimeBindingNotFound = errors.New("realtime call binding not found")

type realtimeCallBinding struct {
	UserID                uint   `json:"user_id"`
	OwnerID               uint   `json:"owner_id"`
	KeyID                 uint   `json:"key_id"`
	Level                 int    `json:"level"`
	CredentialFingerprint string `json:"credential_fingerprint"`
	XModel                string `json:"x_model"`
	YModel                string `json:"y_model"`
	LimitModel            string `json:"limit_model,omitempty"`
	FundingSource         string `json:"funding_source,omitempty"`
	UpstreamCallID        string `json:"upstream_call_id"`
	ExpiresAt             int64  `json:"expires_at"`
}

func newRealtimePublicCallID() (string, error) {
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", fmt.Errorf("generate realtime call ID: %w", err)
	}
	return "rtc_yai_" + hex.EncodeToString(random[:]), nil
}

func realtimeBindingKey(callID string) string { return "realtime_call:" + callID }

func realtimeBindingFingerprint(key *models.Key) string {
	if key == nil {
		return ""
	}
	return key.CredentialFingerprint
}

func saveRealtimeBinding(binding realtimeCallBinding) (string, error) {
	if conf.Redis == nil {
		return "", fmt.Errorf("redis is not initialized")
	}
	payload, err := json.Marshal(binding)
	if err != nil {
		return "", err
	}
	for attempt := 0; attempt < 3; attempt++ {
		callID, err := newRealtimePublicCallID()
		if err != nil {
			return "", err
		}
		created, err := conf.Redis.SetIfAbsent(realtimeBindingKey(callID), payload, realtimeCallBindingTTL)
		if err != nil {
			return "", err
		}
		if created {
			return callID, nil
		}
	}
	return "", fmt.Errorf("failed to reserve realtime call ID")
}

func saveRealtimeBindingWithID(binding realtimeCallBinding, callID string) error {
	if conf.Redis == nil {
		return fmt.Errorf("redis is not initialized")
	}
	if !validRealtimeCallID(callID) {
		return fmt.Errorf("invalid realtime call ID")
	}
	payload, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	created, err := conf.Redis.SetIfAbsent(realtimeBindingKey(callID), payload, realtimeCallBindingTTL)
	if err != nil {
		return err
	}
	if !created {
		return fmt.Errorf("realtime call binding already exists")
	}
	return nil
}

func loadRealtimeBinding(callID string) (realtimeCallBinding, error) {
	var binding realtimeCallBinding
	if !validRealtimeCallID(callID) || len(callID) < len("rtc_yai_") || callID[:len("rtc_yai_")] != "rtc_yai_" {
		return binding, errRealtimeBindingNotFound
	}
	if conf.Redis == nil {
		return binding, fmt.Errorf("redis is not initialized")
	}
	payload, err := conf.Redis.Get(realtimeBindingKey(callID))
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return binding, errRealtimeBindingNotFound
		}
		return binding, err
	}
	if err := json.Unmarshal([]byte(payload), &binding); err != nil {
		return binding, fmt.Errorf("%w: invalid realtime call binding: %v", errRealtimeBindingNotFound, err)
	}
	if binding.UserID == 0 || binding.OwnerID == 0 || binding.KeyID == 0 || binding.Level < 0 ||
		binding.CredentialFingerprint == "" || !validRealtimeCallID(binding.UpstreamCallID) ||
		binding.XModel == "" || binding.YModel == "" || binding.ExpiresAt <= time.Now().Unix() {
		return realtimeCallBinding{}, errRealtimeBindingNotFound
	}
	if binding.FundingSource != "" && binding.FundingSource != string(models.FundingSourceSubscription) &&
		binding.FundingSource != string(models.FundingSourcePayg) {
		return realtimeCallBinding{}, errRealtimeBindingNotFound
	}
	return binding, nil
}

func (p *ProxyHandler) pinnedRealtimeKey(user *models.User, userKey string, binding realtimeCallBinding) *models.Key {
	if p == nil || p.key == nil || user == nil || binding.KeyID == 0 || binding.OwnerID != user.OID {
		return nil
	}
	if len(user.AllowLevels) > 0 {
		if _, allowed := user.AllowLevels[binding.Level]; !allowed {
			return nil
		}
	}
	rr, ready := p.ensureOwnerRoundRobin(user, userKey, binding.Level)
	if !ready || rr == nil {
		return nil
	}
	key, _, found := p.findRoundRobinKeyByID(rr, binding.KeyID)
	if !found || key == nil || !key.Status || key.OID != user.OID || realtimeBindingFingerprint(key) != binding.CredentialFingerprint {
		return nil
	}
	durable, err := p.key.Get(binding.KeyID)
	if err != nil || !durable.Status || durable.OID != user.OID || durable.Level != binding.Level || durable.CredentialFingerprint != binding.CredentialFingerprint {
		return nil
	}
	return key
}

func realtimeSidebandModelAllowed(user *models.User, requested, mapped string) bool {
	if user == nil || len(user.AllowModels) == 0 {
		return true
	}
	if _, denied := user.AllowModels["None"]; denied {
		return false
	}
	for _, candidate := range []string{requested, mapped} {
		if candidate == "" {
			continue
		}
		if _, ok := user.AllowModels[candidate]; ok {
			return true
		}
		for pattern := range user.AllowModels {
			if strings.Contains(pattern, "*") && matchWildcard(pattern, candidate) {
				return true
			}
		}
	}
	return false
}
