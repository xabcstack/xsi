package handler

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/internal/xload"
	"xsi/models"
)

var stickyBindingTTL = conf.GetEnvDuration("STICKY_BINDING_TTL", 24*time.Hour, time.Minute)

const sparseRoundRobinReloadCooldown = 2 * time.Hour

func stickyBindingUsesRedis() bool {
	return conf.Redis != nil && !conf.SingleMode
}

func legacySessionSeedFromHeaders(r *http.Request) string {
	if r == nil {
		return ""
	}
	if sessionID := strings.TrimSpace(r.Header.Get("session_id")); sessionID != "" {
		return sessionID
	}
	if conversationID := strings.TrimSpace(r.Header.Get("conversation_id")); conversationID != "" {
		return conversationID
	}
	return ""
}

func dashSessionSeedFromHeaders(r *http.Request) string {
	if r == nil {
		return ""
	}
	if sessionID := strings.TrimSpace(r.Header.Get("session-id")); sessionID != "" {
		return sessionID
	}
	if threadID := strings.TrimSpace(r.Header.Get("thread-id")); threadID != "" {
		return threadID
	}
	return ""
}

func explicitSessionSeedFromHeaders(r *http.Request) string {
	if seed := legacySessionSeedFromHeaders(r); seed != "" {
		return seed
	}
	return dashSessionSeedFromHeaders(r)
}

// promptCacheKeySeed returns the prompt_cache_key of a JSON request body.
func promptCacheKeySeed(r *http.Request, body requestBodyFields) string {
	if r == nil || !isJSONRequest(r) {
		return ""
	}
	return body.promptCacheKey
}

func explicitStickySessionHashForRequest(r *http.Request, body requestBodyFields) string {
	if !isSessionAwareStickyPath(r) {
		return ""
	}
	if seed := explicitStickySessionSeedForRequest(r, body); seed != "" {
		return stickySessionHash(seed)
	}
	return ""
}

// explicitStickySessionSeedForRequest only uses session identities the client
// supplied itself: session_id / conversation_id, the body prompt_cache_key, and
// the session-id / thread-id headers.
func explicitStickySessionSeedForRequest(r *http.Request, body requestBodyFields) string {
	if seed := legacySessionSeedFromHeaders(r); seed != "" {
		return seed
	}
	if seed := promptCacheKeySeed(r, body); seed != "" {
		return seed
	}
	return dashSessionSeedFromHeaders(r)
}

func stickyUserLevelHash(user *models.User, level int) string {
	if user == nil || user.OID == 0 || user.ID == 0 || level <= 0 {
		return ""
	}
	return stickySessionHash(fmt.Sprintf("owner:%d:user:%d:level:%d", user.OID, user.ID, level))
}

func (p *ProxyHandler) stickySessionHashForRequest(user *models.User, level int, r *http.Request, body requestBodyFields) string {
	if !isSessionAwareStickyPath(r) {
		return ""
	}

	stickyEnabled, stickyMayBeUsed := p.stickyRoutingStateForLevel(user, level)
	if !stickyMayBeUsed {
		return ""
	}

	requestHash := explicitStickySessionHashForRequest(r, body)
	if !stickyEnabled || requestHash != "" {
		return requestHash
	}
	return stickyUserLevelHash(user, level)
}

func stickySessionHashForWebSocket(r *http.Request) string {
	seed := explicitSessionSeedFromHeaders(r)
	if seed == "" {
		return ""
	}
	return stickySessionHash(seed)
}

func stickySessionHash(seed string) string {
	hash := hashString(seed)
	const hex = "0123456789abcdef"
	var buf [16]byte
	for i := len(buf) - 1; i >= 0; i-- {
		buf[i] = hex[hash&0xf]
		hash >>= 4
	}
	return string(buf[:])
}

func isChatCompletionsPath(path string) bool {
	path = strings.TrimRight(path, "/")
	return path == "/v1/chat/completions" || path == "/chat/completions" || strings.HasSuffix(path, "/v1/chat/completions") || strings.HasSuffix(path, "/chat/completions")
}

func isSessionAwareStickyPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	path := r.URL.Path
	if path == "" {
		return false
	}
	return path == "/v1/responses" || path == "/responses" || isChatCompletionsPath(path) || isClaudeMessagesPath(path) || strings.HasPrefix(path, "/v1/responses/") || strings.HasPrefix(path, "/responses/")
}

