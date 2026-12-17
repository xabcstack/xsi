package repo

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	miniredisserver "github.com/alicebob/miniredis/v2/server"

	"xsi/models"
)

func TestDeleteUserArtifactsPurgesUserEvenWhenLimitResetFails(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	defer client.client.Close()
	user := &models.User{ID: 7, PartialKey: "test-partial"}
	if err := client.UpdateUser(user); err != nil {
		t.Fatal(err)
	}
	mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "EVALSHA") || strings.EqualFold(cmd, "EVAL") {
			peer.WriteError("ERR limit reset failed")
			return true
		}
		return false
	})
	if err := client.DeleteUserArtifacts(user); err == nil || !strings.Contains(err.Error(), "limit reset failed") {
		t.Fatalf("expected reset failure, got %v", err)
	}
	if _, err := client.GetUserByID(user.ID); !errors.Is(err, ErrUserNotFound) || mini.Exists("XAI:id:"+user.PartialKey) {
		t.Fatalf("cached account or mapping survived deletion: %v", err)
	}
	mini.SetError("ERR unavailable")
	if _, err := client.GetUserByID(user.ID); err == nil || errors.Is(err, ErrUserNotFound) {
		t.Fatalf("Redis failure treated as a missing account: %v", err)
	}
}

func TestLocalResetLimitsClearsCurrentCountersAndCooldown(t *testing.T) {
	l := NewLocal()
	date := currentLimitDate()
	userID := uint(7)
	model := "gpt-4o"

	keys := []string{
		"RPM:7",
		"RPH:7",
		"RPD:7",
		"TPM:7",
		"TPH:7",
		"TPD:7",
		userDailyRequestCounterKey(userID, date),
		userDailyTokenCounterKey(userID, date),
		"seed_day:" + date + ":7",
		"cooldown:7",
		"RPM:7:gpt-4o",
		"RPH:7:gpt-4o",
		"RPD:7:gpt-4o",
		"TPM:7:gpt-4o",
		"TPH:7:gpt-4o",
		"TPD:7:gpt-4o",
		modelDailyRequestCounterKey(userID, model, date),
		modelDailyTokenCounterKey(userID, model, date),
		"seed_day:" + date + ":7:gpt-4o",
		"cooldown:7:gpt-4o",
	}

	for _, key := range keys {
		l.Set(key, 1, time.Hour)
	}

	l.ResetLimits(userID)
	l.ResetModelLimits(userID, model)

	for _, key := range keys {
		if l.Exists(key) {
			t.Fatalf("expected key %q to be cleared", key)
		}
	}
}

func TestRedisResetLimitsClearsCurrentCountersAndCooldown(t *testing.T) {
	mini := miniredis.RunT(t)
	client := NewRedisClient(mini.Addr(), "", 0)
	date := currentLimitDate()
	user := &models.User{
		ID: 7,
		ModelLimits: models.ModelLimits{
			"gpt-4o": {},
		},
	}

	keys := []string{
		"rpm:7",
		"rph:7",
		"rpd:7",
		"tpm:7",
		"tph:7",
		"tpd:7",
		userDailyRequestCounterKey(user.ID, date),
		userDailyTokenCounterKey(user.ID, date),
		"cooldown:7",
		"rpm:gpt-4o:7",
		"rph:gpt-4o:7",
		"rpd:gpt-4o:7",
		"tpm:gpt-4o:7",
		"tph:gpt-4o:7",
		"tpd:gpt-4o:7",
		modelDailyRequestCounterKey(user.ID, "gpt-4o", date),
		modelDailyTokenCounterKey(user.ID, "gpt-4o", date),
		"cooldown:7:gpt-4o",
	}

	for _, key := range keys {
		if err := client.Set(key, 1, time.Hour); err != nil {
			t.Fatalf("set %q: %v", key, err)
		}
	}

	if err := client.ResetLimits(user); err != nil {
		t.Fatalf("reset limits: %v", err)
	}
	if err := client.ResetModelLimits(user); err != nil {
		t.Fatalf("reset model limits: %v", err)
	}

	for _, key := range keys {
		if mini.Exists("XAI:" + key) {
			t.Fatalf("expected key %q to be cleared", key)
		}
	}
}
