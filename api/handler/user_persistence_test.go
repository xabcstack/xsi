package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	miniredisserver "github.com/alicebob/miniredis/v2/server"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

func persistenceAccount(t *testing.T, single bool) (*handlerTestEnv, *models.User) {
	t.Helper()
	env := newHandlerTestEnv(t)
	conf.SingleMode = single
	env.p.usage = repo.NewUsage(single)
	oldSync := conf.SyncEnable
	conf.SyncEnable = false
	t.Cleanup(func() { conf.SyncEnable = oldSync })
	cacheRootForAuthenticatedUpdate(t, env)
	user := env.createUser(t, testUserSeed{
		name: "charged", email: "charged@example.com", pid: 1, oid: 1, dna: ".1.",
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, ExpiresAt: integrationTestFutureTime(6, 0)}},
	})
	env.cacheUser(user)
	env.mustUpdateRedisUser(t, user)
	return env, user
}

func testCharge(user *models.User) Usage {
	return Usage{
		XModel: "unit-unknown-model", YModel: "unit-unknown-model", User: cloneUserState(user),
		StatusCode: http.StatusOK, TrackBusinessQuota: true,
	}
}

func checkAccountTotals(t *testing.T, user *models.User, requests int64, used, balance float64) {
	t.Helper()
	if user.Requests != requests || !floatEquals(user.CreditUsed, used) || !floatEquals(models.CalculateBalance(user.CreditBalance), balance) {
		t.Fatalf("requests, used, balance = %d, %g, %g. Want %d, %g, %g", user.Requests, user.CreditUsed, models.CalculateBalance(user.CreditBalance), requests, used, balance)
	}
}

func TestManagementSaveConsumesLocalUsageOnce(t *testing.T) {
	for _, queued := range []bool{false, true} {
		t.Run(fmt.Sprintf("queued=%t", queued), func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			p := env.p
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			// Keep the first count in Redis and the next count plus both
			// charges local, matching the ordinary sampling interval.
			p.updateUser(user)
			if err := p.persistUserUsage((<-p.userChan).ID); err != nil {
				t.Fatal(err)
			}
			p.updateUser(user)
			charges := make(chan Usage, 2)
			for range 2 {
				u := testCharge(user)
				u.Date, u.Month = p.date, p.month
				charges <- u
			}
			close(charges)
			p.usageShardWorker(charges)
			if queued {
				p.SaveUserCache(p.date, p.month)
				if len(p.userChan) == 0 {
					t.Fatal("expected a queued save before the grant")
				}
			}
			grant := env.performUpdate(t, testSecretKey("root"), user.ID, `{"CreditGranted":10}`)
			if grant.Code != http.StatusOK {
				t.Fatalf("grant: %d %s", grant.Code, grant.Body.String())
			}
			// Drain the old queue after the admin write, then issue another
			// save and edit to expose any doubled usage copied back into SQL.
			startLifecyclePersistenceWorkers(t, p)
			if err := p.Checkpoint(ctx, p.date, p.month); err != nil {
				t.Fatal(err)
			}
			rename := env.performUpdate(t, user.SecretKey, user.ID, `{"Alias":"renamed"}`)
			if rename.Code != http.StatusOK {
				t.Fatalf("rename: %d %s", rename.Code, rename.Body.String())
			}
			p.handleUserChange(UserChange{UserID: user.ID})
			if err := p.Checkpoint(ctx, p.date, p.month); err != nil {
				t.Fatal(err)
			}
			remote, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			live, _ := getUserByID(user.ID, p)
			for _, account := range []*models.User{remote, live, env.mustGetUser(t, user.ID)} {
				checkAccountTotals(t, account, 2, 0.16, 1009.84)
			}
			for _, period := range []string{p.date, p.month} {
				used, requests := p.usage.GetUserUsageTotals(env.redis, user.ID, period)
				if requests != 2 || !floatEquals(used, .16) {
					t.Fatalf("usage %s = %d, %g", period, requests, used)
				}
			}
		})
	}
}