func (p *ProxyHandler) stickyEnabledForLevel(user *models.User, level int) bool {
	enabled, _ := p.stickyRoutingStateForLevel(user, level)
	return enabled
}

func (p *ProxyHandler) stickyRoutingStateForLevel(user *models.User, level int) (bool, bool) {
	if p.stickyEnabled {
		return true, true
	}
	if user == nil {
		return false, false
	}
	config := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if config == nil || len(config.StickyLevels) == 0 {
		return false, false
	}
	_, ok := config.StickyLevels[level]
	return ok, true
}

func (p *ProxyHandler) ownerRoundRobinForLevel(ownerID uint, level int) (*xload.RoundRobin[models.Key], bool) {
	p.ownerDataMu.RLock()
	ownerRR, exists := p.ownerRoundRobins[ownerID]
	// LoadKeysForOwner stores an owner map even when no key is selectable;
	// absence therefore means the owner has not been loaded or was invalidated.
	if !exists || ownerRR == nil {
		p.ownerDataMu.RUnlock()
		return nil, false
	}
	rr := ownerRR[level]
	p.ownerDataMu.RUnlock()
	return rr, true
}

func (p *ProxyHandler) ensureOwnerRoundRobin(user *models.User, userKey string, level int) (*xload.RoundRobin[models.Key], bool) {
	if user == nil {
		return nil, false
	}

	if rr, ready := p.ownerRoundRobinForLevel(user.OID, level); ready {
		return rr, true
	}

	encryptionKey, err := xcrypto.Decrypt(user.EncryptionKey, userKey)
	if err != nil {
		return nil, false
	}

	if conf.SingleTenant && user.OID == 1 && GetGlobalEncryptionKey() == "" {
		SetGlobalEncryptionKey(encryptionKey)
	}

	// Multiple requests can discover an invalidated/unloaded owner at once.
	// Coalesce those loads; LoadKeysForOwner still owns the per-owner mutation
	// lock, while this group prevents duplicate DB reads and log lines before
	// the first load publishes its ready (including empty) state.
	p.ownerRoundRobinLoads.Do(strconv.FormatUint(uint64(user.OID), 10), func() (interface{}, error) {
		if _, ready := p.ownerRoundRobinForLevel(user.OID, level); ready {
			return nil, nil
		}
		p.LoadKeysForOwner(user.OID, encryptionKey)
		return nil, nil
	})
	return p.ownerRoundRobinForLevel(user.OID, level)
}

func sparseRoundRobinReloadLocalKey(ownerID uint, level int) string {
	return fmt.Sprintf("SparseRoundRobinReload:%d:%d", ownerID, level)
}

// sparseRoundRobinProbeInterval keeps a single-key pool from formatting and
// incrementing its reload cooldown key on every request. The cooldown still
// decides whether a reload runs.
const sparseRoundRobinProbeInterval = time.Minute

func sparseRoundRobinProbeDue(rr *xload.RoundRobin[models.Key]) bool {
	now := time.Now().UnixNano()
	last := rr.ProbedAt.Load()
	return now-last >= int64(sparseRoundRobinProbeInterval) && rr.ProbedAt.CompareAndSwap(last, now)
}

