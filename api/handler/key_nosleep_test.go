package handler

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/models"
)

func TestSleepKeyHonorsUpdatedNoSleepPolicyForStaleKeyObject(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "nosleep-stale-owner",
		email:         "nosleep-stale-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	key, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, owner.SecretKey)
	if err != nil {
		t.Fatalf("failed to decrypt owner encryption key: %v", err)
	}

	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	staleKey := *key
	key.NoSleep = true
	if err := env.p.key.Update(key); err != nil {
		t.Fatalf("failed to enable NoSleep: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	env.p.sleepKey(&staleKey, owner)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 0 {
		t.Fatalf("expected no sleep timers after NoSleep update, got %d", len(timers))
	}

	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[key.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", key.Level)
	}
	if got := atomic.LoadUint32(&rr.Length); got != 2 {
		t.Fatalf("expected round robin length 2 after stale sleep attempt, got %d", got)
	}
}

func TestLoadKeysForOwnerRestoresSleepingKeyWhenNoSleepEnabled(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "nosleep-restore-owner",
		email:         "nosleep-restore-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	key, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, owner.SecretKey)
	if err != nil {
		t.Fatalf("failed to decrypt owner encryption key: %v", err)
	}

	env.p.LoadKeysForOwner(owner.ID, encryptionKey)
	ownerRR := env.p.ownerRoundRobins[owner.ID]
	rr := ownerRR[key.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d", key.Level)
	}
	runtimeKey, _, found := env.p.findRoundRobinKeyByID(rr, key.ID)
	if !found || runtimeKey == nil {
		t.Fatalf("expected runtime key %d in round robin", key.ID)
	}
	env.p.sleepKey(runtimeKey, owner)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 1 {
		t.Fatalf("expected one sleep timer before NoSleep restore, got %d", len(timers))
	}

	if got := atomic.LoadUint32(&rr.Length); got != 1 {
		t.Fatalf("expected round robin length 1 after sleeping key removal, got %d", got)
	}

	key.NoSleep = true
	if err := env.p.key.Update(key); err != nil {
		t.Fatalf("failed to enable NoSleep: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)

	if timers := env.p.getOwnerKeyTimersSnapshot(owner.ID); len(timers) != 0 {
		t.Fatalf("expected sleep timer to be cancelled after NoSleep enable, got %d", len(timers))
	}

	ownerRR = env.p.ownerRoundRobins[owner.ID]
	rr = ownerRR[key.Level]
	if rr == nil {
		t.Fatalf("expected round robin for level %d after reload", key.Level)
	}
	if got := atomic.LoadUint32(&rr.Length); got != 2 {
		t.Fatalf("expected round robin length 2 after NoSleep restore, got %d", got)
	}
}