func isAccountWrite(cmd string, args []string, id uint) bool {
	key := fmt.Sprintf("XAI:user:%d", id)
	switch strings.ToLower(cmd) {
	case "set":
		return len(args) > 0 && args[0] == key
	case "eval", "evalsha":
		return len(args) > 2 && args[2] == key
	}
	return false
}

func TestSharedAccountRebasesConcurrentCharges(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCredit(user, 2)
	// A peer spends 3 after our worker has read the account. While the
	// write is stalled, this gateway also accepts another request costing 4.
	peer := env.mustGetUser(t, user.ID)
	peer.Alias = "peer"
	peer.Requests, peer.CreditUsed = 1, 3
	peer.CreditBalance = models.UpdateBalance(peer.CreditBalance, -3, "Deduction")
	raw, err := json.Marshal(peer)
	if err != nil {
		t.Fatal(err)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	env.mini.Server().SetPreHook(func(_ *miniredisserver.Peer, cmd string, args ...string) bool {
		if isAccountWrite(cmd, args, peer.ID) {
			once.Do(func() { close(started); <-resume })
		}
		return false
	})
	saved := make(chan error, 1)
	go func() { saved <- p.persistUserUsage(peer.ID) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(resume)
		t.Fatal("account save did not start")
	}
	err = env.mini.Set(fmt.Sprintf("XAI:user:%d", peer.ID), string(raw))
	p.updateUser(user)
	p.deductUserCredit(user, 4)
	close(resume)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if err := p.persistUserUsage(peer.ID); err != nil {
		t.Fatal(err)
	}
	got, err := env.redis.GetUserByID(peer.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, got, 3, 9, 991)
	checkAccountTotals(t, env.mustGetCachedUser(t, peer.ID), 3, 9, 991)
	if got.Alias != "peer" {
		t.Fatal("concurrent configuration was overwritten")
	}
}

func TestMemoryRequestsProceedDuringRedisSave(t *testing.T) {
	for _, single := range []bool{true, false} {
		t.Run(fmt.Sprintf("single=%t", single), func(t *testing.T) {
			env, user := persistenceAccount(t, single)
			p := env.p
			if err := p.mergeDailyUsageBaseline(p.date); err != nil {
				t.Fatal(err)
			}
			p.updateUser(user)
			p.deductUserCredit(user, 2)
			started, release := make(chan struct{}), make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			var first sync.Once
			env.mini.Server().SetPreHook(func(_ *miniredisserver.Peer, cmd string, args ...string) bool {
				if isAccountWrite(cmd, args, user.ID) {
					first.Do(func() { close(started); <-release })
				}
				return false
			})
			var wg sync.WaitGroup
			defer func() { resume(); wg.Wait() }()
			written := make(chan error, 1)
			wg.Go(func() { written <- p.persistUserUsage(user.ID) })
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("Redis save did not start")
			}
			request := make(chan *models.User, 1)
			wg.Go(func() {
				account, _ := getUserByKey(user.SecretKey, p)
				p.updateUser(account)
				p.deductUserCredit(account, 3)
				request <- account
			})
			select {
			case account := <-request:
				checkAccountTotals(t, account, 2, 5, 995)
			case <-time.After(time.Second):
				t.Fatal("warm request waited for background Redis write")
			}
			resume()
			if err := <-written; err != nil {
				t.Fatal(err)
			}
			if err := p.persistUserUsage(user.ID); err != nil {
				t.Fatal(err)
			}
			got, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			checkAccountTotals(t, got, 2, 5, 995)
		})
	}
}

