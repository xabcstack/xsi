package handler

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/pkg/gjson"
)

var (
	// sessionUsageTTL bounds how stale a prior may be. Codex resends a dropped
	// turn within seconds; a session idle for longer has likely lost its cache.
	sessionUsageTTL   = conf.GetEnvDuration("SESSION_USAGE_TTL", 30*time.Minute, time.Minute)
	sessionUsageLimit = conf.GetEnvInt("SESSION_USAGE_LIMIT", 100000, 1000)
)

// sessionUsagePrior is the latest authoritative usage of one session. It never
// stores prompts, only counts. Input is the whole prompt the provider processed
// and Cached the part served from or written to its cache.
type sessionUsagePrior struct {
	Input  float64
	Cached float64
	Output float64
	Model  string
	At     time.Time
	// StartedAt is when the request that produced this prior was admitted.
	StartedAt time.Time
	// ResetAt marks a compaction. Usage of requests that started earlier
	// describes the pre-compaction context and must not become the prior.
	ResetAt time.Time
}

// sessionUsageStore is a bounded, process-local, best-effort cache. A miss
// only means an estimate falls back to the request text.
type sessionUsageStore struct {
	mu      sync.Mutex
	entries map[string]sessionUsagePrior
	ttl     time.Duration
	limit   int
}

func newSessionUsageStore(ttl time.Duration, limit int) *sessionUsageStore {
	return &sessionUsageStore{entries: make(map[string]sessionUsagePrior), ttl: ttl, limit: limit}
}

func (s *sessionUsageStore) lookup(key, model string, now time.Time) *sessionUsagePrior {
	if s == nil || key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prior, ok := s.entries[key]
	if !ok {
		return nil
	}
	if now.Sub(prior.At) > s.ttl {
		delete(s.entries, key)
		return nil
	}
	if prior.Input <= 0 {
		return nil // reset marker
	}
	// Prompt caches are per model; a model switch also triggers compaction.
	if model != "" && prior.Model != "" && prior.Model != model {
		return nil
	}
	return &prior
}

// record keeps the newest authoritative usage of a session, unless the request
// that produced it started before the session's last compaction.
func (s *sessionUsageStore) record(key string, prior sessionUsagePrior, startedAt time.Time) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.entries[key]
	if exists && !existing.ResetAt.IsZero() {
		if startedAt.Before(existing.ResetAt) {
			return
		}
		prior.ResetAt = existing.ResetAt
	}
	if !exists && len(s.entries) >= s.limit {
		s.evictLocked(prior.At)
	}
	prior.StartedAt = startedAt
	s.entries[key] = prior
}

// reset drops a session's prior when its context is compacted, at the time
// the compaction request arrives rather than when its usage is accounted.
func (s *sessionUsageStore) reset(key string, at time.Time) {
	if s == nil || key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, exists := s.entries[key]
	if exists {
		if existing.ResetAt.After(at) {
			return // a later compaction already applies
		}
		if existing.Input > 0 && existing.StartedAt.After(at) {
			// The prior already describes the compacted context (accounting of
			// the compaction itself arrived late); keep it, block older usage.
			existing.ResetAt = at
			s.entries[key] = existing
			return
		}
	}
	if !exists && len(s.entries) >= s.limit {
		s.evictLocked(at)
	}
	s.entries[key] = sessionUsagePrior{At: at, ResetAt: at}
}

// evictLocked drops expired entries, then arbitrary ones (map order is random)
// until a tenth of the capacity is free, so inserts stay amortized O(1).
func (s *sessionUsageStore) evictLocked(now time.Time) {
	for key, prior := range s.entries {
		if now.Sub(prior.At) > s.ttl {
			delete(s.entries, key)
		}
	}
	target := s.limit - s.limit/10
	for key := range s.entries {
		if len(s.entries) < target {
			return
		}
		delete(s.entries, key)
	}
}

// sessionUsageKey scopes priors to one user and one session hash, so another
// tenant's session id can never influence an estimate.
func sessionUsageKey(userID uint, sessionHash string) string {
	if userID == 0 || sessionHash == "" {
		return ""
	}
	return fmt.Sprintf("%d:%s", userID, sessionHash)
}

// rememberSessionUsage keeps the latest authoritative usage per session. A
// compaction resets the context, so its usage is never a valid prior.
func (p *ProxyHandler) rememberSessionUsage(usage *Usage) {
	if p == nil || usage == nil || usage.sessionKey == "" {
		return
	}
	if usage.compaction {
		p.sessionUsage.reset(usage.sessionKey, usage.startedAt)
		return
	}
	if usage.UsageSource != usageSourceUpstream || !usage.inputUsageKnown {
		return
	}
	if usage.StatusCode != 200 && !usage.BillableUsage {
		return
	}
	// Normalize first: an Anthropic prompt served entirely from cache reports
	// input_tokens 0 beside its cache reads.
	input, cached := sessionContextTokens(usage)
	if input <= 0 {
		return
	}
	p.sessionUsage.record(usage.sessionKey, sessionUsagePrior{
		Input:  input,
		Cached: cached,
		Output: usage.Completion,
		Model:  usage.YModel,
		At:     time.Now(),
	}, usage.startedAt)
}

