package handler

import (
	"time"

	"xsi/conf"
	"xsi/models"
)

func sameSleepCredential(a, b *models.Key) bool {
	if a == nil || b == nil || a.ID != b.ID || a.OID != b.OID {
		return false
	}
	if a.CredentialFingerprint != "" || b.CredentialFingerprint != "" {
		return a.CredentialFingerprint != "" && a.CredentialFingerprint == b.CredentialFingerprint
	}
	return a.Provider == b.Provider && a.SecretKey == b.SecretKey
}

func (p *ProxyHandler) sleepKey(key *models.Key, user *models.User) {
	if key == nil || user == nil || p.closing.Load() || p.keyNoSleepEnabled(key) {
		return
	}
	p.scheduleAutoKeySleep(key, user.OID, time.Now().Add(time.Duration(conf.KeyBack)*time.Minute))
}

func (p *ProxyHandler) scheduleAutoKeySleep(key *models.Key, ownerID uint, until time.Time) {
	if ownerID == 0 || key.OID != ownerID {
		return
	}
	ownerLock := p.getUserLock(ownerID)
	ownerLock.Lock()
	defer ownerLock.Unlock()
	if p.closing.Load() || p.keyNoSleepEnabled(key) {
		return
	}

	p.timersMu.RLock()
	mode := p.local.Get(keySleepModeLocalKey(key.ID))
	p.timersMu.RUnlock()
	if mode != keySleepModeNoneLocal {
		// An active sleep keeps its current deadline.
		return
	}

	MuK.Lock()
	defer MuK.Unlock()
	p.ownerDataMu.Lock()
	var runtimeKey *models.Key
	for _, rr := range p.ownerRoundRobins[ownerID] {
		if rr == nil {
			continue
		}
		if existing, _ := rr.Find(func(candidate *models.Key) bool { return candidate != nil && candidate.ID == key.ID }); existing != nil {
			if rr.Len() > 1 && existing.Status && !existing.NoSleep && sameSleepCredential(key, existing) {
				runtimeKey = existing
				_ = rr.Del(existing)
				p.rebuildOwnerKeyIndexLocked(ownerID)
			}
			break
		}
	}
	p.ownerDataMu.Unlock()
	if runtimeKey == nil {
		return
	}
	p.registerKeySleepTimer(runtimeKey, ownerID, until, keySleepModeAuto)
}