func TestDeletedUserCannotBeRestoredByQueuedOrLateUsage(t *testing.T) {
	for _, single := range []bool{true, false} {
		t.Run(fmt.Sprintf("single=%t", single), func(t *testing.T) {
			env, user := persistenceAccount(t, single)
			p := env.p
			p.updateUser(user)
			p.deductUserCreditWithFunding(user, 3, models.FundingSourcePayg, true)
			late := testCharge(user)
			late.User.Requests = conf.StatsInterval * 10
			if rec := env.performDelete(t, testSecretKey("root"), user.ID); rec.Code != http.StatusOK {
				t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
			}
			startLifecyclePersistenceWorkers(t, p)
			p.usageChan <- late
			p.handleUserChange(UserChange{UserID: user.ID})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for range 2 {
				if err := p.Checkpoint(ctx, p.date, p.month); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := env.redis.GetUserByID(user.ID); !errors.Is(err, repo.ErrUserNotFound) {
				t.Fatalf("Redis user restored: %v", err)
			}
			if env.mini.Exists("XAI:id:" + user.PartialKey) {
				t.Fatal("deleted key restored")
			}
			if _, ok := p.userCache.Load(user.ID); ok {
				t.Fatal("deleted user in memory")
			}
			if _, err := p.user.Get(user.ID); !errors.Is(err, repo.ErrUserNotFound) {
				t.Fatalf("SQL user restored: %v", err)
			}
			keys, err := env.mini.HKeys("XAI:Usage")
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range keys {
				if strings.HasPrefix(key, fmt.Sprintf("%d:", user.ID)) {
					t.Fatalf("orphan usage: %s", key)
				}
			}
		})
	}
}

func TestUsageRetryAfterPartialRedisPipelineFailure(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCredit(user, 3)
	// SET succeeds, then ZADD fails. Replaying the delta would charge twice.
	if err := env.redis.Set("UserUpdated", "wrong-type"); err != nil {
		t.Fatal(err)
	}
	if err := p.persistUserUsage(user.ID); err == nil {
		t.Fatal("expected index write failure")
	}
	env.mini.Del("XAI:UserUpdated")
	p.deductUserCredit(user, 4)
	if err := p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	remote, err := env.redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, remote, 1, 7, 993)
}

func TestSharedGrantBeforeNotification(t *testing.T) {
	for _, action := range []string{"suspend", "retry"} {
		t.Run(action, func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			p := env.p
			// Local (1 + .08) + .08 and shared 1 + (.08 + .08) differ
			// by one floating-point step despite the identical charges.
			other := env.mustGetUser(t, user.ID)
			other.CreditUsed = 1
			other.CreditBalance[0].Balance = .15
			env.cacheUser(other)
			for range 2 {
				p.updateUser(user)
				p.deductUserCreditWithFunding(user, .08, models.FundingSourcePayg, false)
			}

			// A different gateway granted new subscription credit and edited
			// the account, but its notification has not arrived here yet.
			other.Alias = "granted"
			other.CreditBalance = append(other.CreditBalance, models.Credit{
				Balance: 10, Amount: 10, Reference: "[SUB] grant", ExpiresAt: integrationTestFutureTime(1, 0),
			})
			if err := p.user.UpdateUser(other); err != nil {
				t.Fatal(err)
			}
			env.mustUpdateRedisUser(t, other)

			switch action {
			case "suspend":
				p.suspendUser(user, -.01)
				if user.Suspended || env.mustGetUser(t, user.ID).Suspended {
					t.Fatal("grant was ignored when deciding suspension")
				}
			case "retry":
				if err := env.redis.Set("UserUpdated", "wrong-type"); err != nil {
					t.Fatal(err)
				}
				if err := p.persistUserUsage(user.ID); err == nil {
					t.Fatal("expected index write failure")
				}
				env.mini.Del("XAI:UserUpdated")
			}
			checkAccountTotals(t, env.mustGetCachedUser(t, user.ID), 2, 1.16, 9.99)
			p.deductUserCreditWithFunding(user, 2, models.FundingSourcePayg, false)
			if err := p.persistUserUsage(user.ID); err != nil {
				t.Fatal(err)
			}
			p.handleUserChange(UserChange{UserID: user.ID})
			remote, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, account := range []*models.User{remote, env.mustGetCachedUser(t, user.ID)} {
				checkAccountTotals(t, account, 2, 3.16, 7.99)
				if account.Alias != other.Alias || account.Suspended || models.CalculateFundingBalance(account.CreditBalance, models.FundingSourceSubscription) != 10 {
					t.Fatal("grant, config or funding source lost before notification")
				}
			}
		})
	}
}

