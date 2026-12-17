package handler

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
)

func TestExplicitStickySessionHashSessionAwarePaths(t *testing.T) {
	body := []byte(`{"prompt_cache_key":"pc_123"}`)
	want := fmt.Sprintf("%016x", hashString("pc_123"))
	for _, path := range []string{"/v1/responses", "/v1/chat/completions", "/apps/openai/v1/chat/completions", "/v1/messages", "/apps/anthropic/v1/messages"} {
		req := httptest.NewRequest("POST", path, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		if got := explicitStickySessionHashForRequest(req, scanRequestBodyFields(body)); got != want {
			t.Fatalf("explicitStickySessionHashForRequest(%s) = %q, want %q", path, got, want)
		}
	}

	other := httptest.NewRequest("POST", "/v1/embeddings", strings.NewReader(string(body)))
	other.Header.Set("Content-Type", "application/json")
	if got := explicitStickySessionHashForRequest(other, scanRequestBodyFields(body)); got != "" {
		t.Fatalf("explicitStickySessionHashForRequest(non-session-aware) = %q, want empty", got)
	}
}

func TestExplicitStickySessionSeedForRequestPriority(t *testing.T) {
	req := httptest.NewRequest("POST", "/responses", strings.NewReader(`{"prompt_cache_key":"pc_123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("conversation_id", "conv_123")
	req.Header.Set("session_id", "sess_123")

	if got := explicitStickySessionSeedForRequest(req, scanRequestBodyFields([]byte(`{"prompt_cache_key":"pc_123"}`))); got != "sess_123" {
		t.Fatalf("explicitStickySessionSeedForRequest() = %q, want %q", got, "sess_123")
	}

	req.Header.Del("session_id")
	if got := explicitStickySessionSeedForRequest(req, scanRequestBodyFields([]byte(`{"prompt_cache_key":"pc_123"}`))); got != "conv_123" {
		t.Fatalf("explicitStickySessionSeedForRequest() = %q, want %q", got, "conv_123")
	}

	req.Header.Del("conversation_id")
	if got := explicitStickySessionSeedForRequest(req, scanRequestBodyFields([]byte(`{"prompt_cache_key":"pc_123"}`))); got != "pc_123" {
		t.Fatalf("explicitStickySessionSeedForRequest() = %q, want %q", got, "pc_123")
	}

	req.Header.Set("session-id", "sess_dash_123")
	req.Header.Set("thread-id", "thread_dash_123")
	if got := explicitStickySessionSeedForRequest(req, scanRequestBodyFields([]byte(`{"prompt_cache_key":"pc_123"}`))); got != "pc_123" {
		t.Fatalf("explicitStickySessionSeedForRequest() = %q, want prompt_cache_key priority %q", got, "pc_123")
	}

	if got, want := explicitStickySessionHashForRequest(req, scanRequestBodyFields([]byte(`{"prompt_cache_key":"pc_123"}`))), stickySessionHash("pc_123"); got != want {
		t.Fatalf("explicitStickySessionHashForRequest() = %q, want %q", got, want)
	}
}

func TestStickySessionHashForRequestPreservesSelectionSemantics(t *testing.T) {
	p := &ProxyHandler{stickyEnabled: true}
	user := &models.User{ID: 42, OID: 1}

	explicitBody := []byte(`{"model":"gpt-5.4","prompt_cache_key":"pc_explicit","messages":[{"role":"user","content":"hello"}]}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(explicitBody)))
	req.Header.Set("Content-Type", "application/json")

	sessionHash := p.stickySessionHashForRequest(user, 3, req, scanRequestBodyFields(explicitBody))
	if wantExplicit := explicitStickySessionHashForRequest(req, scanRequestBodyFields(explicitBody)); sessionHash != wantExplicit {
		t.Fatalf("stickySessionHashForRequest(explicit) = %q, want %q", sessionHash, wantExplicit)
	}

	withoutIdentity := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}]}`)
	sessionHash = p.stickySessionHashForRequest(user, 3, req, scanRequestBodyFields(withoutIdentity))
	if wantFallback := stickyUserLevelHash(user, 3); sessionHash != wantFallback {
		t.Fatalf("stickySessionHashForRequest(fallback session hash) = %q, want %q", sessionHash, wantFallback)
	}
}

func TestExplicitStickySessionHashForRequestSkipsBodyDerivedIdentity(t *testing.T) {
	body := []byte(`{"model":"gpt-5.5","messages":[{"role":"user","content":"hello"}]}`)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")

	if got := explicitStickySessionHashForRequest(req, scanRequestBodyFields(body)); got != "" {
		t.Fatalf("explicitStickySessionHashForRequest(body-derived) = %q, want empty", got)
	}

	explicitBody := []byte(`{"model":"gpt-5.5","prompt_cache_key":"pc_explicit","messages":[{"role":"user","content":"hello"}]}`)
	if got, want := explicitStickySessionHashForRequest(req, scanRequestBodyFields(explicitBody)), stickySessionHash("pc_explicit"); got != want {
		t.Fatalf("explicitStickySessionHashForRequest(prompt_cache_key) = %q, want %q", got, want)
	}
}

func TestExplicitStickySessionHashUsesHeaderWithoutBody(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("session_id", "sess_header_only")
	req.Header.Set("Content-Type", "text/plain")

	got := explicitStickySessionHashForRequest(req, requestBodyFields{})
	want := fmt.Sprintf("%016x", hashString("sess_header_only"))
	if got != want {
		t.Fatalf("explicitStickySessionHashForRequest(header only) = %q, want %q", got, want)
	}
}

func TestExplicitStickySessionHashUsesDashSessionHeadersWithoutBody(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/responses", nil)
	req.Header.Set("session-id", "sess_dash_header")
	req.Header.Set("thread-id", "thread_dash_header")
	req.Header.Set("Content-Type", "text/plain")

	got := explicitStickySessionHashForRequest(req, requestBodyFields{})
	want := fmt.Sprintf("%016x", hashString("sess_dash_header"))
	if got != want {
		t.Fatalf("explicitStickySessionHashForRequest(session-id) = %q, want %q", got, want)
	}

	req.Header.Del("session-id")
	got = explicitStickySessionHashForRequest(req, requestBodyFields{})
	want = fmt.Sprintf("%016x", hashString("thread_dash_header"))
	if got != want {
		t.Fatalf("explicitStickySessionHashForRequest(thread-id) = %q, want %q", got, want)
	}
}

func TestExplicitStickySessionHashUsesPromptCacheKey(t *testing.T) {
	body := []byte(`{"prompt_cache_key":"pc_123"}`)
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")

	got := explicitStickySessionHashForRequest(req, scanRequestBodyFields(body))
	want := fmt.Sprintf("%016x", hashString("pc_123"))
	if got != want {
		t.Fatalf("explicitStickySessionHashForRequest(prompt_cache_key) = %q, want %q", got, want)
	}
}

func TestHashStringKnownFNV64aValues(t *testing.T) {
	tests := map[string]uint64{
		"":                 14695981039346656037,
		"pc_123":           4948136316302610063,
		"sess_header_only": 15186151712473896652,
		"sess_ws_123":      18367630552425904509,
	}

	for value, want := range tests {
		if got := hashString(value); got != want {
			t.Fatalf("hashString(%q) = %d, want %d", value, got, want)
		}
	}
}

func TestStickyScoreForKeyKnownFNV64aValue(t *testing.T) {
	if got, want := stickyScoreForKey(hashString("sess_hash"), 123), uint64(1463115298173964047); got != want {
		t.Fatalf("stickyScoreForKey() = %d, want %d", got, want)
	}
}

func TestStickySessionHashForWebSocketUsesExplicitSessionHeaders(t *testing.T) {
	req := httptest.NewRequest("GET", "/v1/responses", nil)
	req.Header.Set("session_id", "sess_ws_123")

	got := stickySessionHashForWebSocket(req)
	want := fmt.Sprintf("%016x", hashString("sess_ws_123"))
	if got != want {
		t.Fatalf("stickySessionHashForWebSocket() = %q, want %q", got, want)
	}
}

func TestStickySessionSeedForWebSocketPriority(t *testing.T) {
	req := httptest.NewRequest("GET", "/responses", nil)
	req.Header.Set("conversation_id", "conv_ws_123")
	req.Header.Set("session-id", "sess_dash_ws_123")
	req.Header.Set("session_id", "sess_ws_123")
	req.Header.Set("thread-id", "thread_ws_123")

	if got := explicitSessionSeedFromHeaders(req); got != "sess_ws_123" {
		t.Fatalf("legacy session priority = %q, want sess_ws_123", got)
	}
	req.Header.Del("session_id")
	if got := explicitSessionSeedFromHeaders(req); got != "conv_ws_123" {
		t.Fatalf("stickySessionSeedForWebSocket() = %q, want %q", got, "conv_ws_123")
	}

	req.Header.Del("conversation_id")
	if got := explicitSessionSeedFromHeaders(req); got != "sess_dash_ws_123" {
		t.Fatalf("stickySessionSeedForWebSocket() = %q, want %q", got, "sess_dash_ws_123")
	}

	req.Header.Del("session-id")
	if got := explicitSessionSeedFromHeaders(req); got != "thread_ws_123" {
		t.Fatalf("stickySessionSeedForWebSocket() = %q, want %q", got, "thread_ws_123")
	}

	req.Header.Del("thread-id")
	if got := explicitSessionSeedFromHeaders(req); got != "" {
		t.Fatalf("stickySessionSeedForWebSocket() = %q, want empty", got)
	}
}

func TestGetKeyByRoundRobinWithOptionsOnlyUsesStickyWhenSessionHashPresent(t *testing.T) {
	key1 := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	key2 := models.Key{ID: 1002, OID: 1, Level: 1, Status: true}
	rr, err := xload.NewRoundRobin(&key1, &key2)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}
	rr.SetNextPosition(0)

	p := &ProxyHandler{
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr},
		},
	}
	user := &models.User{ID: 42, OID: 1}

	first, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 1, 0, true, "")
	second, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 2, 0, true, "")
	if first == nil || second == nil {
		t.Fatal("expected keys to be selected")
	}
	if first.ID == second.ID {
		t.Fatalf("expected empty session hash to keep round robin advancing, got same key %d", first.ID)
	}

	rr.SetNextPosition(0)
	stickyKey1, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 3, 0, true, "sess_hash")
	stickyKey2, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 4, 0, true, "sess_hash")
	if stickyKey1 == nil || stickyKey2 == nil {
		t.Fatal("expected deterministic sticky selection to return keys")
	}
	if stickyKey1.ID != stickyKey2.ID {
		t.Fatalf("expected same session hash to deterministically select same key, got %d and %d", stickyKey1.ID, stickyKey2.ID)
	}

	alternateKey, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 5, stickyKey1.ID, true, "sess_hash")
	if alternateKey == nil {
		t.Fatal("expected alternate sticky selection when excluding current key")
	}
	if alternateKey.ID == stickyKey1.ID {
		t.Fatalf("expected excludeKeyID to force next deterministic candidate, got same key %d", alternateKey.ID)
	}
}

func TestConcurrentRoundRobinRetriesFindEligibleKey(t *testing.T) {
	keys := []*models.Key{{ID: 1, Status: true}, {ID: 2, Status: true}, {ID: 3, Status: true}}
	rr, err := xload.NewRoundRobin(keys...)
	if err != nil {
		t.Fatal(err)
	}
	p := &ProxyHandler{ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{1: {1: rr}}}
	user := &models.User{ID: 42, OID: 1}
	rr.SetNextPosition(0)
	for _, want := range []*models.Key{keys[1], keys[2], keys[1], keys[2]} {
		if got, _, _ := p.getKeyByRoundRobinWithOptions(user, "", 1, 0, 1, false, ""); got != want {
			t.Fatalf("serial retry selected %p, want key %d", got, want.ID)
		}
	}
	keys[2].Status = false
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			exclude := uint(i % 2)
			for range 1000 {
				got, index, n := p.getKeyByRoundRobinWithOptions(user, "", 1, 0, exclude, false, "")
				if n != 3 || !keySelectable(got) || got.ID == exclude || got != keys[index%n] {
					t.Errorf("invalid selection at %d/%d with key %d excluded", index, n, exclude)
					return
				}
			}
		})
	}
	wg.Wait()
}

func TestGetKeyByRoundRobinWithOptionsBindsSingleKeyLevel(t *testing.T) {
	key := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	rr, err := xload.NewRoundRobin(&key)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}

	p := &ProxyHandler{
		local: repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr},
		},
	}
	user := &models.User{ID: 42, OID: 1}

	selected, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 1, 0, true, "sess_hash")
	if selected == nil || selected.ID != key.ID {
		t.Fatalf("expected single key %d to be selected, got %v", key.ID, selected)
	}

	bindingKey := stickyBindingStorageKey(user, 1, "sess_hash")
	if got := p.local.Get(bindingKey); got != int64(key.ID) {
		t.Fatalf("expected single-key level to bind selected key, got %d", got)
	}

	p.local.Set(bindingKey, 1002, stickyBindingTTL)
	selected, _, _ = p.getKeyByRoundRobinWithOptions(user, "secret", 1, 2, 0, true, "sess_hash")
	if selected == nil || selected.ID != key.ID {
		t.Fatalf("expected single key %d to be selected with existing binding, got %v", key.ID, selected)
	}
	if got := p.local.Get(bindingKey); got != int64(key.ID) {
		t.Fatalf("expected single-key level to repair stale sticky binding, got %d", got)
	}
}

func TestGetKeyByRoundRobinWithOptionsReloadsSparseLevelFromOwnerKeys(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "sparse-rr")
	key1, _, _ := mustCreateProviderKey(t, env, owner)
	key2, _, _ := mustCreateProviderKey(t, env, owner)

	staleRR, err := xload.NewRoundRobin(key1)
	if err != nil {
		t.Fatalf("new stale round robin failed: %v", err)
	}
	env.p.ownerRoundRobins[owner.ID] = map[int]*xload.RoundRobin[models.Key]{
		key1.Level: staleRR,
	}
	env.p.ownerLevels[owner.ID] = models.LevelSet{key1.Level: {}}
	env.p.rebuildOwnerKeyIndexLocked(owner.ID)

	selected, _, length := env.p.getKeyByRoundRobinWithOptions(owner, owner.SecretKey, key1.Level, 1, 0, false, "")
	if selected == nil {
		t.Fatal("expected key selection after sparse reload")
	}
	if length != 2 {
		t.Fatalf("expected sparse round-robin to reload to 2 keys, got length %d", length)
	}
	if selected.ID != key1.ID && selected.ID != key2.ID {
		t.Fatalf("selected unexpected key ID %d", selected.ID)
	}

	env.p.ownerDataMu.RLock()
	rr := env.p.ownerRoundRobins[owner.ID][key1.Level]
	env.p.ownerDataMu.RUnlock()
	if rr == nil {
		t.Fatal("expected reloaded round-robin to exist")
	}
	if got := atomic.LoadUint32(&rr.Length); got != 2 {
		t.Fatalf("expected reloaded owner round-robin length 2, got %d", got)
	}
}

func TestOwnerRoundRobinForLevelConcurrentMutation(t *testing.T) {
	keyA := models.Key{ID: 1001, OID: 1, Level: 1}
	keyB := models.Key{ID: 1002, OID: 1, Level: 1}
	guardKey := models.Key{ID: 1099, OID: 1, Level: 99}
	rrA, err := xload.NewRoundRobin(&keyA)
	if err != nil {
		t.Fatalf("new round robin A failed: %v", err)
	}
	rrB, err := xload.NewRoundRobin(&keyB)
	if err != nil {
		t.Fatalf("new round robin B failed: %v", err)
	}
	guardRR, err := xload.NewRoundRobin(&guardKey)
	if err != nil {
		t.Fatalf("new guard round robin failed: %v", err)
	}

	p := &ProxyHandler{
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {99: guardRR},
		},
	}

	const (
		readers    = 8
		iterations = 50_000
	)
	start := make(chan struct{})
	stop := make(chan struct{})
	errCh := make(chan error, 1)

	var readerReady sync.WaitGroup
	readerReady.Add(readers)
	var readerWG sync.WaitGroup
	readerWG.Add(readers)
	for reader := 0; reader < readers; reader++ {
		go func() {
			defer readerWG.Done()
			<-start
			rr, ready := p.ownerRoundRobinForLevel(1, 1)
			valid := ready && (rr == nil || rr == rrA || rr == rrB)
			if !valid {
				select {
				case errCh <- fmt.Errorf("unexpected initial owner round-robin: rr=%p ready=%t", rr, ready):
				default:
				}
			}
			readerReady.Done()
			if !valid {
				return
			}
			for {
				select {
				case <-stop:
					return
				default:
				}

				rr, ready := p.ownerRoundRobinForLevel(1, 1)
				if !ready || (rr != nil && rr != rrA && rr != rrB) {
					select {
					case errCh <- fmt.Errorf("unexpected owner round-robin: rr=%p ready=%t", rr, ready):
					default:
					}
					return
				}
			}
		}()
	}

	close(start)
	readerReady.Wait()
	for iteration := 0; iteration < iterations; iteration++ {
		p.ownerDataMu.Lock()
		switch iteration % 3 {
		case 0:
			p.ownerRoundRobins[1][1] = rrA
		case 1:
			p.ownerRoundRobins[1][1] = rrB
		default:
			delete(p.ownerRoundRobins[1], 1)
		}
		p.ownerDataMu.Unlock()
	}
	close(stop)
	readerWG.Wait()

	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}
}

func TestSparseRoundRobinReloadIsRateLimited(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "sparse-rr-cooldown")
	key1, _, _ := mustCreateProviderKey(t, env, owner)
	_, _, _ = mustCreateProviderKey(t, env, owner)

	if reloaded := env.p.maybeReloadSparseRoundRobin(owner, owner.SecretKey, key1.Level, 1); !reloaded {
		t.Fatal("expected first sparse reload to run")
	}
	if reloaded := env.p.maybeReloadSparseRoundRobin(owner, owner.SecretKey, key1.Level, 1); reloaded {
		t.Fatal("expected second sparse reload to be rate limited")
	}
}

func TestSelectDeterministicStickyKeyIsStable(t *testing.T) {
	key1 := models.Key{ID: 1001, Status: true}
	key2 := models.Key{ID: 1002, Status: true}
	key3 := models.Key{ID: 1003, Status: true}
	rr, err := xload.NewRoundRobin(&key1, &key2, &key3)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}

	first, firstIdx, ok := (&ProxyHandler{}).selectDeterministicStickyKey(rr, "sess_hash", 0)
	if !ok || first == nil {
		t.Fatal("expected deterministic sticky selection to succeed")
	}
	second, secondIdx, ok := (&ProxyHandler{}).selectDeterministicStickyKey(rr, "sess_hash", 0)
	if !ok || second == nil {
		t.Fatal("expected deterministic sticky selection to be repeatable")
	}
	if first.ID != second.ID || firstIdx != secondIdx {
		t.Fatalf("expected deterministic sticky selection to be stable, got (%d,%d) and (%d,%d)", first.ID, firstIdx, second.ID, secondIdx)
	}
}

func TestFindOwnerRoundRobinKeyByIDUsesIndexAndFallsBackWhenPoolChanges(t *testing.T) {
	key1 := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	key2 := models.Key{ID: 1002, OID: 1, Level: 1, Status: true}
	key3 := models.Key{ID: 1003, OID: 1, Level: 1, Status: true}
	rr1, err := xload.NewRoundRobin(&key1, &key2)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}

	p := &ProxyHandler{
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr1},
		},
		ownerKeyIndex: map[uint]map[int]map[uint]roundRobinKeyRef{
			1: buildOwnerKeyIndex(map[int]*xload.RoundRobin[models.Key]{1: rr1}),
		},
	}

	indexedKey, indexedPosition, ok := p.findOwnerRoundRobinKeyByID(1, 1, rr1, key2.ID)
	if !ok || indexedKey == nil {
		t.Fatal("expected indexed key lookup to succeed")
	}
	if indexedKey.ID != key2.ID || indexedPosition != 1 {
		t.Fatalf("expected indexed key %d at position 1, got key=%v position=%d", key2.ID, indexedKey, indexedPosition)
	}

	rr2, err := xload.NewRoundRobin(&key3, &key1, &key2)
	if err != nil {
		t.Fatalf("new reordered round robin failed: %v", err)
	}
	p.ownerRoundRobins[1][1] = rr2

	fallbackKey, fallbackPosition, ok := p.findOwnerRoundRobinKeyByID(1, 1, rr2, key2.ID)
	if !ok || fallbackKey == nil {
		t.Fatal("expected stale index lookup to fall back to round-robin scan")
	}
	if fallbackKey.ID != key2.ID || fallbackPosition != 2 {
		t.Fatalf("expected fallback key %d at position 2, got key=%v position=%d", key2.ID, fallbackKey, fallbackPosition)
	}

	if staleKey, stalePosition, ok := p.findOwnerRoundRobinKeyByID(1, 1, rr1, key2.ID); ok || staleKey != nil || stalePosition != 0 {
		t.Fatalf("stale round-robin lookup returned key=%v position=%d ok=%t", staleKey, stalePosition, ok)
	}
}

func TestGetKeyByRoundRobinWithOptionsReusesStickyBindingAcrossPoolOrderChanges(t *testing.T) {
	key1 := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	key2 := models.Key{ID: 1002, OID: 1, Level: 1, Status: true}
	key3 := models.Key{ID: 1003, OID: 1, Level: 1, Status: true}
	rr1, err := xload.NewRoundRobin(&key1, &key2, &key3)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}

	p := &ProxyHandler{
		local: repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr1},
		},
	}
	user := &models.User{ID: 42, OID: 1}

	first, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 1, 0, true, "sess_hash")
	if first == nil {
		t.Fatal("expected first sticky selection to return a key")
	}

	rr2, err := xload.NewRoundRobin(&key3, &key1, &key2)
	if err != nil {
		t.Fatalf("new reordered round robin failed: %v", err)
	}
	p.ownerRoundRobins[1][1] = rr2

	second, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 2, 0, true, "sess_hash")
	if second == nil {
		t.Fatal("expected sticky selection after pool reorder to return a key")
	}
	if second.ID != first.ID {
		t.Fatalf("expected sticky binding to survive pool reorder, got %d then %d", first.ID, second.ID)
	}
}

func TestGetKeyByRoundRobinWithOptionsRebindsWhenStickyKeyDisappears(t *testing.T) {
	key1 := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	key2 := models.Key{ID: 1002, OID: 1, Level: 1, Status: true}
	rr1, err := xload.NewRoundRobin(&key1, &key2)
	if err != nil {
		t.Fatalf("new round robin failed: %v", err)
	}

	p := &ProxyHandler{
		local: repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr1},
		},
	}
	user := &models.User{ID: 42, OID: 1}

	first, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 1, 0, true, "sess_hash")
	if first == nil {
		t.Fatal("expected first sticky selection to return a key")
	}

	remaining := &key1
	if first.ID == key1.ID {
		remaining = &key2
	}
	rr2, err := xload.NewRoundRobin(remaining)
	if err != nil {
		t.Fatalf("new single-key round robin failed: %v", err)
	}
	p.ownerRoundRobins[1][1] = rr2

	second, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 2, 0, true, "sess_hash")
	if second == nil {
		t.Fatal("expected sticky selection to rebind when original key disappears")
	}
	if second.ID == first.ID {
		t.Fatalf("expected sticky binding to move away from missing key %d", first.ID)
	}

	if stickyKeyID, found := p.getStickyKeyID(user, 1, "sess_hash"); !found || stickyKeyID != second.ID {
		t.Fatalf("expected sticky binding to update to key %d, got %d found=%v", second.ID, stickyKeyID, found)
	}
}

// A retry passes the key it is failing away from as excludeKeyID. When that key
// is also the only one left in the pool, the caller still receives it so the
// retry loop can recognize the exhausted pool, but it must not become the
// persisted binding: the next request in the session would then be pinned to a
// key that just failed.
func TestGetKeyByRoundRobinWithOptionsDoesNotBindSoleExcludedKey(t *testing.T) {
	only := models.Key{ID: 1001, OID: 1, Level: 1, Status: true}
	rr, err := xload.NewRoundRobin(&only)
	if err != nil {
		t.Fatalf("new single-key round robin failed: %v", err)
	}

	p := &ProxyHandler{
		local: repo.NewLocal(),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{
			1: {1: rr},
		},
	}
	user := &models.User{ID: 42, OID: 1}

	if selected, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 1, 0, true, "sess_hash"); selected == nil || selected.ID != only.ID {
		t.Fatalf("expected sole key selection, got %#v", selected)
	}
	if stickyKeyID, found := p.getStickyKeyID(user, 1, "sess_hash"); !found || stickyKeyID != only.ID {
		t.Fatalf("expected sole key to own the session, got %d found=%v", stickyKeyID, found)
	}

	// Same pool, but this attempt is retrying away from that very key.
	if selected, _, _ := p.getKeyByRoundRobinWithOptions(user, "secret", 1, 2, only.ID, true, "sess_hash"); selected == nil || selected.ID != only.ID {
		t.Fatalf("expected exhausted pool to still return the sole key, got %#v", selected)
	}
	if stickyKeyID, found := p.getStickyKeyID(user, 1, "sess_hash"); found {
		t.Fatalf("excluded key must not stay bound to the session, got %d", stickyKeyID)
	}
}

func TestStickyKeyBindingFallsBackToRedis(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	p := &ProxyHandler{
		local: repo.NewLocal(),
	}
	user := &models.User{ID: 42, OID: 1}

	p.setStickyKeyID(user, 1, "sess_hash", 1002)
	p.local.DelKeys(stickyBindingStorageKey(user, 1, "sess_hash"))

	keyID, found := p.getStickyKeyID(user, 1, "sess_hash")
	if !found || keyID != 1002 {
		t.Fatalf("expected sticky binding to load from redis, got keyID=%d found=%v", keyID, found)
	}

	raw, err := conf.Redis.Get(stickyBindingStorageKey(user, 1, "sess_hash"))
	if err != nil {
		t.Fatalf("expected sticky binding in redis: %v", err)
	}
	if strings.TrimSpace(raw) != "1002" {
		t.Fatalf("expected redis sticky binding 1002, got %q", raw)
	}

	p.deleteStickyKeyID(user, 1, "sess_hash")
	if _, err := conf.Redis.Get(stickyBindingStorageKey(user, 1, "sess_hash")); err == nil {
		t.Fatal("expected sticky binding to be deleted from redis")
	}
}

func TestSetStickyKeyIDDoesNotRewriteRedisOnLocalHit(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	rawClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() {
		_ = rawClient.Close()
	})

	p := &ProxyHandler{
		local: repo.NewLocal(),
	}
	user := &models.User{ID: 42, OID: 1}
	bindingKey := stickyBindingStorageKey(user, 1, "sess_hash")
	redisKey := "XAI:" + bindingKey

	p.setStickyKeyID(user, 1, "sess_hash", 1002)
	mini.FastForward(time.Hour)

	beforeTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl before local-hit refresh: %v", err)
	}

	p.setStickyKeyID(user, 1, "sess_hash", 1002)

	afterTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl after local-hit refresh: %v", err)
	}
	if afterTTL > beforeTTL {
		t.Fatalf("expected local-hit sticky refresh not to rewrite redis ttl, before=%v after=%v", beforeTTL, afterTTL)
	}
}

func TestSetStickyKeyIDDoesNotRewriteRedisWhenRedisBindingUnchanged(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	rawClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() {
		_ = rawClient.Close()
	})

	p := &ProxyHandler{
		local: repo.NewLocal(),
	}
	user := &models.User{ID: 42, OID: 1}
	bindingKey := stickyBindingStorageKey(user, 1, "sess_hash")
	redisKey := "XAI:" + bindingKey

	p.setStickyKeyID(user, 1, "sess_hash", 1002)
	mini.FastForward(time.Hour)
	p.local.DelKeys(bindingKey)

	beforeTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl before redis-hit refresh: %v", err)
	}

	p.setStickyKeyID(user, 1, "sess_hash", 1002)

	afterTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl after redis-hit refresh: %v", err)
	}
	if afterTTL > beforeTTL {
		t.Fatalf("expected unchanged redis binding not to reset ttl, before=%v after=%v", beforeTTL, afterTTL)
	}
	if keyID, found := p.localStickyKeyID(bindingKey); !found || keyID != 1002 {
		t.Fatalf("expected unchanged redis binding to warm local cache, got keyID=%d found=%v", keyID, found)
	}
}

func TestSetStickyKeyIDRewritesRedisWhenBindingChanges(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	rawClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() {
		_ = rawClient.Close()
	})

	p := &ProxyHandler{
		local: repo.NewLocal(),
	}
	user := &models.User{ID: 42, OID: 1}
	bindingKey := stickyBindingStorageKey(user, 1, "sess_hash")
	redisKey := "XAI:" + bindingKey

	p.setStickyKeyID(user, 1, "sess_hash", 1002)
	mini.FastForward(time.Hour)

	beforeTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl before rebinding: %v", err)
	}

	p.setStickyKeyID(user, 1, "sess_hash", 1003)

	afterTTL, err := rawClient.TTL(context.Background(), redisKey).Result()
	if err != nil {
		t.Fatalf("expected redis ttl after rebinding: %v", err)
	}
	if afterTTL <= beforeTTL {
		t.Fatalf("expected changed sticky binding to reset ttl, before=%v after=%v", beforeTTL, afterTTL)
	}

	raw, err := conf.Redis.Get(bindingKey)
	if err != nil {
		t.Fatalf("expected changed sticky binding in redis: %v", err)
	}
	if strings.TrimSpace(raw) != "1003" {
		t.Fatalf("expected redis sticky binding 1003 after rebinding, got %q", raw)
	}
}

func TestSetStickyKeyIDSkipsRedisInSingleMode(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldSingleMode := conf.SingleMode
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.SingleMode = true
	t.Cleanup(func() {
		conf.Redis = oldRedis
		conf.SingleMode = oldSingleMode
	})

	p := &ProxyHandler{
		local: repo.NewLocal(),
	}
	user := &models.User{ID: 42, OID: 1}
	bindingKey := stickyBindingStorageKey(user, 1, "sess_hash")

	p.setStickyKeyID(user, 1, "sess_hash", 1002)

	if _, err := conf.Redis.Get(bindingKey); err == nil {
		t.Fatal("expected single mode sticky binding not to be written to redis")
	}
	if keyID, found := p.localStickyKeyID(bindingKey); !found || keyID != 1002 {
		t.Fatalf("expected single mode sticky binding to stay local, got keyID=%d found=%v", keyID, found)
	}
}

func TestStickyBindingTTLUsesConfigurableExpiry(t *testing.T) {
	key := stickyBindingStorageKey(&models.User{ID: 42, OID: 1}, 1, "sess_hash")
	if key == "" {
		t.Fatal("expected sticky binding storage key")
	}
	if stickyBindingTTL < time.Minute {
		t.Fatalf("expected sticky binding TTL to be at least one minute, got %v", stickyBindingTTL)
	}
}

func BenchmarkStickySelection(b *testing.B) {
	keys := make([]*models.Key, 256)
	for i := range keys {
		keys[i] = &models.Key{ID: uint(i + 1), Status: true}
	}
	rr, err := xload.NewRoundRobin(keys...)
	if err != nil {
		b.Fatal(err)
	}
	p := &ProxyHandler{}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, ok := p.selectDeterministicStickyKey(rr, "0123456789abcdef", 0); !ok {
			b.Fatal("no key selected")
		}
	}
}
