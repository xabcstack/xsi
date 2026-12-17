package conf

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
	miniredisserver "github.com/alicebob/miniredis/v2/server"
)

func TestOwnerConfigLoadFailureBacksOffAndRecovers(t *testing.T) {
	failedRedis := miniredis.RunT(t)
	failedClient := repo.NewRedisClient(failedRedis.Addr(), "", 0)
	manager := InitOwnerConfigManagerWithOptions(failedClient, false)

	const oid = uint(61)
	if err := failedClient.HSet("conf:61", "MODEL_MAPPER", "gpt=old"); err != nil {
		t.Fatalf("seed initial mapper: %v", err)
	}
	if err := failedClient.HSet("conf:61", "version", "1"); err != nil {
		t.Fatalf("seed initial version: %v", err)
	}
	if got := manager.LoadConfig(oid).ModelMapper["gpt"]; got != "old" {
		t.Fatalf("initial mapper = %q, want old", got)
	}

	// A failed reload must retain the last complete snapshot, mark it stale, and
	// start a bounded retry delay instead of turning every request into Redis I/O.
	failedRedis.Close()
	stale := manager.LoadConfig(oid)
	if got := stale.ModelMapper["gpt"]; got != "old" {
		t.Fatalf("failed reload discarded last snapshot: mapper = %q", got)
	}
	if stale.loadedFromRedis {
		t.Fatal("failed reload remained marked as a complete Redis snapshot")
	}
	manager.mu.RLock()
	failureAt := manager.loadFailures[oid]
	manager.mu.RUnlock()
	if failureAt.IsZero() {
		t.Fatal("failed reload did not record its backoff state")
	}

	recoveredRedis := miniredis.RunT(t)
	recoveredClient := repo.NewRedisClient(recoveredRedis.Addr(), "", 0)
	if err := recoveredClient.HSet("conf:61", "MODEL_MAPPER", "gpt=fresh"); err != nil {
		t.Fatalf("seed recovered mapper: %v", err)
	}
	if err := recoveredClient.HSet("conf:61", "version", "2"); err != nil {
		t.Fatalf("seed recovered version: %v", err)
	}
	manager.redis = recoveredClient

	commandsBeforeBackoffHit := recoveredRedis.CommandCount()
	if got := manager.LoadConfig(oid).ModelMapper["gpt"]; got != "old" {
		t.Fatalf("backoff hit unexpectedly replaced snapshot: mapper = %q", got)
	}
	if got := recoveredRedis.CommandCount(); got != commandsBeforeBackoffHit {
		t.Fatalf("backoff hit performed Redis I/O: commands before=%d after=%d", commandsBeforeBackoffHit, got)
	}

	manager.mu.Lock()
	manager.loadFailures[oid] = time.Now().Add(-ownerConfigLoadRetryInterval - time.Second)
	manager.mu.Unlock()
	recovered := manager.LoadConfig(oid)
	if got := recovered.ModelMapper["gpt"]; got != "fresh" {
		t.Fatalf("post-backoff mapper = %q, want fresh", got)
	}
	if !recovered.loadedFromRedis {
		t.Fatal("successful recovery did not publish a complete snapshot")
	}
	manager.mu.RLock()
	_, failureRetained := manager.loadFailures[oid]
	manager.mu.RUnlock()
	if failureRetained {
		t.Fatal("successful recovery retained stale load-failure state")
	}
}

func TestOwnerConfigCASVerificationFailureKeepsLastCompleteSnapshot(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	manager := InitOwnerConfigManagerWithOptions(redisClient, false)

	const oid = uint(63)
	if err := redisClient.HSet("conf:63", "MODEL_MAPPER", "gpt=old"); err != nil {
		t.Fatalf("seed initial mapper: %v", err)
	}
	if err := redisClient.HSet("conf:63", "version", "1"); err != nil {
		t.Fatalf("seed initial version: %v", err)
	}
	if got := manager.LoadConfig(oid).ModelMapper["gpt"]; got != "old" {
		t.Fatalf("initial mapper = %q, want old", got)
	}

	// Change the fetched hash, then fail only the atomic freshness check. The
	// newly parsed snapshot is not safe to publish without that verification.
	mini.HSet("XAI:conf:63", "MODEL_MAPPER", "gpt=unverified")
	mini.HSet("XAI:conf:63", "version", "2")
	var casCalls atomic.Int32
	mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "EVALSHA") || strings.EqualFold(cmd, "EVAL") {
			casCalls.Add(1)
			peer.WriteError("ERR forced CAS verification failure")
			return true
		}
		return false
	})

	stale := manager.LoadConfig(oid)
	if got := stale.ModelMapper["gpt"]; got != "old" {
		t.Fatalf("unverified snapshot was published: mapper = %q, want old", got)
	}
	if stale.loadedFromRedis {
		t.Fatal("CAS verification failure remained marked as a complete snapshot")
	}
	if got := casCalls.Load(); got == 0 {
		t.Fatal("test did not reach the CAS verification command")
	}

	casCallsBeforeBackoffHit := casCalls.Load()
	manager.LoadConfig(oid)
	if got := casCalls.Load(); got != casCallsBeforeBackoffHit {
		t.Fatalf("CAS verification retried during backoff: before=%d after=%d", casCallsBeforeBackoffHit, got)
	}

	mini.Server().SetPreHook(nil)
	manager.mu.Lock()
	manager.loadFailures[oid] = time.Now().Add(-ownerConfigLoadRetryInterval - time.Second)
	manager.mu.Unlock()
	verified := manager.LoadConfig(oid)
	if got := verified.ModelMapper["gpt"]; got != "unverified" {
		t.Fatalf("verified recovery mapper = %q, want unverified", got)
	}
	if !verified.loadedFromRedis {
		t.Fatal("verified recovery did not publish a complete snapshot")
	}
}

