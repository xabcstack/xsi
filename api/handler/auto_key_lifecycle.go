package handler

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"

	"github.com/redis/go-redis/v9"
)

const (
	keyLifecycleLockStripeCount = 256
	autoKeyDisabledTTL          = 30 * 24 * time.Hour
	autoManagedKeyChangeChannel = "AutoManagedKeyChange"
)

type autoKeyAction uint8

const (
	autoKeyActionNone autoKeyAction = iota
	autoKeyActionDisable
	autoKeyActionDelete
)

type autoKeyManagementResult struct {
	Action               autoKeyAction
	Applied              bool
	ProtectedLastEnabled bool
}

func (a autoKeyAction) String() string {
	switch a {
	case autoKeyActionDisable:
		return "disable"
	case autoKeyActionDelete:
		return "delete"
	default:
		return "ignore"
	}
}

type autoManagedKeyChange struct {
	OwnerID uint          `json:"owner_id"`
	KeyID   uint          `json:"key_id"`
	Action  autoKeyAction `json:"action"`
	Source  string        `json:"source,omitempty"`
}

func (p *ProxyHandler) autoManagedKeySource() string {
	if p == nil {
		return ""
	}
	p.autoKeySourceOnce.Do(func() {
		var source [16]byte
		if _, err := rand.Read(source[:]); err == nil {
			p.autoKeySourceID = fmt.Sprintf("%x", source[:])
			return
		}
		p.autoKeySourceID = fmt.Sprintf("%d-%p", time.Now().UnixNano(), p)
	})
	return p.autoKeySourceID
}

func (p *ProxyHandler) keyLifecycleLock(keyID uint) *sync.Mutex {
	return &p.keyLifecycleLocks[keyID%uint(len(p.keyLifecycleLocks))]
}

func validAutoKeyStatus(statusCode int) bool {
	return statusCode >= 400 && statusCode <= 599
}

// configuredAutoKeyAction gives permanent deletion precedence when an
// operator accidentally configures the same status in both policies.
func configuredAutoKeyAction(statusCode int) autoKeyAction {
	if !validAutoKeyStatus(statusCode) {
		return autoKeyActionNone
	}
	if conf.AutoDeleteKeyStatus != nil && conf.AutoDeleteKeyStatus[statusCode] {
		return autoKeyActionDelete
	}
	if conf.AutoDisableKeyStatus != nil && conf.AutoDisableKeyStatus[statusCode] {
		return autoKeyActionDisable
	}
	return autoKeyActionNone
}

func autoKeyPoliciesEnabled() bool {
	for statusCode, enabled := range conf.AutoDeleteKeyStatus {
		if enabled && validAutoKeyStatus(statusCode) {
			return true
		}
	}
	for statusCode, enabled := range conf.AutoDisableKeyStatus {
		if enabled && validAutoKeyStatus(statusCode) {
			return true
		}
	}
	return false
}