func TestSuspensionReadFailureKeepsPendingUsage(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCredit(user, 1001)
	env.mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "get") && args[0] == fmt.Sprintf("XAI:user:%d", user.ID) {
			peer.WriteError("ERR transient user lookup failure")
			return true
		}
		return false
	})
	p.suspendUser(user, -1)
	env.mini.Server().SetPreHook(nil)
	if user.Suspended || env.mustGetUser(t, user.ID).Suspended {
		t.Fatal("suspended account without a confirmed balance")
	}
	if err := p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, env.mustGetUser(t, user.ID), 1, 1001, -1)
}

func TestMergeUsageRoundingDoesNotHideSmallCharges(t *testing.T) {
	now := time.Now()
	user := &models.User{CreditUsed: 1.16, UpdatedAt: now}
	old := &models.User{CreditUsed: 1.1600000000000001, UpdatedAt: now.Add(-time.Second)}
	if mergeUsageFromRedis(user, old) {
		t.Fatal("older snapshot won a rounding tie")
	}
	user.CreditUsed, old.CreditUsed = 0, 1e-10
	if !mergeUsageFromRedis(user, old) || user.CreditUsed != old.CreditUsed {
		t.Fatal("dropped a small charge")
	}
}

// The other gateway granted credit using the shared baseline. Our local
// increments must be applied to that balance, including their funding source.
func TestSharedGrantDuringPendingUsage(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCreditWithFunding(user, 7, models.FundingSourcePayg, false)
	other := env.mustGetUser(t, user.ID)
	other.CreditBalance = append(other.CreditBalance, models.Credit{Balance: 10, Amount: 10, Reference: "[SUB] grant", ExpiresAt: integrationTestFutureTime(1, 0)})
	if err := p.user.UpdateUser(other); err != nil {
		t.Fatal(err)
	}
	env.mustUpdateRedisUser(t, other)
	p.handleUserChange(UserChange{UserID: user.ID})
	if err := p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	remote, err := env.redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	live, _ := getUserByID(user.ID, p)
	for _, u := range []*models.User{remote, live} {
		checkAccountTotals(t, u, 1, 7, 1003)
		if models.CalculateFundingBalance(u.CreditBalance, models.FundingSourceSubscription) != 10 {
			t.Fatal("consumption hit the new subscription")
		}
	}
}

func TestRemoteDeletionBeforeInvalidation(t *testing.T) {
	for _, action := range []string{"save", "suspend"} {
		t.Run(action, func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			p := env.p
			p.updateUser(user)
			p.deductUserCredit(user, 1001)
			if err := p.user.Delete(user.ID); err != nil {
				t.Fatal(err)
			}
			if err := env.redis.DeleteUserArtifacts(user); err != nil {
				t.Fatal(err)
			}
			if action == "suspend" {
				p.suspendUser(user, -1)
			} else if err := p.persistUserUsage(user.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := env.redis.GetUserByID(user.ID); !errors.Is(err, repo.ErrUserNotFound) {
				t.Fatalf("Redis user restored: %v", err)
			}
			if _, err := p.user.Get(user.ID); !errors.Is(err, repo.ErrUserNotFound) {
				t.Fatalf("SQL user restored: %v", err)
			}
			if _, ok := p.userCache.Load(user.ID); ok {
				t.Fatal("deleted user still cached")
			}
		})
	}
}