// sessionContextTokens returns the whole prompt a provider processed and the
// part it served from or wrote to its cache (both are cached for the next
// request). OpenAI-style usage counts cached tokens inside the input;
// Anthropic reports cache reads and writes beside input_tokens.
func sessionContextTokens(usage *Usage) (input, cached float64) {
	input = usage.Prompt
	if included := usage.PromptDetails["cached_tokens"] + usage.PromptDetails["cache_write_tokens"]; included > 0 {
		return input, min(included, input)
	}
	if included := usage.CachedDetails["cached_tokens"]; included > 0 {
		return input, min(included, input)
	}
	read := usage.CachedDetails["cache_read_input_tokens"]
	write := usage.CachedDetails["cache_creation_input_tokens"]
	if write <= 0 {
		write = usage.CachedDetails["cache_creation.ephemeral_5m_input_tokens"] + usage.CachedDetails["cache_creation.ephemeral_1h_input_tokens"]
	}
	return input + read + write, read + write
}

// resetSessionUsageForCompaction invalidates the prior as soon as a compaction
// request is admitted, so an interrupted request right after it is never
// estimated from the pre-compaction context while accounting is still queued.
func (p *ProxyHandler) resetSessionUsageForCompaction(userID uint, sessionHash, requestKind string, body []byte, at time.Time) {
	if p == nil || userID == 0 || sessionHash == "" || !isCompactionRequest(requestKind, body) {
		return
	}
	p.sessionUsage.reset(sessionUsageKey(userID, sessionHash), at)
}

// attachSessionPrior binds an in-flight request to its session so settlement
// can reuse the latest authoritative usage if the request ends without one.
func (p *ProxyHandler) attachSessionPrior(usage *Usage, userID uint, sessionHash string) {
	if p == nil || usage == nil {
		return
	}
	usage.sessionKey = sessionUsageKey(userID, sessionHash)
	usage.sessionPrior = p.sessionUsage.lookup(usage.sessionKey, usage.YModel, time.Now())
}

// usageSessionHash narrows a session to one thread: Codex subagents share the
// parent's session id and prompt_cache_key but carry their own history.
func usageSessionHash(sessionHash, threadID string) string {
	if sessionHash == "" {
		return ""
	}
	if threadID = strings.TrimSpace(threadID); threadID != "" {
		return stickySessionHash(sessionHash + "\x00" + threadID)
	}
	return sessionHash
}

// usageSessionHashForRequest is computed before any path rewrite. It uses only
// explicit client identity (session headers or prompt_cache_key), never the
// per-user fallback that sticky routing may substitute.
func usageSessionHashForRequest(r *http.Request, body requestBodyFields) string {
	if r == nil {
		return ""
	}
	return usageSessionHash(explicitStickySessionHashForRequest(r, body), r.Header.Get("thread-id"))
}

// prepareChatUsage labels an HTTP chat request before settlement: the Codex
// request kind for logs, and the session prior an estimate may need.
func (p *ProxyHandler) prepareChatUsage(usage *Usage, r *http.Request, requestBody []byte) {
	if usage == nil || r == nil {
		return
	}
	usage.RequestKind = codexRequestKind(r.Header.Get("x-codex-turn-metadata"))
	usage.compaction = isCompactionRequest(usage.RequestKind, requestBody)
	sessionHash := ""
	usage.startedAt = time.Now().Add(-usage.ResponseTime)
	if data := requestContextData(r); data != nil {
		sessionHash = data.UsageSessionHash
		if !data.UsageStartedAt.IsZero() {
			usage.startedAt = data.UsageStartedAt
		}
	}
	if usage.User == nil {
		return
	}
	p.attachSessionPrior(usage, usage.User.ID, sessionHash)
}

// codexRequestKind reads request_kind from the official Codex turn metadata
// (turn, prewarm, compaction, memory). HTTP carries it in a header, websocket
// turns in client_metadata.
func codexRequestKind(turnMetadata string) string {
	turnMetadata = strings.TrimSpace(turnMetadata)
	if turnMetadata == "" || !gjson.Valid(turnMetadata) {
		return ""
	}
	return strings.TrimSpace(gjson.Get(turnMetadata, "request_kind").String())
}

func codexRequestKindFromPayload(payload []byte) string {
	return codexRequestKind(gjson.GetBytes(payload, "client_metadata.x-codex-turn-metadata").String())
}

// isCompactionRequest recognizes Codex remote compaction, which is an ordinary
// /responses call carrying a compaction_trigger input item. The official
// client labels it in its turn metadata; others are checked in the body.
func isCompactionRequest(requestKind string, requestBody []byte) bool {
	if requestKind != "" {
		return requestKind == "compaction"
	}
	if !bytes.Contains(requestBody, []byte("compaction_trigger")) {
		return false
	}
	return gjson.GetBytes(requestBody, `input.#(type=="compaction_trigger")`).Exists()
}

// isPrewarmRequest recognizes a websocket warmup (generate:false), which loads
// instructions and tools into the cache without sampling.
func isPrewarmRequest(requestKind string, requestBody []byte) bool {
	if requestKind == "prewarm" {
		return true
	}
	generate := gjson.GetBytes(requestBody, "generate")
	return generate.Exists() && generate.Type == gjson.False
}