func (p *ProxyHandler) maybeReloadSparseRoundRobin(user *models.User, userKey string, level int, currentLength uint32) bool {
	if p == nil || p.key == nil || p.local == nil || user == nil || user.OID == 0 || level <= 0 || currentLength > 1 || conf.Redis == nil {
		return false
	}

	localKey := sparseRoundRobinReloadLocalKey(user.OID, level)
	if _, allowed, _ := p.local.TryIncrWithCapAndExpiry(localKey, 1, 1, sparseRoundRobinReloadCooldown); !allowed {
		return false
	}

	keys, err := p.key.GetKeysByOwnerRaw(user.OID)
	if err != nil || len(keys) == 0 {
		return false
	}

	sleepingSet := make(map[uint]struct{})
	p.timersMu.RLock()
	if keyTimers, ok := p.timers["key"]; ok && len(keyTimers) > 0 {
		sleepingSet = make(map[uint]struct{}, len(keyTimers))
		for keyID := range keyTimers {
			sleepingSet[keyID] = struct{}{}
		}
	}
	p.timersMu.RUnlock()

	activeCount := uint32(0)
	for _, key := range keys {
		if key == nil || key.Level != level || !key.Status {
			continue
		}
		if _, sleeping := sleepingSet[key.ID]; sleeping {
			continue
		}
		if !keySelectable(key) {
			continue
		}
		activeCount++
	}
	if activeCount <= currentLength {
		return false
	}

	encryptionKey, err := xcrypto.Decrypt(user.EncryptionKey, userKey)
	if err != nil {
		log.Printf("Failed to reload sparse round-robin for owner %d level %d: decrypt encryption key: %v", user.OID, level, err)
		return false
	}

	p.LoadKeysForOwner(user.OID, encryptionKey)
	reloadedLength := uint32(0)
	p.ownerDataMu.RLock()
	if ownerRR := p.ownerRoundRobins[user.OID]; ownerRR != nil {
		if rr := ownerRR[level]; rr != nil {
			reloadedLength = rr.Len()
		}
	}
	p.ownerDataMu.RUnlock()
	if reloadedLength <= currentLength {
		log.Printf("Sparse round-robin reload for owner %d level %d did not increase length: active keys %d, previous length %d, reloaded length %d", user.OID, level, activeCount, currentLength, reloadedLength)
		return false
	}
	log.Printf("Reloaded sparse round-robin for owner %d level %d: active keys %d, previous length %d, reloaded length %d", user.OID, level, activeCount, currentLength, reloadedLength)
	return true
}

func buildRoundRobinKeyIndex(rr *xload.RoundRobin[models.Key]) map[uint]roundRobinKeyRef {
	if rr == nil {
		return nil
	}

	index := make(map[uint]roundRobinKeyRef, rr.Len())
	rr.Range(func(i, _ int, key *models.Key) {
		if key == nil || key.ID == 0 {
			return
		}
		index[key.ID] = roundRobinKeyRef{
			Key:        key,
			Index:      uint32(i),
			RoundRobin: rr,
		}
	})
	return index
}

func buildOwnerKeyIndex(ownerRR map[int]*xload.RoundRobin[models.Key]) map[int]map[uint]roundRobinKeyRef {
	if len(ownerRR) == 0 {
		return nil
	}

	ownerIndex := make(map[int]map[uint]roundRobinKeyRef, len(ownerRR))
	for level, rr := range ownerRR {
		levelIndex := buildRoundRobinKeyIndex(rr)
		if len(levelIndex) > 0 {
			ownerIndex[level] = levelIndex
		}
	}
	if len(ownerIndex) == 0 {
		return nil
	}
	return ownerIndex
}

func (p *ProxyHandler) rebuildOwnerKeyIndexLocked(ownerID uint) {
	if p == nil || ownerID == 0 {
		return
	}
	if p.ownerKeyIndex == nil {
		p.ownerKeyIndex = make(map[uint]map[int]map[uint]roundRobinKeyRef)
	}

	ownerIndex := buildOwnerKeyIndex(p.ownerRoundRobins[ownerID])
	if len(ownerIndex) == 0 {
		delete(p.ownerKeyIndex, ownerID)
		return
	}
	p.ownerKeyIndex[ownerID] = ownerIndex
}

func (p *ProxyHandler) findRoundRobinKeyByID(rr *xload.RoundRobin[models.Key], keyID uint) (*models.Key, uint32, bool) {
	if rr == nil || keyID == 0 {
		return nil, 0, false
	}

	key, idx := rr.Find(func(candidate *models.Key) bool {
		return candidate != nil && candidate.ID == keyID
	})
	if key == nil || idx < 0 || !keySelectable(key) {
		return nil, 0, false
	}
	return key, uint32(idx), true
}

func (p *ProxyHandler) findOwnerRoundRobinKeyByID(ownerID uint, level int, rr *xload.RoundRobin[models.Key], keyID uint) (*models.Key, uint32, bool) {
	if p == nil || rr == nil || ownerID == 0 || keyID == 0 {
		return nil, 0, false
	}

	p.ownerDataMu.RLock()
	currentRR := p.ownerRoundRobins[ownerID][level]
	if currentRR != rr {
		p.ownerDataMu.RUnlock()
		return nil, 0, false
	}
	var indexedKey *models.Key
	var indexedIndex uint32
	if levelIndex := p.ownerKeyIndex[ownerID][level]; len(levelIndex) > 0 {
		if ref, ok := levelIndex[keyID]; ok && ref.Key != nil && ref.Key.ID == keyID && ref.RoundRobin == rr {
			indexedKey = ref.Key
			indexedIndex = ref.Index
		}
	}
	p.ownerDataMu.RUnlock()
	if indexedKey != nil {
		if !keySelectable(indexedKey) {
			return nil, 0, false
		}
		return indexedKey, indexedIndex, true
	}
	return p.findRoundRobinKeyByID(rr, keyID)
}