func TestMultiNodeConfigWritesPreserveSharedUsage(t *testing.T) {
	for _, edit := range []string{"routing", "permissions", "parent"} {
		t.Run(edit, func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			// Our cache predates two requests saved by another gateway.
			shared := env.mustGetUser(t, user.ID)
			shared.Requests, shared.CreditUsed = 2, 0.16
			shared.CreditBalance = models.UpdateBalance(shared.CreditBalance, -0.16, "Deduction")
			shared.UpdatedAt = time.Now()
			env.mustUpdateRedisUser(t, shared)
			env.p.updateUser(user)
			env.p.deductUserCredit(user, 3)
			switch edit {
			case "routing":
				rec := performXConfRequest(t, env, testSecretKey("root"), `{"Gear":1,"ModelMapper":"gpt-5.5*=101"}`)
				if rec.Code != http.StatusOK {
					t.Fatalf("routing: %d %s", rec.Code, rec.Body.String())
				}
			case "permissions":
				rec := env.performUpdate(t, testSecretKey("root"), 1, `{"Scope":"descendants","Resources":"-*"}`)
				if rec.Code != http.StatusOK {
					t.Fatalf("permissions: %d %s", rec.Code, rec.Body.String())
				}
			case "parent":
				rec := env.performUpdate(t, testSecretKey("root"), user.ID, `{"Alias":"shared"}`)
				if rec.Code != http.StatusOK {
					t.Fatalf("alias: %d %s", rec.Code, rec.Body.String())
				}
			}
			if err := env.p.persistUserUsage(user.ID); err != nil {
				t.Fatal(err)
			}
			remote, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			checkAccountTotals(t, remote, 3, 3.16, 996.84)
			checkAccountTotals(t, env.mustGetCachedUser(t, user.ID), 3, 3.16, 996.84)
		})
	}
}

func TestChangeObserverDoesNotOverwritePeerSettlement(t *testing.T) {
	for _, state := range []string{"cached", "missing"} {
		t.Run(state, func(t *testing.T) {
			env, user := persistenceAccount(t, false)
			p := env.p
			if state == "missing" {
				env.mini.Del(fmt.Sprintf("XAI:user:%d", user.ID))
			}
			p.handleUserChangeWithObserver(UserChange{UserID: user.ID}, func() {
				// Another subscriber settles its pending usage after our read.
				user.Requests, user.CreditUsed = 2, .16
				user.CreditBalance = models.UpdateBalance(user.CreditBalance, -.16, "Deduction")
				user.UpdatedAt = time.Now()
				env.mustUpdateRedisUser(t, user)
			})
			remote, err := env.redis.GetUserByID(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			checkAccountTotals(t, remote, 2, .16, 999.84)
			p.handleUserChangeWithObserver(UserChange{UserID: user.ID, Settled: true}, nil)
			checkAccountTotals(t, env.mustGetCachedUser(t, user.ID), 2, .16, 999.84)
		})
	}
}

func TestChangeObserverRebasesPendingCharges(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCredit(user, 2)
	p.handleUserChangeWithObserver(UserChange{UserID: user.ID}, func() {
		peer := env.mustGetUser(t, user.ID)
		peer.Requests, peer.CreditUsed = 1, 3
		peer.CreditBalance = models.UpdateBalance(peer.CreditBalance, -3, "Deduction")
		peer.UpdatedAt = time.Now()
		env.mustUpdateRedisUser(t, peer)
	})
	if err := p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	remote, err := env.redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, remote, 2, 5, 995)
	checkAccountTotals(t, env.mustGetCachedUser(t, user.ID), 2, 5, 995)
}

