package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm/logger"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
)

type proxySQLCounter struct {
	logger.Interface
	count atomic.Int64
}

func (c *proxySQLCounter) Trace(context.Context, time.Time, func() (string, int64), error) {
	c.count.Add(1)
}

func TestProxySingleModeWarmRequestStaysInMemory(t *testing.T) {
	env := newHandlerTestEnv(t)
	oldSync, oldInterval := conf.SyncEnable, conf.StatsInterval
	conf.SyncEnable, conf.StatsInterval = false, 1000
	t.Cleanup(func() { conf.SyncEnable, conf.StatsInterval = oldSync, oldInterval })
	loadTestPricing(t)
	user := env.createUser(t, testUserSeed{
		name: "proxy-memory", email: "proxy-memory@example.com", pid: 1, oid: 1, dna: ".1.",
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: time.Now().Add(time.Hour)}},
	})
	const route = "/v1/chat/completions"
	const response = `{"model":"gpt-4o-mini","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":14}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != route || r.Header.Get("Authorization") != "Bearer mock-provider" {
			t.Error("unexpected upstream route or credential")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, response)
	}))
	t.Cleanup(upstream.Close)
	transport := conf.Transport.Clone()
	t.Cleanup(transport.CloseIdleConnections)
	env.p.proxyPool = NewProxyPool(transport)
	key := &models.Key{ID: 123, OID: user.OID, Level: 1, Status: true, Provider: upstream.URL, SecretKey: "mock-provider"}
	rr, err := xload.NewRoundRobin(key)
	if err != nil {
		t.Fatal(err)
	}
	env.p.ownerRoundRobins[user.OID] = map[int]*xload.RoundRobin[models.Key]{1: rr}

	sql := &proxySQLCounter{Interface: env.db.Logger}
	env.db.Logger = sql
	request := func() {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(`{"model":"gpt-4o-mini","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+user.SecretKey)
		rec := httptest.NewRecorder()
		env.p.Proxy(rec, req)
		env.p.asyncUsageWG.Wait()
		if rec.Code != http.StatusOK || rec.Body.String() != response {
			t.Fatalf("proxy returned %d %s", rec.Code, rec.Body.String())
		}
		usage := nextUsage(t, env.p)
		if usage.User == nil || usage.User.ID != user.ID {
			t.Fatalf("usage was not attributed to user %d", user.ID)
		}
		if usage.KeyID != key.ID || usage.Prompt != 10 || usage.Completion != 4 {
			t.Fatalf("unexpected usage for upstream key %d: prompt=%v completion=%v", usage.KeyID, usage.Prompt, usage.Completion)
		}
	}

	// The cold request exercises both stores. The fixture leaves persistence
	// workers stopped so only the proxy through usage enqueue is measured.
	initialCommands := env.mini.CommandCount()
	request()
	queries, commands := sql.count.Load(), env.mini.CommandCount()
	if queries == 0 || commands == initialCommands {
		t.Fatal("cold request did not exercise both stores")
	}
	queued := len(env.p.userChan)
	request()
	if got := env.mustGetCachedUser(t, user.ID).Requests; got != 2 {
		t.Fatalf("cached request count = %d, want 2", got)
	}
	if q, c := sql.count.Load()-queries, env.mini.CommandCount()-commands; q != 0 || c != 0 {
		t.Fatalf("warm request issued %d SQL statements and %d Redis commands", q, c)
	}
	if len(env.p.userChan) != queued {
		t.Fatal("warm request queued an extra user save")
	}
}