func stickyScoreForKey(hash uint64, keyID uint) uint64 {
	value := uint64(keyID)
	for i := 0; i < 8; i++ {
		hash ^= value & 0xff
		hash *= fnv64aPrime
		value >>= 8
	}
	return hash
}

func (p *ProxyHandler) selectDeterministicStickyKey(rr *xload.RoundRobin[models.Key], sessionHash string, excludeKeyID uint) (*models.Key, uint32, bool) {
	if rr == nil || sessionHash == "" {
		return nil, 0, false
	}

	prefix := hashString(sessionHash)
	var (
		bestKey   *models.Key
		bestIndex uint32
		bestScore uint64
	)
	rr.Range(func(idx, length int, candidate *models.Key) {
		if !keySelectable(candidate) || (length > 1 && candidate.ID == excludeKeyID) {
			return
		}
		score := stickyScoreForKey(prefix, candidate.ID)
		if bestKey == nil || score > bestScore || (score == bestScore && candidate.ID < bestKey.ID) {
			bestKey = candidate
			bestIndex = uint32(idx)
			bestScore = score
		}
	})
	return bestKey, bestIndex, bestKey != nil
}

func stickyBindingStorageKey(user *models.User, level int, sessionHash string) string {
	if user == nil || user.OID == 0 || user.ID == 0 || level <= 0 || sessionHash == "" {
		return ""
	}
	return fmt.Sprintf("sticky:key:%d:%d:%d:%s", user.OID, user.ID, level, sessionHash)
}

func parseStickyKeyID(raw string) (uint, bool) {
	parsed, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 64)
	if err != nil || parsed == 0 {
		return 0, false
	}
	return uint(parsed), true
}

func (p *ProxyHandler) localStickyKeyID(bindingKey string) (uint, bool) {
	if bindingKey == "" || p == nil || p.local == nil {
		return 0, false
	}

	keyID := uint(p.local.Get(bindingKey))
	if keyID == 0 {
		return 0, false
	}
	return keyID, true
}

func (p *ProxyHandler) refreshLocalStickyKeyID(bindingKey string, keyID uint) {
	if bindingKey == "" || keyID == 0 || p == nil || p.local == nil {
		return
	}
	p.local.Set(bindingKey, int64(keyID), stickyBindingTTL)
}

func (p *ProxyHandler) getStickyKeyID(user *models.User, level int, sessionHash string) (uint, bool) {
	bindingKey := stickyBindingStorageKey(user, level, sessionHash)
	if bindingKey == "" {
		return 0, false
	}

	if keyID, found := p.localStickyKeyID(bindingKey); found {
		p.refreshLocalStickyKeyID(bindingKey, keyID)
		return keyID, true
	}

	if stickyBindingUsesRedis() {
		raw, err := conf.Redis.Get(bindingKey)
		if err == nil {
			if keyID, found := parseStickyKeyID(raw); found {
				p.refreshLocalStickyKeyID(bindingKey, keyID)
				return keyID, true
			}
		}
	}

	return 0, false
}

func (p *ProxyHandler) setStickyKeyID(user *models.User, level int, sessionHash string, keyID uint) {
	bindingKey := stickyBindingStorageKey(user, level, sessionHash)
	if bindingKey == "" || keyID == 0 {
		return
	}

	if currentKeyID, found := p.localStickyKeyID(bindingKey); found {
		p.refreshLocalStickyKeyID(bindingKey, keyID)
		if currentKeyID == keyID {
			return
		}
		if stickyBindingUsesRedis() {
			_ = conf.Redis.Set(bindingKey, keyID, stickyBindingTTL)
		}
		return
	}

	if stickyBindingUsesRedis() {
		raw, err := conf.Redis.Get(bindingKey)
		if err == nil {
			if currentKeyID, found := parseStickyKeyID(raw); found && currentKeyID == keyID {
				p.refreshLocalStickyKeyID(bindingKey, keyID)
				return
			}
		}
		_ = conf.Redis.Set(bindingKey, keyID, stickyBindingTTL)
	}

	p.refreshLocalStickyKeyID(bindingKey, keyID)
}