// autoManageKeyForStatus applies an operator-configured key lifecycle action.
// Result.Action reports a policy match even when persistence fails or the last
// enabled key is protected, so callers do not apply a second conflicting key
// health action. Result.Applied tells connection-oriented callers whether the
// key was actually made unavailable and should be detached.
func (p *ProxyHandler) autoManageKeyForStatus(key *models.Key, user *models.User, statusCode int) autoKeyManagementResult {
	action := configuredAutoKeyAction(statusCode)
	if p == nil || key == nil || key.ID == 0 || action == autoKeyActionNone {
		return autoKeyManagementResult{}
	}

	ownerID := key.OID
	if ownerID == 0 && user != nil {
		ownerID = user.OID
		if ownerID == 0 {
			ownerID = user.ID
		}
	}
	if ownerID == 0 {
		log.Printf("auto-%s key %d skipped for status %d: owner is unknown", action, key.ID, statusCode)
		return autoKeyManagementResult{}
	}
	if user != nil {
		userOwnerID := user.OID
		if userOwnerID == 0 {
			userOwnerID = user.ID
		}
		if userOwnerID != 0 && userOwnerID != ownerID {
			log.Printf("auto-%s key %d skipped for status %d: owner mismatch", action, key.ID, statusCode)
			return autoKeyManagementResult{}
		}
	}
	result := autoKeyManagementResult{Action: action}

	// Fixed lock striping bounds memory usage while still serializing lifecycle
	// changes for the same key ID.
	keyLock := p.keyLifecycleLock(key.ID)
	keyLock.Lock()
	defer keyLock.Unlock()
	ownerLock := p.getUserLock(ownerID)
	ownerLock.Lock()
	defer ownerLock.Unlock()

	var (
		changed              bool
		databaseApplied      bool
		credentialReplaced   bool
		protectedLastEnabled bool
		lifecycleLevel       = key.Level
	)
	changeErr := func() error {
		if p.key == nil {
			return fmt.Errorf("key repository is not initialized")
		}
		storedKey, err := p.key.Get(key.ID)
		if err != nil || storedKey == nil {
			if err != nil {
				return err
			}
			return fmt.Errorf("key %d no longer exists", key.ID)
		}
		if storedKey.OID != ownerID {
			return fmt.Errorf("key %d owner changed", key.ID)
		}
		if key.CredentialFingerprint != "" && storedKey.CredentialFingerprint != key.CredentialFingerprint {
			// This status belongs to an in-flight response from a retired provider
			// credential. Never disable/delete the replacement sharing its row ID.
			credentialReplaced = true
			return nil
		}
		lifecycleLevel = storedKey.Level

		var mutation repo.KeyLifecycleMutationResult
		switch action {
		case autoKeyActionDelete:
			mutation, err = p.key.DeleteOwnedCredentialUnlessLastEnabled(
				key.ID, ownerID, storedKey.Level, storedKey.SecretKey, storedKey.Provider, storedKey.Config,
			)
		case autoKeyActionDisable:
			mutation, err = p.key.DisableOwnedCredentialUnlessLastEnabled(
				key.ID, ownerID, storedKey.Level, storedKey.SecretKey, storedKey.Provider, storedKey.Config,
			)
		}
		if err != nil {
			return err
		}
		if mutation == repo.KeyLifecycleMutationProtectedLastEnabled {
			protectedLastEnabled = true
			return nil
		}
		changed = mutation == repo.KeyLifecycleMutationApplied
		if !changed && !(action == autoKeyActionDisable && !storedKey.Status) {
			// The exact credential CAS did not apply: the row no longer represents
			// the response that triggered this action; leave the replacement
			// selectable.
			credentialReplaced = true
			return nil
		}
		// The database transition is the commit boundary.
		databaseApplied = true
		p.isolateAutoManagedKey(ownerID, key.ID)
		// Shared Redis state is cleaned once by the instance that observed the
		// upstream response. Subscribers touch only their own in-memory state.
		return p.cleanupAutoManagedKeySharedState(ownerID, key.ID)
	}()

	if changeErr != nil {
		log.Printf("auto-%s key %d for owner %d after status %d failed: %v", action, key.ID, ownerID, statusCode, changeErr)
		if databaseApplied {
			result.Applied = true
			if action == autoKeyActionDisable && p.autoDisableWasSuperseded(ownerID, key.ID) {
				log.Printf("auto-disable key %d for owner %d after status %d was superseded by a manual re-enable", key.ID, ownerID, statusCode)
				return result
			}
			p.publishAutoManagedKeyChange(ownerID, key.ID, action)
		}
		return result
	}
	if protectedLastEnabled {
		result.ProtectedLastEnabled = true
		log.Printf(
			"auto-%s key %d for owner %d level %d after status %d skipped: last enabled key in level",
			action, key.ID, ownerID, lifecycleLevel, statusCode,
		)
		return result
	}
	if credentialReplaced {
		log.Printf("auto-%s key %d for owner %d after status %d was superseded by a credential replacement or manual re-enable", action, key.ID, ownerID, statusCode)
		return result
	}
	result.Applied = databaseApplied
	if action == autoKeyActionDisable && p.autoDisableWasSuperseded(ownerID, key.ID) {
		log.Printf("auto-disable key %d for owner %d after status %d was superseded by a manual re-enable", key.ID, ownerID, statusCode)
		return result
	}
	// Notification is idempotent convergence work and must also run when the
	// row was already changed by another worker.
	if changed {
		log.Printf("auto-%sd key %d for owner %d after upstream status %d", action, key.ID, ownerID, statusCode)
	} else {
		log.Printf("auto-%s key %d for owner %d after status %d: already applied or absent", action, key.ID, ownerID, statusCode)
	}

	p.publishAutoManagedKeyChange(ownerID, key.ID, action)
	return result
}

// autoDisableWasSuperseded closes the narrow cross-instance window in which
// an administrator re-enables a key after the automatic DB update but before
// its Redis marker/event is finalized.
func (p *ProxyHandler) autoDisableWasSuperseded(ownerID, keyID uint) bool {
	if p == nil || p.key == nil || ownerID == 0 || keyID == 0 {
		return false
	}
	enabled, exists, err := p.key.GetOwnedStatus(keyID, ownerID)
	if err != nil {
		log.Printf("auto-disable key %d: failed to reconcile persisted status: %v", keyID, err)
		return false
	}
	if !exists || !enabled {
		return false
	}
	if conf.Redis != nil {
		if err := conf.Redis.DelKeys(redisKeyDisabled(keyID)); err != nil {
			log.Printf("auto-disable key %d: failed to clear superseded disabled marker: %v", keyID, err)
		}
	}
	return true
}