func TestChangeObserverAppliesConfigDuringRedisFailure(t *testing.T) {
	env, user := persistenceAccount(t, false)
	p := env.p
	p.updateUser(user)
	p.deductUserCredit(user, 2)
	if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("status", false).Error; err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("XAI:user:%d", user.ID)
	env.mini.Server().SetPreHook(func(peer *miniredisserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "get") && args[0] == key {
			peer.WriteError("ERR read unavailable")
			return true
		}
		return false
	})
	p.handleUserChange(UserChange{UserID: user.ID})
	env.mini.Server().SetPreHook(nil)
	if env.mustGetCachedUser(t, user.ID).Status {
		t.Fatal("disabled account remained active locally")
	}
	remote, err := env.redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, remote, 0, 0, 1000)
	// The peer completes its configuration write before this gateway retries.
	env.mustUpdateRedisUser(t, env.mustGetUser(t, user.ID))
	if err := p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	remote, err = env.redis.GetUserByID(user.ID)
	if err != nil || remote.Status {
		t.Fatalf("lost disabled status during recovery: %v", err)
	}
	checkAccountTotals(t, remote, 1, 2, 998)
}

// Two Redis commits are ordered, but their SQL writes can arrive in reverse
// order. A count may be saved before the charge for that same request.
func TestSharedAccountLateSQLSnapshot(t *testing.T) {
	env, user := persistenceAccount(t, false)
	save := func(count int64, used float64) {
		t.Helper()
		balance := models.UpdateBalance(cloneUserState(user).CreditBalance, -used, "Deduction")
		if err := env.p.user.UpdateUsage(user.ID, balance, used, count); err != nil {
			t.Fatal(err)
		}
	}
	save(2, 5)
	save(1, 2)
	save(2, 2)
	checkAccountTotals(t, env.mustGetUser(t, user.ID), 2, 5, 995)
}

func TestSharedAccountLateSQLSnapshotAfterGrant(t *testing.T) {
	env, user := persistenceAccount(t, false)
	// The usage worker committed Redis, then the parent granted credit
	// before the worker's SQL update reached the database.
	env.p.updateUser(user)
	env.p.deductUserCredit(user, 5)
	if err := env.p.persistUserUsage(user.ID); err != nil {
		t.Fatal(err)
	}
	stale, err := env.redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	grant := env.performUpdate(t, testSecretKey("root"), user.ID, `{"CreditGranted":10}`)
	if grant.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", grant.Code, grant.Body.String())
	}
	checkAccountTotals(t, env.mustGetUser(t, user.ID), 1, 5, 1005)
	if err := env.p.user.UpdateUsage(user.ID, stale.CreditBalance, stale.CreditUsed, stale.Requests); err != nil {
		t.Fatal(err)
	}
	checkAccountTotals(t, env.mustGetUser(t, user.ID), 1, 5, 1005)
}

func TestExpiredSubscriptionCleanupAtUnchangedUsage(t *testing.T) {
	for _, single := range []bool{true, false} {
		t.Run(fmt.Sprintf("single=%t", single), func(t *testing.T) {
			env, user := persistenceAccount(t, single)
			row := env.mustGetUser(t, user.ID)
			row.CreditBalance = append(row.CreditBalance, models.Credit{
				Reference: "[SUB] expired", Amount: 10, Balance: 10, ExpiresAt: time.Now().Add(-time.Hour),
			})
			if err := env.p.user.UpdateUser(row); err != nil {
				t.Fatal(err)
			}
			if single {
				env.cacheUser(row)
				if err := env.p.SaveUserCacheContext(t.Context(), env.p.date, env.p.month); err != nil {
					t.Fatal(err)
				}
			} else {
				env.p.userCache.Delete(row.ID)
				if err := env.redis.DeleteUserArtifacts(row); err != nil {
					t.Fatal(err)
				}
				env.p.handleUserChange(UserChange{UserID: row.ID})
			}
			got := env.mustGetUser(t, row.ID)
			checkAccountTotals(t, got, 0, 0, 1000)
			if len(got.CreditBalance) != 1 {
				t.Fatal("expired subscription persisted at unchanged usage")
			}
		})
	}
}