func TestOwnerConfigNotificationReloadBypassesFailureBackoff(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	manager := InitOwnerConfigManagerWithOptions(redisClient, false)

	const oid = uint(64)
	if err := redisClient.HSet("conf:64", "MODEL_MAPPER", "gpt=old"); err != nil {
		t.Fatalf("seed initial mapper: %v", err)
	}
	if err := redisClient.HSet("conf:64", "version", "1"); err != nil {
		t.Fatalf("seed initial version: %v", err)
	}
	if got := manager.LoadConfig(oid).ModelMapper["gpt"]; got != "old" {
		t.Fatalf("initial mapper = %q, want old", got)
	}

	manager.configAfterLoadFailure(oid)
	mini.HSet("XAI:conf:64", "MODEL_MAPPER", "gpt=fresh")
	mini.HSet("XAI:conf:64", "version", "2")

	manager.reloadConfigFromNotification(oid)
	config := manager.GetOrLoadConfig(oid)
	if got := config.ModelMapper["gpt"]; got != "fresh" {
		t.Fatalf("notification reload remained in backoff: mapper = %q", got)
	}
	if !config.loadedFromRedis {
		t.Fatal("notification reload did not publish a complete snapshot")
	}
	manager.mu.RLock()
	_, failureRetained := manager.loadFailures[oid]
	manager.mu.RUnlock()
	if failureRetained {
		t.Fatal("notification reload retained stale failure backoff")
	}
}

func TestOwnerConfigLoadSingleflightCoalescesConcurrentReaders(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	manager := InitOwnerConfigManagerWithOptions(redisClient, false)

	const oid = uint(62)
	if err := redisClient.HSet("conf:62", "MODEL_MAPPER", "gpt=fresh"); err != nil {
		t.Fatalf("seed mapper: %v", err)
	}
	if err := redisClient.HSet("conf:62", "version", "7"); err != nil {
		t.Fatalf("seed version: %v", err)
	}

	loadStarted := make(chan struct{})
	releaseLoad := make(chan struct{})
	var startedOnce sync.Once
	var hgetAllCalls atomic.Int32
	mini.Server().SetPreHook(func(_ *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "HGETALL") {
			hgetAllCalls.Add(1)
			startedOnce.Do(func() { close(loadStarted) })
			<-releaseLoad
		}
		return false
	})

	const followers = 31
	results := make(chan *OwnerConfig, followers+1)
	go func() { results <- manager.LoadConfig(oid) }()
	select {
	case <-loadStarted:
	case <-time.After(time.Second):
		t.Fatal("leader HGETALL did not start")
	}

	var followersStarted sync.WaitGroup
	followersStarted.Add(followers)
	for range followers {
		go func() {
			followersStarted.Done()
			results <- manager.LoadConfig(oid)
		}()
	}
	followersStarted.Wait()
	// Give every follower an opportunity to join the in-flight call while the
	// leader remains blocked inside HGETALL.
	time.Sleep(25 * time.Millisecond)
	close(releaseLoad)

	for range followers + 1 {
		select {
		case config := <-results:
			if got := config.ModelMapper["gpt"]; got != "fresh" {
				t.Fatalf("coalesced mapper = %q, want fresh", got)
			}
		case <-time.After(time.Second):
			t.Fatal("coalesced load did not finish")
		}
	}
	if got := hgetAllCalls.Load(); got != 1 {
		t.Fatalf("concurrent HGETALL calls = %d, want 1", got)
	}
}
