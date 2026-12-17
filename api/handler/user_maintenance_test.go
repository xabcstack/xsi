package handler

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"

	"gorm.io/gorm"
)

func TestInactiveCleanupRechecksActivity(t *testing.T) {
	for _, active := range []string{"live", "pending", "database", "parent", "expired"} {
		t.Run(active, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			conf.SingleMode = active != "pending"
			parent := cacheRootForAuthenticatedUpdate(t, env)
			user := env.createUser(t, testUserSeed{
				name: "inactive", email: "inactive@example.com", pid: 1, oid: 1, dna: ".1.",
				updatedAt:     time.Now().AddDate(-2, 0, 0),
				creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: integrationTestFutureTime(1, 0)}},
			})
			env.mustUpdateRedisUser(t, env.mustGetUser(t, user.ID))
			switch active {
			case "live", "pending":
				env.cacheUser(user)
				env.p.updateUser(user)
			case "parent":
				// The stored count can lag. An intact DNA chain is required
				// even when the child is the only active account.
				env.createUser(t, testUserSeed{
					name: "activechild", email: "activechild@example.com",
					pid: user.ID, oid: 1, dna: fmt.Sprintf(".1.%d.", user.ID),
				})
			case "database":
				if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("updated_at", time.Now()).Error; err != nil {
					t.Fatal(err)
				}
			}
			env.p.cleanInactiveUsers()
			_, err := env.p.user.Get(user.ID)
			if active == "expired" {
				if !errors.Is(err, repo.ErrUserNotFound) {
					t.Fatalf("inactive account remains: %v", err)
				}
				if _, err := env.redis.GetUserByID(user.ID); !errors.Is(err, repo.ErrUserNotFound) {
					t.Fatalf("stale Redis account: %v", err)
				}
				if n := env.mustGetCachedUser(t, parent.ID).UserN; n != 0 {
					t.Fatalf("parent count %d", n)
				}
			} else if err != nil {
				t.Fatalf("protected account deleted: %v", err)
			}
		})
	}
}

func TestConfigRefreshUsesCommittedCredentials(t *testing.T) {
	for _, kind := range []string{"routing", "permissions", "parent count"} {
		t.Run(kind, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			conf.SingleMode = false
			root := cacheRootForAuthenticatedUpdate(t, env)
			user := env.createUser(t, testUserSeed{
				name: "rotateother", email: "rotateother@example.com", pid: 1, oid: 1, dna: ".1.", gear: 1,
				creditBalance: models.CreditBalance{{Amount: 200, Balance: 200, ExpiresAt: integrationTestFutureTime(1, 0)}},
			})
			if _, err := getUserByKeyErr(user.SecretKey, env.p); err != nil {
				t.Fatal(err)
			}
			peer := &ProxyHandler{user: env.p.user, local: env.p.local}
			newKey := testSecretKey("newcredential")
			confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
			req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, confirm)))
			req.Header.Set("Authorization", "Bearer "+user.SecretKey)
			rec := httptest.NewRecorder()
			rotateSelfKey(rec, req, peer)
			if rec.Code != http.StatusOK {
				t.Fatalf("rotate: %d", rec.Code)
			}
			// The SQL and Redis writes are visible before this gateway receives the notification.
			switch kind {
			case "routing":
				rec = performXConfRequest(t, env, root.SecretKey, `{"Gear":1,"ModelMapper":"gpt-5.5*=101"}`)
			case "permissions":
				rec = env.performUpdate(t, root.SecretKey, 1, `{"Scope":"descendants","Resources":"-*"}`)
			case "parent count":
				child := env.createUser(t, testUserSeed{name: "deleteme", email: "deleteme@example.com", pid: user.ID, oid: 1, dna: fmt.Sprintf(".1.%d.", user.ID)})
				rec = env.performDelete(t, root.SecretKey, child.ID)
			}
			if rec.Code != http.StatusOK {
				t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
			}
			if _, ok := getUserFromCache(user.SecretKey, env.p); ok {
				t.Error("obsolete local credential")
			}
			env.p.handleUserChange(UserChange{UserID: user.ID})
			if _, err := env.redis.GetUserByKey(user.SecretKey); err == nil {
				t.Error("obsolete Redis credential")
			}
			if _, err := env.redis.GetUserByKey(newKey); err != nil {
				t.Errorf("replacement credential missing: %v", err)
			}
		})
	}
}

func TestUpdateEmailUsesTransactionConnection(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	db, err := env.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// Release a blocked query on regression so the test fails promptly.
	unblock := time.AfterFunc(3*time.Second, func() {
		db.SetMaxOpenConns(2)
		_ = db.Ping()
	})
	defer unblock.Stop()
	before := db.Stats().WaitCount
	rec := env.performUpdate(t, root.SecretKey, 1, `{"Email":"different@example.com"}`)
	if db.Stats().WaitCount != before {
		t.Fatal("email update required an extra database connection")
	}
	if rec.Code != http.StatusOK || env.mustGetUser(t, 1).Email != "different@example.com" {
		t.Fatalf("email update failed: %d", rec.Code)
	}
}

func TestScopedPermissionsPreserveUnreadableAccount(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = false
	root := cacheRootForAuthenticatedUpdate(t, env)
	member := createCachedGearUser(t, env, root, "broken-cached-user", 1)
	key := fmt.Sprintf("XAI:user:%d", member.ID)
	if err := env.mini.Set(key, "null"); err != nil {
		t.Fatal(err)
	}
	rec := env.performUpdate(t, root.SecretKey, root.ID, `{"Scope":"descendants","Resources":"-*"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("unreadable baseline: %d %s", rec.Code, rec.Body.String())
	}
	if got, err := env.mini.Get(key); err != nil || got != "null" {
		t.Fatalf("replaced unreadable account: %v", err)
	}
	if len(env.mustGetUser(t, member.ID).Resources) != 0 || len(member.Resources) != 0 {
		t.Fatal("changed permissions after failed lookup")
	}
}

func TestChangeObserverCannotUndoConcurrentDisable(t *testing.T) {
	env, user := persistenceAccount(t, false)
	env.p.updateUser(user)
	env.p.deductUserCredit(user, 2)
	peer := env.mustGetUser(t, user.ID)
	// The administrator commits between our SQL read and publication.
	disabled := false
	err := env.db.Callback().Query().After("gorm:query").Register("test:concurrent-disable", func(tx *gorm.DB) {
		if disabled || tx.Statement.Table != "users" {
			return
		}
		disabled = true
		if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("status", false).Error; err != nil {
			t.Fatal(err)
		}
		peer.Status = false
		env.mustUpdateRedisUser(t, peer)
	})
	if err != nil {
		t.Fatal(err)
	}
	env.p.handleUserChange(UserChange{UserID: user.ID})
	remote, err := env.redis.GetUserByID(user.ID)
	if err != nil || !disabled || remote.Status {
		t.Fatalf("concurrent disable was overwritten: %v", err)
	}
	checkAccountTotals(t, remote, 1, 2, 998)
}