func (p *ProxyHandler) deleteStickyKeyID(user *models.User, level int, sessionHash string) {
	bindingKey := stickyBindingStorageKey(user, level, sessionHash)
	if bindingKey == "" {
		return
	}

	if p != nil && p.local != nil {
		p.local.DelKeys(bindingKey)
	}
	if stickyBindingUsesRedis() {
		_ = conf.Redis.Delete(bindingKey)
	}
}

func (p *ProxyHandler) getKeyByRoundRobinWithOptions(user *models.User, userKey string, level int, requestN int64, excludeKeyID uint, preferSticky bool, sessionHash string) (*models.Key, uint32, uint32) {
	rr, ownerReady := p.ensureOwnerRoundRobin(user, userKey, level)
	if !ownerReady {
		return nil, 0, 0
	}

	reloadSparse := func(currentLength uint32) bool {
		if !p.maybeReloadSparseRoundRobin(user, userKey, level, currentLength) {
			return false
		}
		if rr, ownerReady = p.ensureOwnerRoundRobin(user, userKey, level); !ownerReady {
			return false
		}
		return rr != nil
	}

	if rr == nil {
		if !reloadSparse(0) {
			return nil, 0, 0
		}
	}

	length := rr.Len()
	if length <= 1 && sparseRoundRobinProbeDue(rr) {
		if reloadSparse(length) {
			length = rr.Len()
		}
	}
	if length == 0 {
		return nil, 0, 0
	}
	if length == 1 {
		selectedKey, selectedIndex, selectedLength := rr.NextWithPosition()
		if !keySelectable(selectedKey) {
			return nil, 0, 0
		}
		// The sole remaining key still owns the session. Without this the binding
		// keeps pointing at a key that has left the pool, so a later request that
		// finds a multi-key pool again would resolve a stale peer. The exclusion
		// case mirrors the multi-key path: a key this attempt is trying to avoid
		// must never become the persisted binding.
		if preferSticky && sessionHash != "" && user != nil && user.ID != 0 {
			if selectedKey.ID == excludeKeyID {
				p.deleteStickyKeyID(user, level, sessionHash)
			} else {
				p.setStickyKeyID(user, level, sessionHash, selectedKey.ID)
			}
		}
		return selectedKey, selectedIndex, selectedLength
	}

	if preferSticky && sessionHash != "" && user != nil && user.ID != 0 {
		if stickyKeyID, found := p.getStickyKeyID(user, level, sessionHash); found {
			if stickyKeyID == excludeKeyID {
				p.deleteStickyKeyID(user, level, sessionHash)
			} else if stickyKey, stickyIndex, ok := p.findOwnerRoundRobinKeyByID(user.OID, level, rr, stickyKeyID); ok {
				// getStickyKeyID already refreshed this binding.
				return stickyKey, stickyIndex, length
			} else {
				p.deleteStickyKeyID(user, level, sessionHash)
			}
		}

		if stickyKey, stickyIndex, found := p.selectDeterministicStickyKey(rr, sessionHash, excludeKeyID); found {
			p.setStickyKeyID(user, level, sessionHash, stickyKey.ID)
			return stickyKey, stickyIndex, length
		}
	}

	var selectedKey *models.Key
	var selectedIndex, selectedLength uint32
	if excludeKeyID == 0 {
		selectedKey, selectedIndex, selectedLength = rr.NextWithPosition()
	}
	if !keySelectable(selectedKey) {
		// Scan locally on a retry or a disabled first choice. Re-reading the
		// shared cursor could repeatedly return the same excluded key.
		selectedKey, selectedIndex, selectedLength = rr.NextMatching(func(candidate *models.Key, count uint32) bool {
			return keySelectable(candidate) && (count == 1 || candidate.ID != excludeKeyID)
		})
		if selectedKey == nil {
			return nil, 0, 0
		}
	}

	if preferSticky && sessionHash != "" && user != nil && user.ID != 0 {
		p.setStickyKeyID(user, level, sessionHash, selectedKey.ID)
	}
	return selectedKey, selectedIndex, selectedLength
}
