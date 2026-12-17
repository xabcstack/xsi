package handler

import (
	"encoding/json"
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

func (env *handlerTestEnv) performNews(t *testing.T, method, actorKey, path string) *httptest.ResponseRecorder {
	t.Helper()
	var body *strings.Reader
	if method == http.MethodPost {
		body = strings.NewReader(`{"Title":"notice","Content":"tenant scoped"}`)
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)
	return rec
}

// newTenantOwner seeds a self-registered tenant owner as multi-tenant sign-up
// creates it: a child of root in the DNA tree that owns its tenant (OID == ID).
func newTenantOwner(t *testing.T, env *handlerTestEnv, name string) *models.User {
	t.Helper()
	owner := env.createUser(t, testUserSeed{
		name: name, email: name + "@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	owner.OID = owner.ID
	if err := env.db.Model(&models.User{}).Where("id = ?", owner.ID).Update("oid", owner.ID).Error; err != nil {
		t.Fatalf("failed to mark %s as tenant owner: %v", name, err)
	}
	return owner
}

func newTenantChild(t *testing.T, env *handlerTestEnv, name string, owner *models.User) *models.User {
	t.Helper()
	return env.createUser(t, testUserSeed{
		name: name, email: name + "@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
}

func cacheTenantUsers(t *testing.T, env *handlerTestEnv, users ...*models.User) {
	t.Helper()
	for _, user := range users {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}
}

// A tenant owner manages its own DNA subtree only; numeric IDs and DNA groups
// of another tenant, and root itself, are refused, while root still reaches
// every tenant.
func TestTenantOwnerCannotManageAnotherTenant(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	ownerA := newTenantOwner(t, env, "tenant-scope-a")
	ownerB := newTenantOwner(t, env, "tenant-scope-b")
	childA := newTenantChild(t, env, "tenant-scope-a-child", ownerA)
	childB := newTenantChild(t, env, "tenant-scope-b-child", ownerB)
	cacheTenantUsers(t, env, ownerA, ownerB, childA, childB)

	for _, target := range []*models.User{ownerB, childB, env.mustGetUser(t, 1)} {
		if rec := env.performUpdate(t, ownerA.SecretKey, target.ID, `{"Alias":"hijacked"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("expected cross-tenant update of user %d to be 403, got %d: %s", target.ID, rec.Code, rec.Body.String())
		}
		if rec := env.performDelete(t, ownerA.SecretKey, target.ID); rec.Code != http.StatusForbidden {
			t.Fatalf("expected cross-tenant delete of user %d to be 403, got %d: %s", target.ID, rec.Code, rec.Body.String())
		}
		if got := env.mustGetUser(t, target.ID); got.Alias != target.Alias || !got.Status {
			t.Fatalf("cross-tenant requests changed user %d: alias=%q status=%v", target.ID, got.Alias, got.Status)
		}
	}

	foreignNews := []string{
		fmt.Sprintf("/x-news/%d", childB.ID),
		fmt.Sprintf("/x-news/.1.%d.", ownerB.ID),
		"/x-news/.1.",
		"/x-news/1",
	}
	for _, path := range foreignNews {
		if rec := env.performNews(t, http.MethodPost, ownerA.SecretKey, path); rec.Code != http.StatusForbidden {
			t.Fatalf("expected cross-tenant news create %s to be 403, got %d: %s", path, rec.Code, rec.Body.String())
		}
		if rec := env.performNews(t, http.MethodDelete, ownerA.SecretKey, path); rec.Code != http.StatusForbidden {
			t.Fatalf("expected cross-tenant news delete %s to be 403, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	if rec := env.performUpdate(t, ownerA.SecretKey, childA.ID, `{"Alias":"tenant-a-renamed"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected owner to update its descendant, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := env.mustGetUser(t, childA.ID); got.Alias != "tenant-a-renamed" {
		t.Fatalf("expected descendant alias update, got %q", got.Alias)
	}
	for _, path := range []string{fmt.Sprintf("/x-news/%d", childA.ID), fmt.Sprintf("/x-news/.1.%d.", ownerA.ID)} {
		if rec := env.performNews(t, http.MethodPost, ownerA.SecretKey, path); rec.Code != http.StatusOK {
			t.Fatalf("expected owner news create %s to succeed, got %d: %s", path, rec.Code, rec.Body.String())
		}
		if rec := env.performNews(t, http.MethodDelete, ownerA.SecretKey, path); rec.Code != http.StatusOK {
			t.Fatalf("expected owner news delete %s to succeed, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	if rec := env.performUpdate(t, testSecretKey("root"), childB.ID, `{"Alias":"root-renamed"}`); rec.Code != http.StatusOK {
		t.Fatalf("expected root to update any tenant, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := env.mustGetUser(t, childB.ID); got.Alias != "root-renamed" {
		t.Fatalf("expected root alias update, got %q", got.Alias)
	}

	if rec := env.performDelete(t, ownerA.SecretKey, childA.ID); rec.Code != http.StatusOK {
		t.Fatalf("expected owner to delete its descendant, got %d: %s", rec.Code, rec.Body.String())
	}
}

// Management reaches descendants only, so no account, root included, can
// delete itself and orphan its subtree.
func TestTenantAccountsCannotDeleteThemselves(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := newTenantOwner(t, env, "tenant-self-delete")
	cacheTenantUsers(t, env, owner)

	for _, actor := range []struct {
		key string
		id  uint
	}{{owner.SecretKey, owner.ID}, {testSecretKey("root"), 1}} {
		if rec := env.performDelete(t, actor.key, actor.id); rec.Code != http.StatusForbidden {
			t.Fatalf("expected self delete of user %d to be 403, got %d: %s", actor.id, rec.Code, rec.Body.String())
		}
		if got := env.mustGetUser(t, actor.id); got == nil || !got.Status {
			t.Fatalf("user %d must survive its own delete request: %#v", actor.id, got)
		}
	}
}

// The database assigns the ID and the service keeps the counters, so a new
// account can never take over the ID, and with it the leftover state, of a
// deleted one.
func TestAddUserIgnoresServerManagedFields(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	rec := env.performAdd(t, testSecretKey("root"), `{"Email":"chosen-id@example.com","CreditGranted":10,"ID":77777,"UserN":5,"Requests":9,"CreditUsed":3,"CreatedAt":"2000-01-01T00:00:00Z","UpdatedAt":"2000-01-01T00:00:00Z"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected add user to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		User struct {
			ID uint
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if response.User.ID == 0 || response.User.ID == 77777 {
		t.Fatalf("expected a database-assigned ID, got %d", response.User.ID)
	}
	if taken, err := env.p.user.Get(77777); err == nil && taken != nil {
		t.Fatalf("client-chosen ID 77777 was inserted: %#v", taken)
	}

	got := env.mustGetUser(t, response.User.ID)
	if got.UserN != 0 || got.Requests != 0 || got.CreditUsed != 0 {
		t.Fatalf("server-managed counters came from the request: UserN=%d Requests=%d CreditUsed=%v", got.UserN, got.Requests, got.CreditUsed)
	}
	if hourAgo := time.Now().Add(-time.Hour); got.CreatedAt.Before(hourAgo) || got.UpdatedAt.Before(hourAgo) {
		t.Fatalf("timestamps came from the request: CreatedAt=%v UpdatedAt=%v", got.CreatedAt, got.UpdatedAt)
	}
}

// /x-info is an owner endpoint over its own tenant (OID == ID). root keeps
// to the same rule: it reads its own tenant's accounts, not another tenant's.
func TestTenantInfoStaysInsideTheTenant(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	root := env.mustGetUser(t, 1)
	rootMember := createCachedGearUser(t, env, root, "tenant-info-root-member", 1)
	ownerA := newTenantOwner(t, env, "tenant-info-a")
	ownerB := newTenantOwner(t, env, "tenant-info-b")
	childA := newTenantChild(t, env, "tenant-info-a-child", ownerA)
	childB := newTenantChild(t, env, "tenant-info-b-child", ownerB)
	cacheTenantUsers(t, env, ownerA, ownerB, childA, childB)

	info := func(actorKey string, targetID uint) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/x-info?u=%d", targetID), nil)
		req.Header.Set("Authorization", "Bearer "+actorKey)
		rec := httptest.NewRecorder()
		KeysHandler(env.p)(rec, req)
		return rec
	}
	rootKey := testSecretKey("root")
	for _, c := range []struct {
		key    string
		target uint
		status int
	}{
		{rootKey, rootMember.ID, http.StatusOK},
		{ownerA.SecretKey, childA.ID, http.StatusOK},
		{ownerA.SecretKey, ownerA.ID, http.StatusOK},
		{rootKey, childB.ID, http.StatusNotFound},
		{rootKey, ownerA.ID, http.StatusNotFound},
		{ownerA.SecretKey, childB.ID, http.StatusNotFound},
		{ownerA.SecretKey, ownerB.ID, http.StatusNotFound},
		{ownerA.SecretKey, 1, http.StatusNotFound},
	} {
		if rec := info(c.key, c.target); rec.Code != c.status {
			t.Fatalf("info on user %d: expected %d, got %d: %s", c.target, c.status, rec.Code, rec.Body.String())
		}
	}
}

// A member that becomes active while its owner's configuration is being pushed
// keeps its usage: each member is resolved right before it is updated, so the
// sweep never writes an older snapshot over the live account.
func TestTenantConfigKeepsUsageArrivingDuringTheSweep(t *testing.T) {
	env := newHandlerTestEnv(t)

	root := cacheRootForAuthenticatedUpdate(t, env)
	first := createCachedGearUser(t, env, root, "tenant-sweep-first", 0)
	second := env.createUser(t, testUserSeed{
		name: "tenant-sweep-second", email: "tenant-sweep-second@example.com", pid: 1, oid: 1, dna: ".1.",
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(1, 0, 0)}},
	})
	env.mustUpdateRedisUser(t, second)

	// When the first member is saved, the second one starts serving requests.
	arrived := false
	if err := env.db.Callback().Update().After("gorm:update").Register("test:usage-arrives", func(tx *gorm.DB) {
		saved, ok := tx.Statement.Dest.(*models.User)
		if !ok || saved.ID != first.ID || arrived {
			return
		}
		arrived = true
		live := env.cacheUser(second)
		live.CreditUsed, live.Requests = 7, 9
		live.CreditBalance[0].Balance = 93
		env.mustUpdateRedisUser(t, live)
	}); err != nil {
		t.Fatalf("failed to register update callback: %v", err)
	}

	if rec := performXConfRequest(t, env, root.SecretKey, `{"ModelLimits":{"gpt-5.5":{"rpm":7}}}`); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !arrived {
		t.Fatal("the first member was never saved")
	}
	got := env.mustGetCachedUser(t, second.ID)
	if got.CreditUsed != 7 || got.Requests != 9 || models.CalculateBalance(got.CreditBalance) != 93 {
		t.Fatalf("usage was rolled back: CreditUsed=%v Requests=%v Balance=%v", got.CreditUsed, got.Requests, models.CalculateBalance(got.CreditBalance))
	}
	if got.ModelLimits["gpt-5.5"].RPM != 7 {
		t.Fatalf("the live member did not get the new limits: %#v", got.ModelLimits)
	}
}

// An owner's configuration reaches the accounts of its own tenant only, in both
// directions: root's settings never rewrite another tenant's accounts, and a
// tenant owner's never reach root's.
func TestTenantConfigReachesOnlyItsOwnMembers(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	root := cacheRootForAuthenticatedUpdate(t, env)
	rootMember := createCachedGearUser(t, env, root, "tenant-cfg-root-member", 0)
	owner := newTenantOwner(t, env, "tenant-cfg-owner")
	member := newTenantChild(t, env, "tenant-cfg-member", owner)
	if err := env.db.Model(&models.User{}).Where("id = ?", member.ID).Update("gear", 0).Error; err != nil {
		t.Fatalf("failed to set gear 0 for user %d: %v", member.ID, err)
	}
	member.Gear = 0
	cacheTenantUsers(t, env, owner, member)

	for _, body := range []string{
		`{"ModelMapper":"gpt-5.5*=101"}`,
		`{"ModelLimits":{"gpt-5.5":{"rpm":7}}}`,
		`{"Gear":0,"LevelMapper":"gpt-*=1"}`,
	} {
		if rec := performXConfRequest(t, env, root.SecretKey, body); rec.Code != http.StatusOK {
			t.Fatalf("root %s: expected 200, got %d: %s", body, rec.Code, rec.Body.String())
		}
	}
	got := env.mustGetCachedUser(t, rootMember.ID)
	if got.ModelMapper["gpt-5.5*"] != "101" || got.ModelLimits["gpt-5.5"].RPM != 7 || got.LevelMapper["gpt-*"] != 1 {
		t.Fatalf("root settings must reach its own member: mapper=%#v limits=%#v levels=%#v", got.ModelMapper, got.ModelLimits, got.LevelMapper)
	}
	got = env.mustGetCachedUser(t, member.ID)
	if _, ok := got.ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("root model mapper leaked into another tenant: %#v", got.ModelMapper)
	}
	if _, ok := got.ModelLimits["gpt-5.5"]; ok {
		t.Fatalf("root model limits leaked into another tenant: %#v", got.ModelLimits)
	}
	if _, ok := got.LevelMapper["gpt-*"]; ok {
		t.Fatalf("root level mapper leaked into another tenant: %#v", got.LevelMapper)
	}

	if rec := performXConfRequest(t, env, owner.SecretKey, `{"ModelMapper":"gpt-5.5*=202"}`); rec.Code != http.StatusOK {
		t.Fatalf("tenant owner model mapper: expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := env.mustGetCachedUser(t, member.ID).ModelMapper["gpt-5.5*"]; got != "202" {
		t.Fatalf("tenant owner model mapper must reach its member, got %q", got)
	}
	if got := env.mustGetCachedUser(t, rootMember.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("tenant owner model mapper reached root's member, got %q", got)
	}
}

// A management list is a read of the selected subtree, including inactive
// accounts. It must not load every cold row into the proxy's live user cache.
func TestTenantListsReadSnapshotsWithoutWarmingColdAccounts(t *testing.T) {
	env := newHandlerTestEnv(t)
	owner := newTenantOwner(t, env, "list-owner")
	env.cacheUser(owner)
	live := newTenantChild(t, env, "list-live", owner)
	remote := newTenantChild(t, env, "list-redis", owner)
	cold := newTenantChild(t, env, "list-cold", owner)
	grandchild := env.createUser(t, testUserSeed{
		name: "list-grandchild", email: "list-grandchild@example.com", oid: owner.ID,
		pid: cold.ID, dna: fmt.Sprintf("%s%d.", cold.DNA, cold.ID),
	})
	newTenantChild(t, env, "list-foreign", newTenantOwner(t, env, "list-foreign-owner"))

	live.Requests, remote.Requests = 5, 7
	env.mustUpdateRedisUser(t, live)
	env.mustUpdateRedisUser(t, remote)
	cached := env.cacheUser(live)
	cached.Requests = 9

	queries := 0
	if err := env.db.Callback().Query().After("gorm:query").Register("test:user-list-reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			queries++
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path       string
		wantIDs    []uint
		maxQueries int
	}{
		{"/x-users", []uint{live.ID, remote.ID, cold.ID}, 2},
		{"/x-dna", []uint{live.ID, remote.ID, cold.ID, grandchild.ID}, 4},
	} {
		queries = 0
		rec := env.performUsersGet(t, owner.SecretKey, fmt.Sprintf("%s?size=%d", tc.path, repo.MaxRecords+1))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Per-Page"); got != fmt.Sprint(repo.MaxRecords) {
			t.Errorf("%s page size header = %q, want %d", tc.path, got, repo.MaxRecords)
		}
		var users []models.User
		if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
			t.Fatal(err)
		}
		if len(users) != len(tc.wantIDs) || rec.Header().Get("X-Total-Count") != fmt.Sprint(len(tc.wantIDs)) {
			t.Fatalf("%s returned %d users and total %q", tc.path, len(users), rec.Header().Get("X-Total-Count"))
		}
		for i, user := range users {
			if user.ID != tc.wantIDs[i] || user.Requests != []int64{9, 7, 0, 0}[i] || user.VirtualLevel != user.Level {
				t.Errorf("%s[%d]: id=%d requests=%d level=%d virtual=%d", tc.path, i, user.ID, user.Requests, user.Level, user.VirtualLevel)
			}
			if user.SecretKey != "*" || user.PublicKey != "*" || user.PartialKey != "*" || user.EncryptionKey != "*" {
				t.Errorf("%s: unmasked key on account %d", tc.path, user.ID)
			}
		}
		if queries > tc.maxQueries {
			t.Errorf("%s ran %d SQL queries, want at most %d", tc.path, queries, tc.maxQueries)
		}
		if _, ok := getUserFromCacheByID(cold.ID, env.p); ok || cached.SecretKey != live.SecretKey {
			t.Errorf("%s modified the live cache", tc.path)
		}
	}
}

func TestTenantBatchSelectionAndRowLocks(t *testing.T) {
	env := newHandlerTestEnv(t)
	owner := newTenantOwner(t, env, "batch-owner")
	first := newTenantChild(t, env, "batch-first", owner)
	second := newTenantChild(t, env, "batch-second", owner)
	other := newTenantOwner(t, env, "batch-other")
	queries := 0
	if err := env.db.Callback().Query().After("gorm:query").Register("test:batch-queries", func(tx *gorm.DB) {
		queries++
	}); err != nil {
		t.Fatal(err)
	}

	// Selection order controls allocation priority. Lock order is always by ID.
	ids, err := resolveBatchCreditTargets(env.p, owner, batchCreditRequest{
		IDs: []uint{first.ID, 0, first.ID, other.ID, second.ID, owner.ID}, Order: "desc",
	})
	if err != nil || len(ids) != 2 || ids[0] != second.ID || ids[1] != first.ID {
		t.Fatalf("unexpected credit targets %v: %v", ids, err)
	}
	if queries != 1 {
		t.Fatalf("selection ran %d queries, want one", queries)
	}
	queries = 0
	err = env.p.user.WithUsersLockTx([]uint{second.ID, 0, first.ID, second.ID, 9999}, func(_ *gorm.DB, locked map[uint]*models.User) error {
		if len(locked) != 2 || locked[first.ID] == nil || locked[second.ID] == nil {
			t.Fatal("unexpected rows in lock set")
		}
		if locked[first.ID].Name != first.Name || locked[second.ID].Name != second.Name {
			t.Fatal("locked rows do not match their IDs")
		}
		return nil
	})
	if err != nil || queries != 1 {
		t.Fatalf("lock ran %d queries, want one: %v", queries, err)
	}
}

func TestTenantRootNeverCountsItselfAsADirectChild(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	if root.PID != root.ID {
		t.Fatal("fixture must match a self-parented root")
	}
	checkCount := func(want int64) {
		t.Helper()
		if got, err := env.p.user.CountByPID(root.ID); err != nil || got != want {
			t.Fatalf("direct children = %d, want %d: %v", got, want, err)
		}
		if got := env.mustGetUser(t, root.ID).UserN; got != want {
			t.Fatalf("root.UserN = %d, want %d", got, want)
		}
	}
	checkCount(0)
	rec := env.performAdd(t, root.SecretKey, `{"Name":"direct-child","Email":"direct-child@example.com","CreditGranted":5}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	checkCount(1)
	rec = env.performUsersGet(t, root.SecretKey, "/x-users?page=1&size=1")
	var users []models.User
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatal(err)
	}
	if rec.Header().Get("X-Total-Count") != "1" || len(users) != 1 || users[0].Name != "direct-child" {
		t.Fatalf("expected only the new child, got %d users and total %q", len(users), rec.Header().Get("X-Total-Count"))
	}
	if rec := env.performDelete(t, root.SecretKey, users[0].ID); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	checkCount(0)
}

// Change state after authentication but before acquiring account locks.
type beforeBodyRead struct {
	*strings.Reader
	change func()
}

func (r *beforeBodyRead) Read(buf []byte) (int, error) {
	if r.change != nil {
		r.change()
		r.change = nil
	}
	return r.Reader.Read(buf)
}

func TestTenantMutationsPreserveUsageAfterAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		wantBalance              float64
	}{
		{"self", http.MethodPut, "/x-users/usage-parent", `{"Alias":"renamed"}`, 93},
		{"child", http.MethodPut, "/x-users/usage-child", `{"CreditGranted":10}`, 83},
		{"create", http.MethodPost, "/x-users", `{"Name":"usage-new","Email":"usage-new@example.com","CreditGranted":10}`, 83},
		{"batch", http.MethodPost, "/x-users/batch-credit", `{"CreditGranted":10}`, 83},
		{"delete", http.MethodDelete, "", "", 113},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			parent := env.createUser(t, testUserSeed{
				name: "usage-parent", email: "usage-parent@example.com", pid: 1, oid: 1, dna: ".1.", userLimit: 64, userN: 1,
				creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: integrationTestFutureTime(8, 0)}},
			})
			child := env.createUser(t, testUserSeed{
				name: "usage-child", email: "usage-child@example.com", pid: parent.ID, oid: 1, dna: fmt.Sprintf(".1.%d.", parent.ID),
				creditBalance: models.CreditBalance{{Amount: 20, Balance: 20, ExpiresAt: integrationTestFutureTime(4, 0)}},
			})
			live := env.cacheUser(parent)
			env.mustUpdateRedisUser(t, parent)
			if err := env.db.Model(&models.User{}).Where("id = ?", parent.ID).Update("alias", "fresh-parent").Error; err != nil {
				t.Fatal(err)
			}
			bill := func() {
				mu := env.p.getUserLock(parent.ID)
				mu.Lock()
				live.CreditBalance = models.UpdateBalance(live.CreditBalance, -7, "Deduction")
				live.CreditUsed, live.Requests = 7, 3
				live.UpdatedAt = time.Now()
				live.ModelMapper["resolved"] = "upstream"
				live.LevelMapper["resolved"] = 2
				live.VirtualLevel = 2
				mu.Unlock()
			}
			if tc.method == http.MethodDelete {
				// DELETE has no body. Its first query resolves the target.
				tc.path = fmt.Sprintf("/x-users/%d", child.ID)
				billed := false
				if err := env.db.Callback().Query().After("gorm:query").Register("test:delete-usage", func(tx *gorm.DB) {
					if target, ok := tx.Statement.Dest.(*models.User); !billed && ok && target.ID == child.ID {
						billed = true
						bill()
					}
				}); err != nil {
					t.Fatal(err)
				}
			}
			req := httptest.NewRequest(tc.method, tc.path, &beforeBodyRead{strings.NewReader(tc.body), bill})
			req.Header.Set("Authorization", "Bearer "+parent.SecretKey)
			rec := httptest.NewRecorder()
			UsersHandler(env.p)(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("request failed: %d %s", rec.Code, rec.Body.String())
			}
			if env.mustGetCachedUser(t, parent.ID) != live {
				t.Error("management request replaced the live user")
			}
			if tc.name == "create" || tc.name == "delete" {
				if live.Alias != "fresh-parent" || live.VirtualLevel != 2 || live.LevelMapper["resolved"] != 2 || live.ModelMapper["resolved"] != "upstream" {
					t.Error("child mutation lost the parent's committed alias or runtime routes")
				}
			}
			redisUser, err := conf.Redis.GetUserByID(parent.ID)
			if err != nil {
				t.Fatal(err)
			}
			for where, got := range map[string]*models.User{"live": live, "redis": redisUser, "db": env.mustGetUser(t, parent.ID)} {
				if balance := models.CalculateBalance(got.CreditBalance); balance != tc.wantBalance || got.CreditUsed != 7 || got.Requests != 3 {
					t.Errorf("%s balance=%v used=%v requests=%d, want %v/7/3", where, balance, got.CreditUsed, got.Requests, tc.wantBalance)
				}
			}
		})
	}
}

func TestTenantUpdateRechecksAuthorizationAfterReadingBody(t *testing.T) {
	for _, change := range []string{"move child", "rotate key"} {
		t.Run(change, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			owner := newTenantOwner(t, env, "locked-owner")
			child := newTenantChild(t, env, "locked-child", owner)
			cacheTenantUsers(t, env, owner, child)
			body := &beforeBodyRead{strings.NewReader(`{"Alias":"denied"}`), func() {
				if change == "move child" {
					err := env.db.Model(&models.User{}).Where("id = ?", child.ID).
						Updates(map[string]any{"pid": 1, "oid": 1, "dna": ".1."}).Error
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				newKey := testSecretKey("rotated-owner")
				confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
				req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, confirm)))
				req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
				rec := httptest.NewRecorder()
				rotateSelfKey(rec, req, env.p)
				if rec.Code != http.StatusOK {
					t.Fatalf("rotate: %d %s", rec.Code, rec.Body.String())
				}
			}}
			req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/x-users/%d", child.ID), body)
			req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
			rec := httptest.NewRecorder()
			UpdateUser(rec, req, env.p)
			if rec.Code != http.StatusForbidden || env.mustGetUser(t, child.ID).Alias != child.Alias {
				t.Fatalf("stale authorization: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
