package handler

import (
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gorm.io/gorm"

	"xsi/models"
)

func TestGetUserByKeyConcurrentColdLoad(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{name: "cold-key", email: "cold@example.org", pid: 1, oid: 1, dna: ".1."})
	var queries atomic.Int32
	if err := env.db.Callback().Query().Before("gorm:query").Register("count_user_loads", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			queries.Add(1)
		}
	}); err != nil {
		t.Fatal(err)
	}
	const clients = 32
	start := make(chan struct{})
	snapshots := make([]*models.User, clients)
	var wg sync.WaitGroup
	for i := range clients {
		wg.Go(func() {
			<-start
			got, err := getUserByKeyErr(user.SecretKey, env.p)
			if err != nil || got == nil || got.ID != user.ID {
				t.Errorf("lookup failed: %v", err)
				return
			}
			snapshots[i] = got
		})
	}
	close(start)
	wg.Wait()
	if got := queries.Load(); got != 1 {
		t.Fatalf("database reads = %d, want 1", got)
	}
	live, ok := getUserFromCacheByID(user.ID, env.p)
	if !ok {
		t.Fatal("no live user")
	}
	for _, snapshot := range snapshots {
		if snapshot == nil || snapshot == live || snapshot.ModelMapper["local"] != "" {
			t.Fatal("request snapshots are not independent")
		}
		snapshot.ModelMapper["local"] = "change"
	}
	if live.ModelMapper["local"] != "" {
		t.Fatal("snapshot modified live mapper")
	}
}

func TestGetUserByKeyRetainsLiveStateOnFirstAuthentication(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{name: "cached-id", email: "cached@example.org", pid: 1, oid: 1, dna: ".1."})
	env.mustUpdateRedisUser(t, env.mustGetUser(t, user.ID))
	live, ok := getMutableUserByID(user.ID, env.p)
	if !ok {
		t.Fatal("load by ID")
	}
	live.ModelMapper["alias"] = "resolved"
	live.LevelMapper["resolved"] = 3
	live.Requests++
	got, err := getUserByKeyErr(user.SecretKey, env.p)
	if err != nil {
		t.Fatal(err)
	}
	cached, _ := env.p.userCache.Load(user.ID)
	if cached != live || got.ModelMapper["alias"] != "resolved" || got.LevelMapper["resolved"] != 3 || got.Requests != 1 {
		t.Fatal("key lookup replaced live runtime state")
	}
}

func TestConcurrentUserRefreshAndSnapshot(t *testing.T) {
	const id = uint(28)
	const secret = "test-user-credential-for-refresh"
	next := &models.User{ID: id, PartialKey: invalidUserKey(secret), Level: 1, ModelMapper: models.ModelMapper{"alias": "model"}}
	p := &ProxyHandler{}
	live := cloneUserState(next)
	p.userCache.Store(id, live)
	p.rememberUserKey(secret, live)
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 250 {
			p.mergeUserChangeIntoLive(live, next, false, false)
		}
	})
	for range 250 {
		user, found := getUserByID(id, p)
		if !found || user.ID != id || user.ModelMapper["alias"] != "model" {
			t.Error("missing or incomplete ID snapshot")
			break
		}
		auth, found := getUserFromCache(secret, p)
		if !found || auth.ID != id || auth.ModelMapper["alias"] != "model" {
			t.Error("missing or incomplete authentication snapshot")
			break
		}
		auth.ModelMapper["alias"] = "local"
	}
	wg.Wait()
}

func TestLevelResetTimerReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &ProxyHandler{timers: make(map[string]map[uint]*time.Timer)}
		user := &models.User{ID: 28, Level: 1, VirtualLevel: 2}
		mu := p.getUserLock(user.ID)
		mu.Lock()
		p.scheduleLevelResetLocked(user, 0)
		// A callback that has already fired must respect its replacement.
		user.VirtualLevel = 3
		p.scheduleLevelResetLocked(user, 5*time.Second)
		mu.Unlock()
		synctest.Wait()
		mu.RLock()
		if user.VirtualLevel != 3 {
			t.Errorf("expired timer reset a newer level to %d", user.VirtualLevel)
		}
		mu.RUnlock()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		mu.RLock()
		defer mu.RUnlock()
		if user.VirtualLevel != user.Level || len(p.timers["user"]) != 0 {
			t.Error("replacement reset did not run")
		}
	})
}

func TestCachedUserActivityDoesNotRewriteEveryHit(t *testing.T) {
	env := newHandlerTestEnv(t)
	const id = uint(9)
	env.p.userCache.Store(id, &models.User{ID: id})
	synctest.Test(t, func(t *testing.T) {
		getUserFromCacheByID(id, env.p)
		first, ok := env.p.userTime.Load(id)
		if !ok || first != time.Now() {
			t.Fatal("missing initial activity")
		}
		time.Sleep(500 * time.Millisecond)
		getUserFromCacheByID(id, env.p)
		if next, _ := env.p.userTime.Load(id); next != first {
			t.Fatal("rewrote recent activity")
		}
		time.Sleep(500 * time.Millisecond)
		getUserFromCacheByID(id, env.p)
		if next, _ := env.p.userTime.Load(id); next != time.Now() {
			t.Fatal("did not refresh activity")
		}
	})
}

func TestColdCacheFillPreservesPeerUsage(t *testing.T) {
	for _, lookup := range []string{"id", "key"} {
		t.Run(lookup, func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			peer := env.mustGetUser(t, user.ID)
			peer.Requests, peer.CreditUsed = 1, 3
			peer.CreditBalance = models.UpdateBalance(peer.CreditBalance, -3, "Deduction")
			p := env.p
			if lookup == "id" {
				p.userCache.Delete(user.ID)
				if err := env.redis.DeleteUserArtifacts(user); err != nil {
					t.Fatal(err)
				}
				// Another gateway fills Redis while SQL is loading.
				if err := env.db.Callback().Query().After("gorm:query").Register("test:peer-cache-fill", func(*gorm.DB) {
					env.mustUpdateRedisUser(t, peer)
				}); err != nil {
					t.Fatal(err)
				}
				if _, ok := getUserByID(user.ID, p); !ok {
					t.Fatal("ID lookup failed")
				}
			} else {
				// The ID is already hot but the credential index is missing.
				p.updateUser(user)
				p.deductUserCredit(user, 2)
				p.keyToIDCache.Delete(user.SecretKey)
				env.mustUpdateRedisUser(t, peer)
				if err := env.redis.DelKeys("id:" + user.PartialKey); err != nil {
					t.Fatal(err)
				}
				if _, err := getUserByKeyErr(user.SecretKey, p); err != nil {
					t.Fatal(err)
				}
				if err := p.persistUserUsage(user.ID); err != nil {
					t.Fatal(err)
				}
			}
			remote, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if lookup == "id" {
				checkAccountTotals(t, remote, 1, 3, 997)
			} else {
				checkAccountTotals(t, remote, 2, 5, 995)
			}
		})
	}
}