// isolateAutoManagedKey removes a disabled/deleted key from this process only.
// It is idempotent and is also used by the dedicated cross-instance listener.
func (p *ProxyHandler) isolateAutoManagedKey(ownerID, keyID uint) []*models.Key {
	if p == nil || keyID == 0 {
		return nil
	}

	if p.local != nil {
		p.cancelKeySleepTimer(keyID)
		p.local.DelKeys(
			keyOwnerLocalKey(keyID),
			keyNoSleepLocalKey(keyID),
			keySleepModeLocalKey(keyID),
			keySleepUntilLocalKey(keyID),
			keySleepTokenLocalKey(keyID),
		)
	} else {
		p.cancelAutoManagedKeyTimerWithoutLocal(keyID)
	}

	InvalidateConfigCache(keyID)
	if ownerID != 0 {
		return p.removeKeyFromOwnerRoundRobin(&models.Key{ID: keyID, OID: ownerID})
	}
	return nil
}

func (p *ProxyHandler) cancelAutoManagedKeyTimerWithoutLocal(keyID uint) {
	if p == nil || keyID == 0 {
		return
	}

	var timer *time.Timer
	p.timersMu.Lock()
	if keyTimers, ok := p.timers["key"]; ok {
		if current, exists := keyTimers[keyID]; exists {
			timer = current
			delete(keyTimers, keyID)
			if len(keyTimers) == 0 {
				delete(p.timers, "key")
			}
		}
	}
	if p.sleepingKeys != nil {
		key := p.sleepingKeys[keyID]
		p.unindexSleepingKeyLocked(keyID, key)
		delete(p.sleepingKeys, keyID)
	}
	p.timersMu.Unlock()

	if timer != nil {
		timer.Stop()
	}
}

// cleanupAutoManagedKeySharedState refreshes the shared lifecycle markers of an
// automatically disabled or deleted key.
func (p *ProxyHandler) cleanupAutoManagedKeySharedState(ownerID, keyID uint) error {
	if keyID == 0 || conf.Redis == nil {
		return nil
	}

	if err := conf.Redis.Set(redisKeyDisabled(keyID), 1, autoKeyDisabledTTL); err != nil {
		log.Printf("auto-manage key %d: failed to set disabled marker: %v", keyID, err)
		return err
	}

	markerKeys := []string{
		redisKeyManualSleep(keyID),
		redisKeySleepWake(keyID),
	}
	if ownerID != 0 {
		markerKeys = append(markerKeys, fmt.Sprintf("keys:%d", ownerID))
	}
	if err := conf.Redis.DelKeys(markerKeys...); err != nil {
		log.Printf("auto-manage key %d: failed to clear Redis markers: %v", keyID, err)
		return err
	}
	return nil
}

func (p *ProxyHandler) publishAutoManagedKeyChange(ownerID, keyID uint, action autoKeyAction) {
	if ownerID == 0 || keyID == 0 || action == autoKeyActionNone || conf.SingleMode || conf.Redis == nil {
		return
	}

	payload, err := json.Marshal(autoManagedKeyChange{
		OwnerID: ownerID,
		KeyID:   keyID,
		Action:  action,
		Source:  p.autoManagedKeySource(),
	})
	if err != nil {
		log.Printf("auto-manage key %d: failed to encode change event: %v", keyID, err)
		return
	}
	if err := conf.Redis.Publish(autoManagedKeyChangeChannel, string(payload)); err != nil {
		log.Printf("auto-manage key %d: failed to publish change event: %v", keyID, err)
	}
}

// subscribeAutoManagedKeyChange is started only when at least one valid policy
// is enabled. Its protocol is intentionally separate from the legacy KeyChange
// payload so rolling upgrades cannot misinterpret an ID-only event.
func (p *ProxyHandler) subscribeAutoManagedKeyChange() {
	if p == nil || conf.SingleMode || conf.Redis == nil || !autoKeyPoliciesEnabled() {
		return
	}

	p.startRedisSubscription(
		"auto-manage key",
		func() *redis.PubSub { return conf.Redis.Subscribe(autoManagedKeyChangeChannel) },
		func(msg *redis.Message) {
			var change autoManagedKeyChange
			if err := json.Unmarshal([]byte(msg.Payload), &change); err != nil {
				log.Printf("auto-manage key: invalid change event: %v", err)
				return
			}
			if change.OwnerID == 0 || change.KeyID == 0 ||
				(change.Action != autoKeyActionDisable && change.Action != autoKeyActionDelete) {
				return
			}
			if change.Source != "" && change.Source == p.autoManagedKeySource() {
				return
			}

			keyLock := p.keyLifecycleLock(change.KeyID)
			keyLock.Lock()
			ownerLock := p.getUserLock(change.OwnerID)
			ownerLock.Lock()
			// A delayed disable event must not undo a later manual re-enable. The
			// disabled marker is the cross-instance ordering guard for that race.
			if change.Action == autoKeyActionDisable && !keyDisabledMarkerExists(change.KeyID) {
				ownerLock.Unlock()
				keyLock.Unlock()
				return
			}
			p.isolateAutoManagedKey(change.OwnerID, change.KeyID)
			ownerLock.Unlock()
			keyLock.Unlock()
		},
	)
}
