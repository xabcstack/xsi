package handler

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	miniredisserver "github.com/alicebob/miniredis/v2/server"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"xsi/conf"
	"xsi/internal/queue"
	"xsi/internal/xcrypto"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/repo"
)

type handlerTestEnv struct {
	db     *gorm.DB
	dbPath string
	p      *ProxyHandler
	redis  *repo.RedisClient
	mini   *miniredis.Miniredis
}

type testUserSeed struct {
	name          string
	email         string
	pid           uint
	oid           uint
	dna           string
	rates         float64
	level         int
	gear          int
	role          int
	factor        float64
	tpd           int64
	userLimit     int64
	userN         int64
	creditBalance models.CreditBalance
	updatedAt     time.Time
}

var integrationTestTimeBase = time.Now().UTC().Truncate(time.Second)

func integrationTestFutureTime(months, days int) time.Time {
	return integrationTestTimeBase.AddDate(0, months, days)
}

func newHandlerTestEnv(t *testing.T) *handlerTestEnv {
	t.Helper()

	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	dbPath := filepath.Join(t.TempDir(), "handler-test.sqlite")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite: %v", err)
	}
	if err := db.AutoMigrate(
		&models.User{},
		&models.Key{},
		&models.RechargeLedger{},
		&models.NotificationOutbox{},
	); err != nil {
		t.Fatalf("failed to migrate sqlite schema: %v", err)
	}

	oldRedis := conf.Redis
	oldMailRedis := conf.MailRedis
	oldOwnerConfigs := conf.OwnerConfigs
	oldSingleMode := conf.SingleMode
	oldUserFilter := conf.UserFilter
	oldXAPIFee := conf.XAPIFee
	oldUserMinBalance := conf.UserMinBalance
	oldUserApiBalance := conf.UserApiBalance
	oldBalanceLimit := conf.BalanceLimit
	oldXAIDocs := conf.XAIDocs
	oldXAISvc := conf.XAISvc
	oldXAIApi := conf.XAIApi
	oldXAIManage := conf.XAIManage
	oldXAIMail := conf.XAIMail
	oldQRCode := conf.QRCode
	oldModelMapper := maps.Clone(conf.ModelMapper)
	oldEmailQueue := emailQueue
	oldUsersDailyUsage := usersDailyUsage.Load()

	conf.Redis = redisClient
	conf.MailRedis = redisClient
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(redisClient, false)
	conf.SingleMode = true
	conf.UserFilter = true
	conf.XAPIFee = 0
	conf.UserMinBalance = 0
	conf.UserApiBalance = 0
	conf.BalanceLimit = 0
	conf.XAIDocs = "docs.example.com"
	conf.XAISvc = "svc.example.com"
	conf.XAIApi = "https://api.example.com"
	conf.XAIManage = "https://manage.example.com"
	conf.XAIMail = ""
	conf.QRCode = ""
	conf.ModelMapper = make(map[string]string)
	usersDailyUsage.Store(0)
	emailQueue = queue.NewEmailClient(mini.Addr(), "", 0)

	p := &ProxyHandler{
		key:               repo.NewKeyRepository(db),
		user:              repo.NewUserRepository(db),
		local:             repo.NewLocal(),
		recentInvalidAuth: newRecentInvalidAuthCache(authRecentInvalidKeyLimit),
		invalidAuthIPs:    newInvalidAuthIPCache(authInvalidIPLimit),
		usage:             repo.NewUsage(conf.SingleMode),
		usageChan:         make(chan Usage, 20000),
		userChan:          make(chan userItem, 20000),
		ownerRoundRobins:  make(map[uint]map[int]*xload.RoundRobin[models.Key]),
		ownerLevels: map[uint]models.LevelSet{
			1: {1: struct{}{}},
		},
		date:           time.Now().Format(conf.DateFormat),
		month:          time.Now().Format(conf.MonthFormat),
		timers:         make(map[string]map[uint]*time.Timer),
		modelFailovers: make(map[uint]map[string]*modelFailoverState),
	}

	t.Cleanup(func() {
		stopDailyUsageBaselineWorkersForTest(p)
		conf.Redis = oldRedis
		conf.MailRedis = oldMailRedis
		conf.OwnerConfigs = oldOwnerConfigs
		conf.SingleMode = oldSingleMode
		conf.UserFilter = oldUserFilter
		conf.XAPIFee = oldXAPIFee
		conf.UserMinBalance = oldUserMinBalance
		conf.UserApiBalance = oldUserApiBalance
		conf.BalanceLimit = oldBalanceLimit
		conf.XAIDocs = oldXAIDocs
		conf.XAISvc = oldXAISvc
		conf.XAIApi = oldXAIApi
		conf.XAIManage = oldXAIManage
		conf.XAIMail = oldXAIMail
		conf.QRCode = oldQRCode
		conf.ModelMapper = oldModelMapper
		emailQueue = oldEmailQueue
		usersDailyUsage.Store(oldUsersDailyUsage)
	})

	env := &handlerTestEnv{
		db:     db,
		dbPath: dbPath,
		p:      p,
		redis:  redisClient,
		mini:   mini,
	}
	env.createUser(t, testUserSeed{
		name:          "root",
		email:         "root@example.com",
		pid:           1,
		oid:           1,
		dna:           ".",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     100,
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, Reference: "root", ExpiresAt: time.Now().AddDate(1, 0, 0)}},
		updatedAt:     time.Now().Add(-time.Hour),
	})

	return env
}

func TestUpdateUserConfigOnlyPersistsParentFee(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 10

	parentExpiry := integrationTestFutureTime(8, 0)
	parent := env.createUser(t, testUserSeed{
		name:          "parentfee",
		email:         "parentfee@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: parentExpiry}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childfee",
		email:         "childfee@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"Alias":"newalias"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 90) {
		t.Fatalf("expected parent DB balance 90, got %.6f", got)
	}
	cachedParent := env.mustGetCachedUser(t, parent.ID)
	if got := models.CalculateBalance(cachedParent.CreditBalance); !floatEquals(got, 90) {
		t.Fatalf("expected cached parent balance 90, got %.6f", got)
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.Alias != "newalias" {
		t.Fatalf("expected child alias updated, got %q", childDB.Alias)
	}
}

func TestUpdateUserSupportsQueryNameIdentifier(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 10

	parentExpiry := integrationTestFutureTime(8, 0)
	parent := env.createUser(t, testUserSeed{
		name:          "parentqueryupdate",
		email:         "parentqueryupdate@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: parentExpiry}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childqueryupdate",
		email:         "childqueryupdate@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdateQuery(
		t,
		parent.SecretKey,
		"name="+url.QueryEscape(child.Name),
		`{"Alias":"queryalias"}`,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.Alias != "queryalias" {
		t.Fatalf("expected child alias updated via query name, got %q", childDB.Alias)
	}
}

func TestGetBillIncludesUsageUserAlias(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "billparent",
		email:         "billparent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(8, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "billchild",
		email:         "billchild@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"Alias":"billing-alias"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	usageDate := time.Now().Format(conf.DateFormat)
	repo.ApplyUsageUpdate(
		env.p.usage.GetMutableUserUsage(conf.Redis, child.ID, usageDate),
		repo.UpdateUsage{
			UserID:     child.ID,
			Model:      "gpt-5.5",
			Requests:   3,
			Prompt:     120,
			Completion: 24,
			CreditUsed: 1.5,
		},
	)

	billRec := env.performUsersGet(t, parent.SecretKey, "/x-bill?date="+url.QueryEscape(usageDate))
	if billRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", billRec.Code, billRec.Body.String())
	}

	var payload struct {
		UsageUsers []UsageUser `json:"usage_users"`
	}
	if err := json.Unmarshal(billRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode bill response: %v", err)
	}
	if len(payload.UsageUsers) != 1 {
		t.Fatalf("expected 1 usage user, got %d", len(payload.UsageUsers))
	}
	if payload.UsageUsers[0].Alias != "billing-alias" {
		t.Fatalf("expected usage user alias %q, got %q", "billing-alias", payload.UsageUsers[0].Alias)
	}
	if payload.UsageUsers[0].Name != child.Name {
		t.Fatalf("expected usage user name %q, got %q", child.Name, payload.UsageUsers[0].Name)
	}

	filteredRec := env.performUsersGet(
		t,
		parent.SecretKey,
		"/x-bill?date="+url.QueryEscape(usageDate)+"&user="+url.QueryEscape(child.Name),
	)
	if filteredRec.Code != http.StatusOK {
		t.Fatalf("expected filtered bill 200, got %d: %s", filteredRec.Code, filteredRec.Body.String())
	}

	payload = struct {
		UsageUsers []UsageUser `json:"usage_users"`
	}{}
	if err := json.Unmarshal(filteredRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode filtered bill response: %v", err)
	}
	if len(payload.UsageUsers) != 1 {
		t.Fatalf("expected 1 filtered usage user, got %d", len(payload.UsageUsers))
	}
	if payload.UsageUsers[0].Alias != "billing-alias" {
		t.Fatalf("expected filtered usage user alias %q, got %q", "billing-alias", payload.UsageUsers[0].Alias)
	}
}

func TestGetBillIncludesDescendantsBeyondRecordLimit(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent := env.createUser(t, testUserSeed{
		name: "billmanager", email: "manager@example.com", oid: 1, pid: 1, dna: ".1.",
		userLimit:     repo.MaxRecords + 1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: integrationTestFutureTime(1, 0)}},
	})
	dna := fmt.Sprintf("%s%d.", parent.DNA, parent.ID)
	first := env.createUser(t, testUserSeed{
		name: "billfirst", email: "first@example.com", oid: 1, pid: parent.ID, dna: dna,
	})

	// Place the active grandchild just beyond the old 8,192-descendant cutoff.
	err := env.db.Exec(`
		WITH RECURSIVE filler(n) AS (
			VALUES (1) UNION ALL SELECT n + 1 FROM filler WHERE n < ?
		)
		INSERT INTO users (oid, pid, dna, gear, name, email, encryption_key, partial_key, secret_key, public_key)
		SELECT 1, ?, ?, 1, 'idle-' || n, 'idle-' || n || '@example.com', '', 'idle-' || n, 'idle-' || n, 'idle-' || n
		FROM filler`, repo.MaxRecords-1, parent.ID, dna).Error
	if err != nil {
		t.Fatal(err)
	}
	last := env.createUser(t, testUserSeed{
		name: "billlast", email: "last@example.com", oid: 1, pid: first.ID, dna: fmt.Sprintf("%s%d.", dna, first.ID),
	})
	// Another level on the last page gives the level filter something to leave out.
	other := env.createUser(t, testUserSeed{
		name: "billother", email: "other@example.com", oid: 1, pid: parent.ID, dna: dna, level: 2,
	})

	date := time.Now().Format(conf.DateFormat)
	for _, update := range []repo.UpdateUsage{
		{UserID: first.ID, Model: "bill-model", Requests: 3, CreditUsed: 2},
		{UserID: last.ID, Model: "bill-model", Requests: 1, CreditUsed: 6},
		{UserID: other.ID, Model: "bill-model", Requests: 2, CreditUsed: 1},
		{UserID: parent.ID, Model: "bill-model", Requests: 5, CreditUsed: 50},
	} {
		repo.ApplyUsageUpdate(env.p.usage.GetMutableUserUsage(env.redis, update.UserID, date), update)
	}

	for _, tc := range []struct {
		name, filter string
		ids          []uint
		requests     int
		credit       float64
		topShare     UsageAnalysis
	}{
		{"all", "", []uint{last.ID, first.ID, other.ID}, 6, 9, UsageAnalysis{RequestPercentage: 16.67, CostPercentage: 66.67}},
		{"level", "L1", []uint{last.ID, first.ID}, 4, 8, UsageAnalysis{RequestPercentage: 25, CostPercentage: 75}},
		{"other level", "L2", []uint{other.ID}, 2, 1, UsageAnalysis{RequestPercentage: 100, CostPercentage: 100}},
		{"id", fmt.Sprint(last.ID), []uint{last.ID}, 1, 6, UsageAnalysis{RequestPercentage: 100, CostPercentage: 100}},
		{"inactive", "idle-1", nil, 0, 0, UsageAnalysis{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.performUsersGet(t, parent.SecretKey, "/x-bill?date="+date+"&user="+tc.filter)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			var bill struct {
				UsageData
				UsageUsers []UsageUser `json:"usage_users"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &bill); err != nil {
				t.Fatal(err)
			}
			if bill.TotalRequests != tc.requests || bill.TotalCreditUsed != tc.credit {
				t.Fatalf("got %d requests and %g credits, want %d and %g", bill.TotalRequests, bill.TotalCreditUsed, tc.requests, tc.credit)
			}
			if len(bill.UsageUsers) != len(tc.ids) {
				t.Fatalf("got %d active users, want %d", len(bill.UsageUsers), len(tc.ids))
			}
			for i, id := range tc.ids {
				if bill.UsageUsers[i].ID != id {
					t.Fatalf("usage_users[%d].id = %d, want %d", i, bill.UsageUsers[i].ID, id)
				}
			}
			if len(tc.ids) > 0 && bill.UsageUsers[0].UsageAnalysis != tc.topShare {
				t.Fatalf("top user's shares = %+v, want %+v", bill.UsageUsers[0].UsageAnalysis, tc.topShare)
			}
		})
	}
	if rec := env.performUsersGet(t, parent.SecretKey, "/x-bill?date="+date+"&user=1"); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for account outside manager's subtree, got %d", rec.Code)
	}
}

func TestGetBillDoesNotReconcileDailyUsageWhileBaselineIsLoading(t *testing.T) {
	env := newHandlerTestEnv(t)
	date := time.Now().Format(conf.DateFormat)

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root.DNA = "."
	env.cacheUser(root)
	child := env.createUser(t, testUserSeed{
		name:          "bill-baseline-child",
		email:         "bill-baseline-child@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           fmt.Sprintf(".%d.", root.ID),
		rates:         1,
		level:         1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{},
	})
	env.cacheUser(child)
	repo.ApplyUsageUpdate(
		env.p.usage.GetMutableUserUsage(conf.Redis, child.ID, date),
		repo.UpdateUsage{UserID: child.ID, Model: "test-model", Requests: 1, CreditUsed: 102},
	)

	srv, err := miniredisserver.NewServer("127.0.0.1:0")
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	hgetStarted := make(chan struct{})
	releaseHGet := make(chan struct{})
	var startedOnce sync.Once
	var releaseOnce sync.Once
	srv.SetPreHook(func(peer *miniredisserver.Peer, cmd string, _ ...string) bool {
		if strings.EqualFold(cmd, "HGET") {
			startedOnce.Do(func() { close(hgetStarted) })
			<-releaseHGet
			peer.WriteBulk("100")
			return true
		}
		peer.WriteError("ERR unsupported in test server")
		return true
	})
	oldRedis := conf.Redis
	conf.Redis = repo.NewRedisClient(srv.Addr().String(), "", 0)
	t.Cleanup(func() {
		conf.Redis = oldRedis
		releaseOnce.Do(func() { close(releaseHGet) })
		srv.Close()
	})

	usersDailyUsage.Store(2)
	baselineDone := make(chan error, 1)
	go func() { baselineDone <- env.p.mergeDailyUsageBaseline(date) }()
	select {
	case <-hgetStarted:
	case <-time.After(time.Second):
		t.Fatal("baseline HGET did not start")
	}

	rec := env.performUsersGet(t, root.SecretKey, "/x-bill")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// Replacing 2 with the bill snapshot's 102 before HGET returns would make
	// the later baseline Add produce 202.
	if got := usersDailyUsage.Load(); got != 2 {
		t.Fatalf("daily usage while baseline loads = %g, want local delta 2", got)
	}

	releaseOnce.Do(func() { close(releaseHGet) })
	select {
	case err := <-baselineDone:
		if err != nil {
			t.Fatalf("baseline merge error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("baseline merge did not finish")
	}
	requireFloatClose(t, usersDailyUsage.Load(), 102)
}

func TestGetBillDoesNotOverwriteDailyUsageWithPendingUsageUpdate(t *testing.T) {
	env := newHandlerTestEnv(t)
	date, month := env.p.currentUsagePeriod()

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root.DNA = "."
	env.cacheUser(root)
	child := env.createUser(t, testUserSeed{
		name:          "bill-pending-usage-child",
		email:         "bill-pending-usage-child@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           fmt.Sprintf(".%d.", root.ID),
		rates:         1,
		level:         1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{},
	})
	env.cacheUser(child)
	repo.ApplyUsageUpdate(
		env.p.usage.GetMutableUserUsage(conf.Redis, child.ID, date),
		repo.UpdateUsage{UserID: child.ID, Model: "test-model", Requests: 1, CreditUsed: 10},
	)

	state := &dailyUsageBaselineState{ready: make(chan struct{})}
	state.confirmed.Store(true)
	state.applied.Store(true)
	close(state.ready)
	env.p.dailyUsageBaselines.Store(date, state)

	usersDailyUsage.Store(10)
	env.p.addDailyUsageForDate(date, 2)
	env.p.usage.Updates <- repo.UpdateUsage{
		UserID:     child.ID,
		Requests:   1,
		CreditUsed: 2,
		Month:      month,
		Date:       date,
		Model:      "test-model",
	}
	if got := len(env.p.usage.Updates); got != 1 {
		t.Fatalf("pending usage updates = %d, want 1", got)
	}

	rec := env.performUsersGet(t, root.SecretKey, "/x-bill")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var bill struct {
		TotalCreditUsed float64 `json:"total_credit_used"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &bill); err != nil {
		t.Fatalf("failed to decode bill response: %v", err)
	}
	requireFloatClose(t, bill.TotalCreditUsed, 10)
	requireFloatClose(t, usersDailyUsage.Load(), 12)
}

func TestGetBillForNonRootManagerDoesNotReconcileGlobalDailyUsage(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent := env.createUser(t, testUserSeed{
		name:          "bill-subtree-parent",
		email:         "bill-subtree-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, ExpiresAt: integrationTestFutureTime(8, 0)}},
	})
	child := env.createUser(t, testUserSeed{
		name:          "bill-subtree-child",
		email:         "bill-subtree-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{},
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	date := time.Now().Format(conf.DateFormat)
	repo.ApplyUsageUpdate(
		env.p.usage.GetMutableUserUsage(conf.Redis, child.ID, date),
		repo.UpdateUsage{UserID: child.ID, Model: "test-model", Requests: 1, CreditUsed: 3},
	)
	state := &dailyUsageBaselineState{ready: make(chan struct{})}
	state.confirmed.Store(true)
	state.applied.Store(true)
	close(state.ready)
	env.p.dailyUsageBaselines.Store(date, state)
	usersDailyUsage.Store(99)

	rec := env.performUsersGet(t, parent.SecretKey, "/x-bill")
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	requireFloatClose(t, usersDailyUsage.Load(), 99)
}

func TestUpdateUserChildFundingUsesLatestParentMemoryBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expA := integrationTestFutureTime(1, 0)
	expB := integrationTestFutureTime(3, 0)

	parent := env.createUser(t, testUserSeed{
		name:          "parentmem",
		email:         "parentmem@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, Reference: "db-a", ExpiresAt: expA}, {Amount: 1000, Balance: 1000, Reference: "db-b", ExpiresAt: expB}},
		updatedAt:     time.Now().Add(-10 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childmem",
		email:         "childmem@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         2,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-10 * time.Minute),
	})

	parentRuntime := cloneUserState(parent)
	parentRuntime.CreditBalance = models.CreditBalance{
		{Amount: 1000, Balance: 1000, Reference: "mem-a", ExpiresAt: expA},
		{Amount: 1500, Balance: 1500, Reference: "mem-b", ExpiresAt: expB},
	}
	parentRuntime.CreditUsed = 1
	parentRuntime.UpdatedAt = time.Now()
	env.cacheUser(parentRuntime)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":5000}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 0) {
		t.Fatalf("expected parent DB balance 0, got %.6f", got)
	}

	childDB := env.mustGetUser(t, child.ID)
	if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, 5000) {
		t.Fatalf("expected child DB balance 5000, got %.6f", got)
	}
	if len(childDB.CreditBalance) != 2 {
		t.Fatalf("expected 2 child credit buckets, got %d", len(childDB.CreditBalance))
	}
	assertCreditBucket(t, childDB.CreditBalance[0], 2000, expA)
	assertCreditBucket(t, childDB.CreditBalance[1], 3000, expB)

	cachedChild := env.mustGetCachedUser(t, child.ID)
	if got := models.CalculateBalance(cachedChild.CreditBalance); !floatEquals(got, 5000) {
		t.Fatalf("expected cached child balance 5000, got %.6f", got)
	}
}

func TestUpdateUserRejectsNonRootFundingTypeOverride(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expSub := integrationTestFutureTime(1, 0)
	expPayg := integrationTestFutureTime(2, 0)

	parent := env.createUser(t, testUserSeed{
		name:      "delegator",
		email:     "delegator@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      2,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "[SUB] parent-sub", ExpiresAt: expSub},
			{Amount: 200, Balance: 200, Reference: "parent-payg", ExpiresAt: expPayg},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "delegatee",
		email:         "delegatee@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: nil,
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":150,"FundingType":"subscription"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Only owner can specify FundingType") {
		t.Fatalf("expected explicit FundingType permission error, got %s", rec.Body.String())
	}
}

func TestUpdateUserChildRefundUsesLatestChildRedisBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expA := integrationTestFutureTime(2, 0)
	expB := integrationTestFutureTime(4, 0)
	parentExpiry := integrationTestFutureTime(8, 0)

	parent := env.createUser(t, testUserSeed{
		name:          "parentredis",
		email:         "parentredis@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "parent", ExpiresAt: parentExpiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:      "childredis",
		email:     "childredis@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     2,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 1000, Balance: 1000, Reference: "db-a", ExpiresAt: expA},
			{Amount: 1000, Balance: 1000, Reference: "db-b", ExpiresAt: expB},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})

	env.cacheUser(parent)

	childRedis := cloneUserState(child)
	childRedis.CreditBalance = models.CreditBalance{
		{Amount: 2000, Balance: 2000, Reference: "redis-a", ExpiresAt: expA},
		{Amount: 3000, Balance: 3000, Reference: "redis-b", ExpiresAt: expB},
	}
	childRedis.CreditUsed = 5
	childRedis.UpdatedAt = time.Now()
	env.mustUpdateRedisUser(t, childRedis)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":-2500}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 1260) {
		t.Fatalf("expected parent DB balance 1260, got %.6f", got)
	}

	childDB := env.mustGetUser(t, child.ID)
	if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, 2500) {
		t.Fatalf("expected child DB balance 2500, got %.6f", got)
	}
	if len(childDB.CreditBalance) == 0 {
		t.Fatalf("expected child buckets after refund, got none")
	}
	lastBucket := childDB.CreditBalance[len(childDB.CreditBalance)-1]
	if !lastBucket.ExpiresAt.Equal(expB) || !floatEquals(lastBucket.Balance, 2500) {
		t.Fatalf("expected latest child bucket to keep 2500 balance, got %+v", lastBucket)
	}
}

func TestBatchCreditSubUsersDistributesUntilParentInsufficient(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "batch-grant-parent",
		email:         "batch-grant-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 250, Balance: 250, Reference: "parent", ExpiresAt: integrationTestFutureTime(2, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	children := make([]*models.User, 0, 3)
	for i := 0; i < 3; i++ {
		child := env.createUser(t, testUserSeed{
			name:          fmt.Sprintf("batch-grant-child-%d", i+1),
			email:         fmt.Sprintf("batch-grant-child-%d@example.com", i+1),
			pid:           parent.ID,
			oid:           1,
			dna:           fmt.Sprintf(".1.%d.", parent.ID),
			rates:         1,
			level:         1,
			gear:          1,
			role:          1,
			factor:        1,
			tpd:           1000,
			creditBalance: nil,
			updatedAt:     time.Now().Add(-5 * time.Minute),
		})
		children = append(children, child)
		env.cacheUser(child)
	}
	env.cacheUser(parent)

	dryRun := env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":100,"Order":"id_asc","DryRun":true}`)
	if dryRun.Code != http.StatusOK {
		t.Fatalf("expected dry-run 200, got %d: %s", dryRun.Code, dryRun.Body.String())
	}
	var preview batchCreditResponse
	if err := json.Unmarshal(dryRun.Body.Bytes(), &preview); err != nil {
		t.Fatalf("failed to decode dry-run response: %v", err)
	}
	if preview.AppliedCount != 2 || preview.SkippedCount != 1 {
		t.Fatalf("expected dry-run 2 applied and 1 skipped, got %+v", preview)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 250) {
		t.Fatalf("expected dry-run not to persist parent balance, got %.6f", got)
	}

	rec := env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":100,"Order":"id_asc"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var result batchCreditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if result.AppliedCount != 2 || result.SkippedCount != 1 {
		t.Fatalf("expected 2 applied and 1 skipped, got %+v", result)
	}
	if len(result.Results) != 3 || result.Results[2].Status != "skipped_parent_insufficient" {
		t.Fatalf("expected last child to be skipped for parent balance, got %+v", result.Results)
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 50) {
		t.Fatalf("expected parent balance 50 after batch grant, got %.6f", got)
	}
	for i, child := range children {
		childDB := env.mustGetUser(t, child.ID)
		want := 100.0
		if i == 2 {
			want = 0
		}
		if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, want) {
			t.Fatalf("expected child %d balance %.2f, got %.6f", i+1, want, got)
		}
	}
}

func TestBatchCreditSubUsersEmptyIDsDoesNotDefaultToAllDescendants(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "batch-empty-ids-parent",
		email:         "batch-empty-ids-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 200, Balance: 200, Reference: "parent", ExpiresAt: integrationTestFutureTime(2, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "batch-empty-ids-child",
		email:         "batch-empty-ids-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: nil,
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":100,"IDs":[],"Order":"id_asc"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var result batchCreditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if result.RequestedCount != 0 || result.AppliedCount != 0 || result.SkippedCount != 0 {
		t.Fatalf("expected empty explicit IDs to target nobody, got %+v", result)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, parent.ID).CreditBalance); !floatEquals(got, 200) {
		t.Fatalf("expected parent balance unchanged, got %.6f", got)
	}
	if got := models.CalculateBalance(env.mustGetUser(t, child.ID).CreditBalance); !floatEquals(got, 0) {
		t.Fatalf("expected child balance unchanged, got %.6f", got)
	}
}

func TestBatchCreditSubUsersRejectsInvalidNumericFilter(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "batch-invalid-filter-parent",
		email:         "batch-invalid-filter-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 200, Balance: 200, Reference: "parent", ExpiresAt: integrationTestFutureTime(2, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)

	for _, body := range []string{
		`{"CreditGranted":100,"Filters":{"level":"NaN"}}`,
		`{"CreditGranted":100,"Filters":{"level":1.5}}`,
	} {
		rec := env.performBatchCredit(t, parent.SecretKey, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d: %s", body, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Invalid filter level") {
			t.Fatalf("expected invalid filter error for %s, got %s", body, rec.Body.String())
		}
	}
}

func TestBatchCreditSubUsersReclaimSkipsPartialChildBalance(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "batch-reclaim-parent",
		email:         "batch-reclaim-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "parent", ExpiresAt: integrationTestFutureTime(2, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	childBalances := []float64{100, 30, 50}
	children := make([]*models.User, 0, len(childBalances))
	for i, balance := range childBalances {
		child := env.createUser(t, testUserSeed{
			name:      fmt.Sprintf("batch-reclaim-child-%d", i+1),
			email:     fmt.Sprintf("batch-reclaim-child-%d@example.com", i+1),
			pid:       parent.ID,
			oid:       1,
			dna:       fmt.Sprintf(".1.%d.", parent.ID),
			rates:     1,
			level:     1,
			gear:      1,
			role:      1,
			factor:    1,
			tpd:       1000,
			updatedAt: time.Now().Add(-5 * time.Minute),
			creditBalance: models.CreditBalance{{
				Amount:    balance,
				Balance:   balance,
				Reference: "child",
				ExpiresAt: integrationTestFutureTime(1, 0),
			}},
		})
		children = append(children, child)
		env.cacheUser(child)
	}
	env.cacheUser(parent)

	rec := env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":-50,"Order":"id_asc"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var result batchCreditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if result.AppliedCount != 2 || result.SkippedCount != 1 {
		t.Fatalf("expected 2 applied and 1 skipped, got %+v", result)
	}
	if len(result.Results) != 3 || result.Results[1].Status != "skipped_child_insufficient" {
		t.Fatalf("expected middle child to be skipped for insufficient balance, got %+v", result.Results)
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 110) {
		t.Fatalf("expected parent balance 110 after batch reclaim, got %.6f", got)
	}
	wantBalances := []float64{50, 30, 0}
	for i, child := range children {
		childDB := env.mustGetUser(t, child.ID)
		if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, wantBalances[i]) {
			t.Fatalf("expected child %d balance %.2f, got %.6f", i+1, wantBalances[i], got)
		}
	}
}

func TestBatchCreditSubUsersUsesRatesForGrantAndReclaim(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "batch-rate-parent",
		email:         "batch-rate-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(3, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	childRates := []float64{2, 1, 2}
	children := make([]*models.User, 0, len(childRates))
	for i, rate := range childRates {
		child := env.createUser(t, testUserSeed{
			name:      fmt.Sprintf("batch-rate-child-%d", i+1),
			email:     fmt.Sprintf("batch-rate-child-%d@example.com", i+1),
			pid:       parent.ID,
			oid:       1,
			dna:       fmt.Sprintf(".1.%d.", parent.ID),
			rates:     rate,
			level:     1,
			gear:      1,
			role:      1,
			factor:    1,
			tpd:       1000,
			updatedAt: time.Now().Add(-5 * time.Minute),
		})
		children = append(children, child)
		env.cacheUser(child)
	}
	env.cacheUser(parent)

	grant := env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":100,"Order":"id_asc"}`)
	if grant.Code != http.StatusOK {
		t.Fatalf("expected grant 200, got %d: %s", grant.Code, grant.Body.String())
	}
	var grantResult batchCreditResponse
	if err := json.Unmarshal(grant.Body.Bytes(), &grantResult); err != nil {
		t.Fatalf("failed to decode grant response: %v", err)
	}
	if grantResult.AppliedCount != 1 || grantResult.SkippedCount != 2 {
		t.Fatalf("expected only first child to be funded, got %+v", grantResult)
	}
	if len(grantResult.Results) != 3 ||
		grantResult.Results[0].Status != "applied" ||
		grantResult.Results[1].Status != "skipped_parent_insufficient" ||
		grantResult.Results[2].Status != "skipped_parent_insufficient" {
		t.Fatalf("expected grant to stop after first insufficient target, got %+v", grantResult.Results)
	}
	if !floatEquals(grantResult.Results[0].ParentDelta, -50) {
		t.Fatalf("expected first grant parent delta -50 with child rate 2, got %.6f", grantResult.Results[0].ParentDelta)
	}
	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 50) {
		t.Fatalf("expected parent balance 50 after rate-scaled grant, got %.6f", got)
	}
	firstChild := env.mustGetUser(t, children[0].ID)
	if got := models.CalculateBalance(firstChild.CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("expected first child balance 100 after rate-scaled grant, got %.6f", got)
	}

	reclaim := env.performBatchCredit(t, parent.SecretKey, fmt.Sprintf(`{"CreditGranted":-100,"IDs":[%d],"Order":"id_asc"}`, children[0].ID))
	if reclaim.Code != http.StatusOK {
		t.Fatalf("expected reclaim 200, got %d: %s", reclaim.Code, reclaim.Body.String())
	}
	var reclaimResult batchCreditResponse
	if err := json.Unmarshal(reclaim.Body.Bytes(), &reclaimResult); err != nil {
		t.Fatalf("failed to decode reclaim response: %v", err)
	}
	if reclaimResult.AppliedCount != 1 || len(reclaimResult.Results) != 1 {
		t.Fatalf("expected one reclaim result, got %+v", reclaimResult)
	}
	if !floatEquals(reclaimResult.Results[0].ParentDelta, 50) {
		t.Fatalf("expected reclaim parent delta 50 with child rate 2, got %.6f", reclaimResult.Results[0].ParentDelta)
	}
	parentDB = env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("expected parent balance restored to 100 after reclaim, got %.6f", got)
	}
	firstChild = env.mustGetUser(t, children[0].ID)
	if got := models.CalculateBalance(firstChild.CreditBalance); !floatEquals(got, 0) {
		t.Fatalf("expected first child balance 0 after reclaim, got %.6f", got)
	}
}

func TestAddUserRejectsNonRootFundingTypeOverride(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expSub := integrationTestFutureTime(1, 0)
	expPayg := integrationTestFutureTime(2, 0)

	parent := env.createUser(t, testUserSeed{
		name:      "creator-parent",
		email:     "creator-parent@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      2,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "[SUB] parent-sub", ExpiresAt: expSub},
			{Amount: 200, Balance: 200, Reference: "parent-payg", ExpiresAt: expPayg},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)

	rec := env.performAdd(t, parent.SecretKey, `{"Name":"created-child","Email":"created-child@example.com","CreditGranted":150,"FundingType":"subscription"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Only owner can specify FundingType") {
		t.Fatalf("expected explicit FundingType permission error, got %s", rec.Body.String())
	}
}

func TestUpdateUserOwnerCanSpecifyFundingType(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	owner := env.createUser(t, testUserSeed{
		name:      "funding-owner-update",
		email:     "funding-owner-update@example.com",
		pid:       1,
		oid:       0,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      2,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "owner-payg", ExpiresAt: integrationTestFutureTime(1, 0)},
		},
	})
	child := env.createUser(t, testUserSeed{
		name:      "funding-owner-update-child",
		email:     "funding-owner-update-child@example.com",
		pid:       owner.ID,
		oid:       owner.ID,
		dna:       fmt.Sprintf(".1.%d.", owner.ID),
		rates:     1,
		level:     1,
		gear:      1,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
	})
	env.cacheUser(owner)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"CreditGranted":150,"FundingType":"subscription"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if got := models.CalculateFundingBalance(childDB.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 150) {
		t.Fatalf("expected child subscription balance 150, got %.6f", got)
	}
	if len(childDB.CreditBalance) != 1 || !models.IsSubscriptionCreditReference(childDB.CreditBalance[0].Reference) {
		t.Fatalf("expected child to receive one subscription bucket, got %+v", childDB.CreditBalance)
	}
}

func TestUpdateUserRootProfileResetClearsAllCreditBuckets(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := cacheRootForAuthenticatedUpdate(t, env)
	expiry := integrationTestFutureTime(2, 0)
	child := env.createUser(t, testUserSeed{
		name:      "profile-reset-child",
		email:     "profile-reset-child@example.com",
		pid:       root.ID,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		role:      3,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "[SUB] old-subscription", ExpiresAt: expiry},
			{Amount: 200, Balance: 200, Reference: "old-payg", ExpiresAt: expiry},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(child)

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":100,"PlanType":"subscription","ProfileReset":true,"SubscriptionUnitCredit":100,"SubscriptionDurationDays":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, 100) {
		t.Fatalf("expected profile reset balance 100, got %.6f: %+v", got, childDB.CreditBalance)
	}
	if len(childDB.CreditBalance) != 1 || !models.IsSubscriptionCreditReference(childDB.CreditBalance[0].Reference) {
		t.Fatalf("expected only the new subscription bucket after profile reset, got %+v", childDB.CreditBalance)
	}
}

func TestUpdateUserRootPaygProfileResetClearsAllCreditBuckets(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := cacheRootForAuthenticatedUpdate(t, env)
	expiry := integrationTestFutureTime(2, 0)
	child := env.createUser(t, testUserSeed{
		name:      "payg-profile-reset-child",
		email:     "payg-profile-reset-child@example.com",
		pid:       root.ID,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		role:      3,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "[SUB] old-subscription", ExpiresAt: expiry},
			{Amount: 200, Balance: 200, Reference: "old-payg", ExpiresAt: expiry},
		},
		updatedAt: time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(child)

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":75,"PlanType":"payg","ProfileReset":true,"Days":31}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if got := models.CalculateBalance(childDB.CreditBalance); !floatEquals(got, 75) {
		t.Fatalf("expected payg profile reset balance 75, got %.6f: %+v", got, childDB.CreditBalance)
	}
	if len(childDB.CreditBalance) != 1 || models.IsSubscriptionCreditReference(childDB.CreditBalance[0].Reference) {
		t.Fatalf("expected only the new payg bucket after profile reset, got %+v", childDB.CreditBalance)
	}
}

func TestAddUserOwnerCanSpecifyFundingType(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	owner := env.createUser(t, testUserSeed{
		name:      "funding-owner-add",
		email:     "funding-owner-add@example.com",
		pid:       1,
		oid:       0,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      2,
		role:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		creditBalance: models.CreditBalance{
			{Amount: 300, Balance: 300, Reference: "owner-payg", ExpiresAt: integrationTestFutureTime(1, 0)},
		},
	})
	env.cacheUser(owner)

	rec := env.performAdd(t, owner.SecretKey, `{"Name":"funding-owner-created-child","Email":"funding-owner-created-child@example.com","CreditGranted":150,"FundingType":"subscription"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	created, err := env.p.user.GetByName("funding-owner-created-child")
	if err != nil {
		t.Fatalf("failed to load created child: %v", err)
	}
	if created == nil {
		t.Fatalf("expected created child to exist")
	}
	if got := models.CalculateFundingBalance(created.CreditBalance, models.FundingSourceSubscription); !floatEquals(got, 150) {
		t.Fatalf("expected created child subscription balance 150, got %.6f", got)
	}
	if len(created.CreditBalance) != 1 || !models.IsSubscriptionCreditReference(created.CreditBalance[0].Reference) {
		t.Fatalf("expected created child to receive one subscription bucket, got %+v", created.CreditBalance)
	}
}

func TestUpdateUserRootChildFundingDoesNotReuseStaleRootCreditGrantedForEmail(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root.CreditGranted = 9.98
	root.UpdatedAt = time.Now()
	root = env.cacheUser(root)

	child := env.createUser(t, testUserSeed{
		name:          "childrootfunded",
		email:         "childrootfunded@example.com",
		pid:           root.ID,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(child)

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":100}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	rootDB := env.mustGetUser(t, root.ID)
	if !floatEquals(rootDB.CreditGranted, 0) {
		t.Fatalf("expected root DB credit_granted to remain 0, got %.6f", rootDB.CreditGranted)
	}
	if got := models.CalculateBalance(rootDB.CreditBalance); !floatEquals(got, 1000) {
		t.Fatalf("expected root DB balance 1000, got %.6f", got)
	}

	sendLogs := env.mustGetEmailEnqueuedLogs(t)
	if len(sendLogs) != 1 {
		t.Fatalf("expected only child funded email log, got %d: %v", len(sendLogs), sendLogs)
	}
	if !strings.Contains(sendLogs[0], fmt.Sprintf("Funded %d %d %s", child.PID, child.ID, child.Name)) ||
		!strings.Contains(sendLogs[0], " 100.00 ") {
		t.Fatalf("expected child funded email log, got %v", sendLogs)
	}
	if strings.Contains(sendLogs[0], "Funded 1 1 root") || strings.Contains(sendLogs[0], " 9.98 ") {
		t.Fatalf("expected no stale root funded email log, got %v", sendLogs)
	}
}

func TestUpdateUserDelegatedChildFundingStillSendsParentFundedEmail(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "parentfundedmail",
		email:         "parentfundedmail@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, Reference: "parent", ExpiresAt: time.Now().AddDate(1, 0, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childfundedmail",
		email:         "childfundedmail@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":100}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	sendLogs := env.mustGetEmailEnqueuedLogs(t)
	if len(sendLogs) != 2 {
		t.Fatalf("expected child + parent funded email logs, got %d: %v", len(sendLogs), sendLogs)
	}

	var childFunded bool
	var parentFunded bool
	for _, line := range sendLogs {
		if strings.Contains(line, fmt.Sprintf("Funded %d %d %s", child.PID, child.ID, child.Name)) &&
			strings.Contains(line, " 100.00 ") {
			childFunded = true
		}
		if strings.Contains(line, fmt.Sprintf("Funded %d %d %s", parent.PID, parent.ID, parent.Name)) &&
			strings.Contains(line, " -100.00 ") {
			parentFunded = true
		}
	}

	if !childFunded || !parentFunded {
		t.Fatalf("expected both child and parent funded email logs, got %v", sendLogs)
	}
}

func TestUpdateUserFundingUnsuspendsCachedUserImmediately(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	conf.BalanceLimit = 10

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root = env.cacheUser(root)

	child := env.createUser(t, testUserSeed{
		name:          "childresume",
		email:         "childresume@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{{Amount: 5, Balance: 5, Reference: "seed", ExpiresAt: time.Now().AddDate(1, 0, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	cachedChild := env.cacheUser(child)
	cachedChild.Suspended = true

	dbChild := env.mustGetUser(t, child.ID)
	dbChild.Suspended = true
	if err := env.p.user.UpdateUser(dbChild); err != nil {
		t.Fatalf("failed to persist suspended child: %v", err)
	}
	env.mustUpdateRedisUser(t, dbChild)

	status, err := userFilter(cachedChild, "/v1/chat/completions", http.MethodPost, false, env.p, newRequestQuotaState(cachedChild))
	if err == nil || status != http.StatusTooManyRequests {
		t.Fatalf("expected suspended child to be rejected before funding, got status=%d err=%v", status, err)
	}

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"CreditGranted":20}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if refreshed := env.mustGetCachedUser(t, child.ID); refreshed != cachedChild {
		t.Fatalf("expected funding update to refresh the existing cached pointer")
	}
	if cachedChild.Suspended {
		t.Fatalf("expected cached child to be unsuspended immediately after funding")
	}
	if balance := models.CalculateBalance(cachedChild.CreditBalance); balance <= conf.BalanceLimit {
		t.Fatalf("expected funded balance above limit, got %.2f", balance)
	}

	status, err = userFilter(cachedChild, "/v1/chat/completions", http.MethodPost, false, env.p, newRequestQuotaState(cachedChild))
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected funded child to pass user filter immediately, got status=%d err=%v", status, err)
	}

	redisChild, err := conf.Redis.GetUserByID(child.ID)
	if err != nil {
		t.Fatalf("failed to load funded child from redis: %v", err)
	}
	if redisChild.Suspended {
		t.Fatalf("expected redis child to be unsuspended after funding")
	}

	dbChild = env.mustGetUser(t, child.ID)
	if dbChild.Suspended {
		t.Fatalf("expected db child to be unsuspended after funding")
	}
}

func TestUserFilterAllowsDashboardWhenLowBalanceTriggersSuspension(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.BalanceLimit = 10

	user := env.createUser(t, testUserSeed{
		name:      "dashboard-low-balance",
		email:     "dashboard-low-balance@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{{
			Amount:    5,
			Balance:   5,
			Reference: "seed",
			ExpiresAt: time.Now().AddDate(1, 0, 0),
		}},
		updatedAt: time.Now().Add(-time.Minute),
	})
	cachedUser := env.cacheUser(user)

	status, err := userFilter(
		cachedUser,
		"/dashboard/live",
		http.MethodGet,
		false,
		env.p,
		newRequestQuotaState(cachedUser),
	)
	if err != nil || status != http.StatusOK {
		t.Fatalf("expected low-balance dashboard request to remain available, got status=%d err=%v", status, err)
	}
	if !cachedUser.Suspended {
		t.Fatal("expected low-balance dashboard request to mark the account suspended")
	}
}

func TestReferralRewardUnsuspendsBuyerAndReferrerAfterBonus(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	conf.BalanceLimit = 10
	oldReferralRewardRate := conf.ReferralRewardRate
	conf.ReferralRewardRate = 0.05
	t.Cleanup(func() {
		conf.ReferralRewardRate = oldReferralRewardRate
	})

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root = env.cacheUser(root)

	referrer := env.createUser(t, testUserSeed{
		name:          "referralresumea",
		email:         "referralresumea@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(1, 0, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	buyer := env.createUser(t, testUserSeed{
		name:          "referralresumeb",
		email:         "referralresumeb@example.com",
		pid:           root.ID,
		oid:           root.ID,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     8,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	referrerDB := env.mustGetUser(t, referrer.ID)
	referrerDB.Suspended = true
	if err := env.p.user.UpdateUser(referrerDB); err != nil {
		t.Fatalf("failed to persist suspended referrer: %v", err)
	}
	referrer.Suspended = true
	cachedReferrer := env.cacheUser(referrer)
	env.mustUpdateRedisUser(t, referrerDB)

	buyerDB := env.mustGetUser(t, buyer.ID)
	buyerDB.ReferrerID = referrer.ID
	buyerDB.Suspended = true
	if err := env.p.user.UpdateUser(buyerDB); err != nil {
		t.Fatalf("failed to persist suspended buyer referral state: %v", err)
	}
	buyer.ReferrerID = referrer.ID
	buyer.Suspended = true
	cachedBuyer := env.cacheUser(buyer)
	env.mustUpdateRedisUser(t, buyerDB)

	rec := env.performUpdate(t, root.SecretKey, buyer.ID, `{"CreditGranted":10,"ReferralOrderRef":"order-referral-resume"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if cachedBuyer.Suspended {
		t.Fatalf("expected cached buyer to be unsuspended after referral bonus")
	}
	if cachedReferrer.Suspended {
		t.Fatalf("expected cached referrer to be unsuspended after referral reward")
	}

	redisBuyer, err := conf.Redis.GetUserByID(buyer.ID)
	if err != nil {
		t.Fatalf("failed to load buyer from redis: %v", err)
	}
	if redisBuyer.Suspended {
		t.Fatalf("expected redis buyer to be unsuspended after referral bonus")
	}
	redisReferrer, err := conf.Redis.GetUserByID(referrer.ID)
	if err != nil {
		t.Fatalf("failed to load referrer from redis: %v", err)
	}
	if redisReferrer.Suspended {
		t.Fatalf("expected redis referrer to be unsuspended after referral reward")
	}

	dbBuyer := env.mustGetUser(t, buyer.ID)
	if dbBuyer.Suspended {
		t.Fatalf("expected db buyer to be unsuspended after referral bonus")
	}
	if dbBuyer.ReferralRewardedAt == nil {
		t.Fatalf("expected buyer referral reward marker to be set")
	}
	if got := models.CalculateBalance(dbBuyer.CreditBalance); !floatEquals(got, 10.5) {
		t.Fatalf("expected buyer balance 10.5, got %.6f", got)
	}
	dbReferrer := env.mustGetUser(t, referrer.ID)
	if dbReferrer.Suspended {
		t.Fatalf("expected db referrer to be unsuspended after referral reward")
	}
	if got := models.CalculateBalance(dbReferrer.CreditBalance); !floatEquals(got, 10.5) {
		t.Fatalf("expected referrer balance 10.5, got %.6f", got)
	}
}

func TestUserListReadsDoNotNormalizeExpiredCreditsOnAccess(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	root = env.cacheUser(root)

	expiredAt := time.Now().Add(-24 * time.Hour)
	activeAt := time.Now().AddDate(1, 0, 0)
	child := env.createUser(t, testUserSeed{
		name:      "childlistread",
		email:     "childlistread@example.com",
		pid:       root.ID,
		oid:       root.ID,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 10, Balance: 10, Reference: "expired", ExpiresAt: expiredAt},
			{Amount: 20, Balance: 20, Reference: "active", ExpiresAt: activeAt},
		},
		updatedAt: time.Now().Add(-721 * time.Hour),
	})
	env.cacheUser(child)

	for _, path := range []string{"/x-users", "/x-dna"} {
		rec := env.performUsersGet(t, root.SecretKey, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d: %s", path, rec.Code, rec.Body.String())
		}

		var users []models.User
		if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
			t.Fatalf("%s failed to decode response: %v", path, err)
		}

		foundChild := false
		for _, user := range users {
			if user.ID != child.ID {
				continue
			}
			foundChild = true
			if got := len(user.CreditBalance); got != 2 {
				t.Fatalf("%s expected response child credit buckets to remain 2, got %d", path, got)
			}
			if !floatEquals(models.CalculateBalance(user.CreditBalance), 20) {
				t.Fatalf("%s expected response child active balance 20, got %.6f", path, models.CalculateBalance(user.CreditBalance))
			}
		}
		if !foundChild {
			t.Fatalf("%s expected child %d in response, got %+v", path, child.ID, users)
		}

		cachedChild := env.mustGetCachedUser(t, child.ID)
		if got := len(cachedChild.CreditBalance); got != 2 {
			t.Fatalf("%s expected cached child credit buckets to remain 2, got %d", path, got)
		}
		if !floatEquals(models.CalculateBalance(cachedChild.CreditBalance), 20) {
			t.Fatalf("%s expected cached child active balance 20, got %.6f", path, models.CalculateBalance(cachedChild.CreditBalance))
		}

		dbChild := env.mustGetUser(t, child.ID)
		if got := len(dbChild.CreditBalance); got != 2 {
			t.Fatalf("%s expected persisted child credit buckets to remain 2, got %d", path, got)
		}
	}
}

func TestDashboardInfoDoesNotNormalizeExpiredCreditsOnAccess(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:      "dashboardexpired",
		email:     "dashboardexpired@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 10, Balance: 10, Reference: "expired", ExpiresAt: time.Now().Add(-24 * time.Hour)},
			{Amount: 20, Balance: 20, Reference: "active", ExpiresAt: time.Now().AddDate(1, 0, 0)},
		},
	})
	user.SecretKey = testSecretKey("dashboardexpired")
	user.PartialKey = user.SecretKey[len(user.SecretKey)-20:]
	user = env.cacheUser(user)

	rec := env.performDashboardInfo(t, user)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var info UserInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if got := len(info.CreditBalance); got != 2 {
		t.Fatalf("expected response credit buckets to remain 2, got %d", got)
	}
	if !floatEquals(info.Balance, 20) {
		t.Fatalf("expected response balance 20, got %.6f", info.Balance)
	}

	cachedUser := env.mustGetCachedUser(t, user.ID)
	if got := len(cachedUser.CreditBalance); got != 2 {
		t.Fatalf("expected cached credit buckets to remain 2, got %d", got)
	}

	dbUser := env.mustGetUser(t, user.ID)
	if got := len(dbUser.CreditBalance); got != 2 {
		t.Fatalf("expected persisted credit buckets to remain 2, got %d", got)
	}
}

func TestUpdateUserConfigKeepsConcurrentChildRedisUsage(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expiry := integrationTestFutureTime(8, 0)
	parent := env.createUser(t, testUserSeed{
		name:          "parentconfcache",
		email:         "parentconfcache@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "parent", ExpiresAt: expiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childconfcache",
		email:         "childconfcache@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{{Amount: 300, Balance: 300, Reference: "child", ExpiresAt: expiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	locked := make(chan struct{})
	release := make(chan struct{})
	oldHook := updateUserLockedStateHook
	updateUserLockedStateHook = func(_ *models.User, lockedUser *models.User) {
		if lockedUser == nil || lockedUser.ID != child.ID {
			return
		}
		select {
		case <-locked:
		default:
			close(locked)
		}
		<-release
	}
	defer func() {
		updateUserLockedStateHook = oldHook
	}()

	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recCh <- env.performUpdate(t, parent.SecretKey, child.ID, `{"Alias":"cache-safe"}`)
	}()

	<-locked
	latestChild := cloneUserState(child)
	latestChild.CreditBalance = models.UpdateBalance(latestChild.CreditBalance, -30, "Deduction")
	latestChild.CreditUsed = 30
	latestChild.Requests = 2
	latestChild.UpdatedAt = time.Now().Add(time.Second)
	env.mustUpdateRedisUser(t, latestChild)
	close(release)

	rec := <-recCh
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.Alias != "cache-safe" {
		t.Fatalf("expected child alias updated in DB, got %q", childDB.Alias)
	}

	cachedChild := env.mustGetCachedUser(t, child.ID)
	if cachedChild.Alias != "cache-safe" {
		t.Fatalf("expected cached child alias updated, got %q", cachedChild.Alias)
	}
	if got := models.CalculateBalance(cachedChild.CreditBalance); !floatEquals(got, 270) {
		t.Fatalf("expected cached child balance 270, got %.6f", got)
	}
	if !floatEquals(cachedChild.CreditUsed, 30) || cachedChild.Requests != 2 {
		t.Fatalf("expected cached child usage 30/2, got %.6f/%d", cachedChild.CreditUsed, cachedChild.Requests)
	}

	redisChild, err := conf.Redis.GetUserByID(child.ID)
	if err != nil {
		t.Fatalf("expected redis child, got error: %v", err)
	}
	if redisChild.Alias != "cache-safe" {
		t.Fatalf("expected redis child alias updated, got %q", redisChild.Alias)
	}
	if got := models.CalculateBalance(redisChild.CreditBalance); !floatEquals(got, 270) {
		t.Fatalf("expected redis child balance 270, got %.6f", got)
	}
}

func TestUpdateUserFundingKeepsConcurrentParentRedisUsage(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	expA := integrationTestFutureTime(1, 0)
	expB := integrationTestFutureTime(3, 0)
	parent := env.createUser(t, testUserSeed{
		name:          "parentfundcache",
		email:         "parentfundcache@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 1500, Balance: 1500, Reference: "a", ExpiresAt: expA}, {Amount: 1500, Balance: 1500, Reference: "b", ExpiresAt: expB}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childfundcache",
		email:         "childfundcache@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	locked := make(chan struct{})
	release := make(chan struct{})
	oldHook := updateUserLockedStateHook
	updateUserLockedStateHook = func(lockedParent *models.User, lockedUser *models.User) {
		if lockedParent == nil || lockedUser == nil || lockedParent.ID != parent.ID || lockedUser.ID != child.ID {
			return
		}
		select {
		case <-locked:
		default:
			close(locked)
		}
		<-release
	}
	defer func() {
		updateUserLockedStateHook = oldHook
	}()

	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recCh <- env.performUpdate(t, parent.SecretKey, child.ID, `{"CreditGranted":1000}`)
	}()

	<-locked
	latestParent := cloneUserState(parent)
	latestParent.CreditBalance = models.UpdateBalance(latestParent.CreditBalance, -100, "Deduction")
	latestParent.CreditUsed = 100
	latestParent.Requests = 1
	latestParent.UpdatedAt = time.Now().Add(time.Second)
	env.mustUpdateRedisUser(t, latestParent)
	close(release)

	rec := <-recCh
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 2000) {
		t.Fatalf("expected parent DB balance 2000, got %.6f", got)
	}

	cachedParent := env.mustGetCachedUser(t, parent.ID)
	if got := models.CalculateBalance(cachedParent.CreditBalance); !floatEquals(got, 1900) {
		t.Fatalf("expected cached parent balance 1900, got %.6f", got)
	}
	if !floatEquals(cachedParent.CreditUsed, 100) || cachedParent.Requests != 1 {
		t.Fatalf("expected cached parent usage 100/1, got %.6f/%d", cachedParent.CreditUsed, cachedParent.Requests)
	}

	redisParent, err := conf.Redis.GetUserByID(parent.ID)
	if err != nil {
		t.Fatalf("expected redis parent, got error: %v", err)
	}
	if got := models.CalculateBalance(redisParent.CreditBalance); !floatEquals(got, 1900) {
		t.Fatalf("expected redis parent balance 1900, got %.6f", got)
	}

	cachedChild := env.mustGetCachedUser(t, child.ID)
	if got := models.CalculateBalance(cachedChild.CreditBalance); !floatEquals(got, 1000) {
		t.Fatalf("expected cached child balance 1000, got %.6f", got)
	}
}

func TestAddUserKeepsConcurrentParentRedisUsage(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0
	conf.UserMinBalance = 0

	expA := integrationTestFutureTime(1, 0)
	expB := integrationTestFutureTime(3, 0)
	parent := env.createUser(t, testUserSeed{
		name:          "parentaddcache",
		email:         "parentaddcache@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 1500, Balance: 1500, Reference: "a", ExpiresAt: expA}, {Amount: 1500, Balance: 1500, Reference: "b", ExpiresAt: expB}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	env.cacheUser(parent)

	locked := make(chan struct{})
	release := make(chan struct{})
	oldHook := addUserLockedParentHook
	addUserLockedParentHook = func(lockedParent *models.User) {
		if lockedParent == nil || lockedParent.ID != parent.ID {
			return
		}
		select {
		case <-locked:
		default:
			close(locked)
		}
		<-release
	}
	defer func() {
		addUserLockedParentHook = oldHook
	}()

	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recCh <- env.performAdd(t, parent.SecretKey, `{"Name":"childaddcache","Email":"childaddcache@example.com","Rates":1,"CreditGranted":1000}`)
	}()

	<-locked
	latestParent := cloneUserState(parent)
	latestParent.CreditBalance = models.UpdateBalance(latestParent.CreditBalance, -100, "Deduction")
	latestParent.CreditUsed = 100
	latestParent.Requests = 1
	latestParent.UpdatedAt = time.Now().Add(time.Second)
	env.mustUpdateRedisUser(t, latestParent)
	close(release)

	rec := <-recCh
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 2000) {
		t.Fatalf("expected parent DB balance 2000, got %.6f", got)
	}

	cachedParent := env.mustGetCachedUser(t, parent.ID)
	if got := models.CalculateBalance(cachedParent.CreditBalance); !floatEquals(got, 1900) {
		t.Fatalf("expected cached parent balance 1900, got %.6f", got)
	}
	if !floatEquals(cachedParent.CreditUsed, 100) || cachedParent.Requests != 1 {
		t.Fatalf("expected cached parent usage 100/1, got %.6f/%d", cachedParent.CreditUsed, cachedParent.Requests)
	}

	newChild, err := env.p.user.GetByName("childaddcache")
	if err != nil {
		t.Fatalf("expected created child, got error: %v", err)
	}
	if got := models.CalculateBalance(newChild.CreditBalance); !floatEquals(got, 1000) {
		t.Fatalf("expected created child balance 1000, got %.6f", got)
	}
}

func TestDelUserSettlesParentAndDeletesChildAtomically(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 10

	expA := integrationTestFutureTime(2, 0)
	expB := integrationTestFutureTime(4, 0)
	parentExpiry := integrationTestFutureTime(8, 0)

	parent := env.createUser(t, testUserSeed{
		name:          "parentdel",
		email:         "parentdel@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "parent", ExpiresAt: parentExpiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:      "childdel",
		email:     "childdel@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     2,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 2000, Balance: 2000, Reference: "child-a", ExpiresAt: expA},
			{Amount: 3000, Balance: 3000, Reference: "child-b", ExpiresAt: expB},
		},
		updatedAt: time.Now(),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performDelete(t, parent.SecretKey, child.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if got := models.CalculateBalance(parentDB.CreditBalance); !floatEquals(got, 2990) {
		t.Fatalf("expected parent DB balance 2990, got %.6f", got)
	}
	if parentDB.UserN != 0 {
		t.Fatalf("expected parent user_n decremented to 0, got %d", parentDB.UserN)
	}

	if _, err := env.p.user.Get(child.ID); err == nil {
		t.Fatalf("expected deleted child to be absent from DB")
	}
	if _, found := env.p.userCache.Load(child.ID); found {
		t.Fatalf("expected deleted child to be removed from cache")
	}
	if _, err := conf.Redis.GetUserByID(child.ID); err == nil {
		t.Fatalf("expected deleted child to be removed from redis")
	}
}

func TestDelUserSupportsQueryIDIdentifier(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 10

	expA := integrationTestFutureTime(2, 0)
	expB := integrationTestFutureTime(4, 0)
	parentExpiry := integrationTestFutureTime(8, 0)

	parent := env.createUser(t, testUserSeed{
		name:          "parentquerydelete",
		email:         "parentquerydelete@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "parent", ExpiresAt: parentExpiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:      "childquerydelete",
		email:     "childquerydelete@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     2,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 2000, Balance: 2000, Reference: "child-a", ExpiresAt: expA},
			{Amount: 3000, Balance: 3000, Reference: "child-b", ExpiresAt: expB},
		},
		updatedAt: time.Now(),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performDeleteQuery(t, parent.SecretKey, fmt.Sprintf("id=%d", child.ID))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := env.p.user.Get(child.ID); err == nil {
		t.Fatalf("expected deleted child to be absent from DB")
	}
}

func TestDelUserAncestorDeleteSettlesCallerAndUpdatesDirectParentCount(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 10

	expA := integrationTestFutureTime(2, 0)
	expB := integrationTestFutureTime(4, 0)
	ownerExpiry := integrationTestFutureTime(8, 0)

	owner := env.createUser(t, testUserSeed{
		name:          "ownerdel",
		email:         "ownerdel@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "owner", ExpiresAt: ownerExpiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	parent := env.createUser(t, testUserSeed{
		name:          "midparent",
		email:         "midparent@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          2,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: ownerExpiry}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:      "grandchild",
		email:     "grandchild@example.com",
		pid:       parent.ID,
		oid:       owner.ID,
		dna:       fmt.Sprintf(".1.%d.%d.", owner.ID, parent.ID),
		rates:     2,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 0,
		creditBalance: models.CreditBalance{
			{Amount: 2000, Balance: 2000, Reference: "child-a", ExpiresAt: expA},
			{Amount: 3000, Balance: 3000, Reference: "child-b", ExpiresAt: expB},
		},
		updatedAt: time.Now(),
	})

	env.cacheUser(owner)
	env.cacheUser(parent)
	env.cacheUser(child)
	env.mustUpdateRedisUser(t, parent)

	rec := env.performDelete(t, owner.SecretKey, child.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	ownerDB := env.mustGetUser(t, owner.ID)
	if got := models.CalculateBalance(ownerDB.CreditBalance); !floatEquals(got, 2990) {
		t.Fatalf("expected owner DB balance 2990, got %.6f", got)
	}

	parentDB := env.mustGetUser(t, parent.ID)
	if parentDB.UserN != 0 {
		t.Fatalf("expected direct parent user_n decremented to 0, got %d", parentDB.UserN)
	}
	if got := env.mustGetCachedUser(t, parent.ID).UserN; got != 0 {
		t.Errorf("live direct parent user_n = %d, want 0", got)
	}
	redisParent, err := conf.Redis.GetUserByID(parent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if redisParent.UserN != 0 {
		t.Errorf("Redis direct parent user_n = %d, want 0", redisParent.UserN)
	}

	if _, err := env.p.user.Get(child.ID); err == nil {
		t.Fatalf("expected deleted grandchild to be absent from DB")
	}
}

func TestDelUserDoesNotSendSecurityAlertEmail(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAIMail = "admin@example.com"
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "parentdeletealert",
		email:         "parentdeletealert@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(1, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childdeletealert",
		email:         "childdeletealert@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now(),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performDelete(t, parent.SecretKey, child.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	sendLogs := env.mustGetEmailEnqueuedLogs(t)
	if len(sendLogs) != 1 || !strings.Contains(sendLogs[0], "Delete") {
		t.Fatalf("expected only deleted-user email log, got %v", sendLogs)
	}
	for _, logLine := range sendLogs {
		if strings.Contains(logLine, "SecurityAlert") {
			t.Fatalf("expected no security alert email log, got %v", sendLogs)
		}
	}
}

func TestDashboardStatusSupportQRCodeResolution(t *testing.T) {
	testCases := []struct {
		name       string
		userQRCode string
		systemQR   string
		want       string
	}{
		{
			name:       "prefers user qr code",
			userQRCode: "https://user.example.com/qr.png",
			systemQR:   "https://system.example.com/default.png",
			want:       "https://user.example.com/qr.png",
		},
		{
			name:       "falls back to system qr code when user value missing",
			userQRCode: "",
			systemQR:   "https://system.example.com/default.png",
			want:       "https://system.example.com/default.png",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			conf.QRCode = tc.systemQR

			user := env.createUser(t, testUserSeed{
				name:          "status-user",
				email:         "status@example.com",
				pid:           1,
				oid:           1,
				dna:           ".1.",
				rates:         1,
				level:         1,
				gear:          1,
				factor:        1,
				tpd:           1000,
				userLimit:     10,
				creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed"}},
				updatedAt:     time.Now(),
			})
			user.QRCode = tc.userQRCode

			rec := env.performDashboardStatus(t, user)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}

			var status UserStatus
			if err := json.NewDecoder(rec.Body).Decode(&status); err != nil {
				t.Fatalf("failed to decode status response: %v", err)
			}

			if status.SupportQRCode != tc.want {
				t.Fatalf("expected support_qr_url %q, got %q", tc.want, status.SupportQRCode)
			}
			if status.Factor != user.Factor {
				t.Fatalf("expected factor %.2f, got %.2f", user.Factor, status.Factor)
			}
			if status.Role != user.Role {
				t.Fatalf("expected role %d, got %d", user.Role, status.Role)
			}
		})
	}
}

func TestUpdateUserRejectsInvalidQRCode(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	parent := env.createUser(t, testUserSeed{
		name:          "parentqr",
		email:         "parentqr@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent"}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "childqr",
		email:         "childqr@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"QRCode":"x"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.QRCode != "" {
		t.Fatalf("expected child qr code unchanged/empty, got %q", childDB.QRCode)
	}
}

func TestGetUserByKeyDoesNotBlacklistOnTransientDBFailure(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "flakylookup",
		email:         "flakylookup@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	if lookedUp, found := getUserByKey(user.SecretKey, env.p); found || lookedUp != nil {
		t.Fatalf("expected transient lookup failure with closed DB")
	}

	partial := user.SecretKey[len(user.SecretKey)-20:]
	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("transient DB failure should not poison local invalid user cache")
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(partial)) {
		t.Fatalf("transient DB failure should not create redis negative cache for partial key %s", partial)
	}

	reopenedDB, err := gorm.Open(sqlite.Open(env.dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to reopen sqlite: %v", err)
	}
	env.db = reopenedDB
	env.p.user = repo.NewUserRepository(reopenedDB)

	lookedUp, found := getUserByKey(user.SecretKey, env.p)
	if !found || lookedUp == nil {
		t.Fatalf("expected lookup to recover after DB reconnect")
	}
	if lookedUp.ID != user.ID {
		t.Fatalf("expected user ID %d, got %d", user.ID, lookedUp.ID)
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(partial)) {
		t.Fatalf("successful retry should not find redis negative cache for partial key %s", partial)
	}
}

func TestGetUserByKeySecretMismatchDoesNotBlacklistValidKey(t *testing.T) {
	env := newHandlerTestEnv(t)
	oldSingleMode := conf.SingleMode
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.SingleMode = oldSingleMode
	})

	user := env.createUser(t, testUserSeed{
		name:          "mismatchlookup",
		email:         "mismatchlookup@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.mustUpdateRedisUser(t, env.mustGetUser(t, user.ID))

	wrongKey := mutateKeyKeepingLast32(user.SecretKey)
	if wrongKey == user.SecretKey {
		t.Fatalf("expected mutated key to differ from source key")
	}

	if lookedUp, found := getUserByKey(wrongKey, env.p); found || lookedUp != nil {
		t.Fatalf("expected secret mismatch lookup to fail")
	}

	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("secret mismatch should not poison local invalid user cache")
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(user.PartialKey)) {
		t.Fatalf("secret mismatch should not create redis invalid cache for partial key %s", user.PartialKey)
	}
	if !conf.Redis.Exists(fmt.Sprintf("id:%s", user.PartialKey)) {
		t.Fatalf("secret mismatch should not delete redis id mapping for partial key %s", user.PartialKey)
	}

	lookedUp, found := getUserByKey(user.SecretKey, env.p)
	if !found || lookedUp == nil {
		t.Fatalf("expected valid lookup to succeed after mismatched key attempt")
	}
	if lookedUp.ID != user.ID {
		t.Fatalf("expected user ID %d, got %d", user.ID, lookedUp.ID)
	}
}

func TestGetUserByKeyPrefersRedisOverStaleLocalInvalidMarker(t *testing.T) {
	env := newHandlerTestEnv(t)
	oldSingleMode := conf.SingleMode
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.SingleMode = oldSingleMode
	})

	user := env.createUser(t, testUserSeed{
		name:          "staleredislookup",
		email:         "staleredislookup@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.mustUpdateRedisUser(t, env.mustGetUser(t, user.ID))
	env.p.local.Set(invalidUserLocalCacheKey(user.PartialKey), 1, time.Minute)

	lookedUp, found := getUserByKey(user.SecretKey, env.p)
	if !found || lookedUp == nil {
		t.Fatalf("expected redis-backed lookup to bypass stale local invalid marker")
	}
	if lookedUp.ID != user.ID {
		t.Fatalf("expected user ID %d, got %d", user.ID, lookedUp.ID)
	}
	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("successful redis lookup should clear stale local invalid marker")
	}
}

func TestGetUserByKeyFallsBackToDBWhenRedisUnavailableAndLocalInvalidIsStaleInMultiMode(t *testing.T) {
	env := newHandlerTestEnv(t)
	oldSingleMode := conf.SingleMode
	conf.SingleMode = false
	t.Cleanup(func() {
		conf.SingleMode = oldSingleMode
	})

	user := env.createUser(t, testUserSeed{
		name:          "staleredisdownlookup",
		email:         "staleredisdownlookup@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.p.local.Set(invalidUserLocalCacheKey(user.PartialKey), 1, time.Minute)
	env.mini.Close()

	lookedUp, found := getUserByKey(user.SecretKey, env.p)
	if !found || lookedUp == nil {
		t.Fatalf("expected DB lookup to recover valid key when redis is unavailable")
	}
	if lookedUp.ID != user.ID {
		t.Fatalf("expected user ID %d, got %d", user.ID, lookedUp.ID)
	}
	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("successful DB fallback should clear stale local invalid marker")
	}
}

func TestAuthenticateRequestReturnsForbiddenForInactiveUserFromDB(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "inactivecold",
		email:         "inactivecold@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, user.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive user: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)

	ctx, status, err := authenticateRequest(req, env.p)
	if ctx != nil {
		t.Fatalf("expected no auth context for inactive user")
	}
	if err == nil {
		t.Fatalf("expected inactive user authentication to fail")
	}
	if status != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive user, got %d", status)
	}
	if !strings.Contains(err.Error(), "inactive") {
		t.Fatalf("expected inactive error, got %v", err)
	}
	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("inactive user lookup should not poison local invalid cache")
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(user.PartialKey)) {
		t.Fatalf("inactive user lookup should not create redis invalid cache")
	}
}

func TestAuthenticateRequestReturnsForbiddenForInactiveUserFromRedis(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "inactiveredis",
		email:         "inactiveredis@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, user.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive user: %v", err)
	}
	env.mustUpdateRedisUser(t, dbUser)

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)

	ctx, status, err := authenticateRequest(req, env.p)
	if ctx != nil {
		t.Fatalf("expected no auth context for inactive user")
	}
	if err == nil {
		t.Fatalf("expected inactive user authentication to fail")
	}
	if status != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive user, got %d", status)
	}
	if !strings.Contains(err.Error(), "inactive") {
		t.Fatalf("expected inactive error, got %v", err)
	}
	if isInvalidUserFromCache(user.SecretKey, env.p) {
		t.Fatalf("inactive redis lookup should not poison local invalid cache")
	}
	if conf.Redis.Exists(invalidUserRedisCacheKey(user.PartialKey)) {
		t.Fatalf("inactive redis lookup should not create redis invalid cache")
	}
}

func TestGetUserByIDReturnsInactiveUserFromRedis(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "inactivebyidredis",
		email:         "inactivebyidredis@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, user.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive user: %v", err)
	}
	env.mustUpdateRedisUser(t, dbUser)

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	lookedUp, found := getUserByID(user.ID, env.p)
	if !found || lookedUp == nil {
		t.Fatalf("expected inactive user to load from redis by ID")
	}
	if lookedUp.Status {
		t.Fatalf("expected inactive user status to be preserved")
	}
	if lookedUp.ID != user.ID {
		t.Fatalf("expected user ID %d, got %d", user.ID, lookedUp.ID)
	}
}

func TestProxyReturnsForbiddenForInactiveUserFromDB(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "inactiveproxydb",
		email:         "inactiveproxydb@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, user.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive user: %v", err)
	}

	rec := env.performDashboardInfo(t, user)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive proxy request, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "inactive") {
		t.Fatalf("expected inactive proxy error, got %s", rec.Body.String())
	}
}

func TestProxyReturnsForbiddenForInactiveUserFromRedis(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "inactiveproxyredis",
		email:         "inactiveproxyredis@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, user.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive user: %v", err)
	}
	env.mustUpdateRedisUser(t, dbUser)

	sqlDB, err := env.db.DB()
	if err != nil {
		t.Fatalf("failed to access sqlite handle: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("failed to close sqlite handle: %v", err)
	}

	rec := env.performDashboardInfo(t, user)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive proxy redis request, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "inactive") {
		t.Fatalf("expected inactive proxy error, got %s", rec.Body.String())
	}
}

func TestKeysHandlerReturnsForbiddenForInactiveOwner(t *testing.T) {
	env := newHandlerTestEnv(t)

	owner := env.createUser(t, testUserSeed{
		name:          "inactiveownerkeys",
		email:         "inactiveownerkeys@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})

	dbUser := env.mustGetUser(t, owner.ID)
	dbUser.Status = false
	dbUser.Suspended = true
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist inactive owner: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-keys", nil)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()
	KeysHandler(env.p)(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for inactive owner keys request, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "inactive") {
		t.Fatalf("expected inactive owner error, got %s", rec.Body.String())
	}
}

func TestRotateSelfKeyAllowsAuthenticatedNonManager(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "selfrotate",
		email:         "selfrotate@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	body := fmt.Sprintf(`{"Confirm":"%s"}`, time.Now().Format(conf.DateFormat)+"-ROTATE-SELF")
	req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for self rotate, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRotateSelfKeyUsesRootConfirmationPhraseForRoot(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)

	selfConfirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
	selfReq := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"confirm":%q}`, selfConfirm)))
	selfReq.Header.Set("Authorization", "Bearer "+root.SecretKey)
	selfReq.Header.Set("Content-Type", "application/json")
	selfRec := httptest.NewRecorder()
	rotateSelfKey(selfRec, selfReq, env.p)
	if selfRec.Code != http.StatusBadRequest {
		t.Fatalf("expected root self-confirm rotation to return 400, got %d: %s", selfRec.Code, selfRec.Body.String())
	}

	oldKey := root.SecretKey
	newKey := testSecretKey("root-rotated")
	rootConfirm := time.Now().Format(conf.DateFormat) + "-ROTATE-ROOT"
	rootReq := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, rootConfirm)))
	rootReq.Header.Set("Authorization", "Bearer "+oldKey)
	rootReq.Header.Set("Content-Type", "application/json")
	rootRec := httptest.NewRecorder()
	rotateSelfKey(rootRec, rootReq, env.p)
	if rootRec.Code != http.StatusOK {
		t.Fatalf("expected root rotation to return 200, got %d: %s", rootRec.Code, rootRec.Body.String())
	}

	var response struct {
		Rotate struct {
			Action string `json:"action"`
			Key    string `json:"key"`
		} `json:"rotate"`
	}
	if err := json.NewDecoder(rootRec.Body).Decode(&response); err != nil {
		t.Fatalf("failed to decode root rotation response: %v", err)
	}
	if response.Rotate.Action != ActionRotateSelf {
		t.Fatalf("expected rotate_self action, got %q", response.Rotate.Action)
	}
	if response.Rotate.Key != newKey {
		t.Fatalf("expected response to include new root key")
	}

	oldReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	oldReq.Header.Set("Authorization", "Bearer "+oldKey)
	if ctx, status, err := authenticateRequest(oldReq, env.p); err == nil || status != http.StatusUnauthorized || ctx != nil {
		t.Fatalf("expected old root key to be rejected after rotation, status=%d ctx=%v err=%v", status, ctx, err)
	}

	newReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	newReq.Header.Set("Authorization", "Bearer "+newKey)
	if ctx, status, err := authenticateRequest(newReq, env.p); err != nil || status != http.StatusOK || ctx == nil || ctx.User.ID != root.ID {
		t.Fatalf("expected new root key to authenticate after rotation, status=%d ctx=%v err=%v", status, ctx, err)
	}
}

func TestUpdateSelfAllowsAuthenticatedNonManager(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "selfupdate",
		email:         "selfupdate@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	rec := env.performUpdate(t, user.SecretKey, user.ID, `{"Alias":"self_updated_alias"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for self update, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetCachedUser(t, user.ID)
	if updated.Alias != "self_updated_alias" {
		t.Fatalf("expected alias to update, got %q", updated.Alias)
	}
}

func TestUpdateInvoiceInfoIsSelfOnly(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "invoice-self-parent",
		email:         "invoice-self-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "invoice-self-child",
		email:         "invoice-self-child@example.com",
		pid:           parent.ID,
		oid:           1,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     0,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child.InvoiceInfo = models.InvoiceInfo{Type: "general", CompanyName: "Child Co", TaxNo: "CHILD-TAX"}
	if err := env.db.Model(&models.User{}).Where("id = ?", child.ID).Update("invoice_info", child.InvoiceInfo).Error; err != nil {
		t.Fatalf("failed to seed child invoice info: %v", err)
	}
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"InvoiceInfo":{"type":"general","company_name":"Parent Co","tax_no":"PARENT-TAX"}}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for parent invoice update, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "InvoiceInfo can only be updated by the account itself") {
		t.Fatalf("expected self-only invoice message, got %s", rec.Body.String())
	}
	unchanged := env.mustGetUser(t, child.ID)
	if unchanged.InvoiceInfo.CompanyName != "Child Co" || unchanged.InvoiceInfo.TaxNo != "CHILD-TAX" {
		t.Fatalf("expected child invoice info unchanged, got %+v", unchanged.InvoiceInfo)
	}

	self := env.performUpdate(t, child.SecretKey, child.ID, `{"InvoiceInfo":{"type":"special","company_name":"Self Co","tax_no":"SELF-TAX","registered_address":"Shanghai","registered_phone":"021-12345678","bank_name":"CMB","bank_account":"123456","email":"invoice@example.com, finance@example.com"}}`)
	if self.Code != http.StatusOK {
		t.Fatalf("expected self invoice update to succeed, got %d: %s", self.Code, self.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if updated.InvoiceInfo.Type != "special" || updated.InvoiceInfo.CompanyName != "Self Co" || updated.InvoiceInfo.BankAccount != "123456" || updated.InvoiceInfo.Email != "invoice@example.com, finance@example.com" {
		t.Fatalf("expected child invoice info to update independently, got %+v", updated.InvoiceInfo)
	}
}

func TestUpdateSelfRejectsPrivilegedFieldsWithoutManagerAccess(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "selfguard",
		email:         "selfguard@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	testCases := []struct {
		name            string
		body            string
		expectedField   string
		assertUnchanged func(t *testing.T, updated *models.User)
	}{
		{
			name:          "credit granted",
			body:          `{"CreditGranted":100}`,
			expectedField: "CreditGranted",
			assertUnchanged: func(t *testing.T, updated *models.User) {
				t.Helper()
				if !floatEquals(models.CalculateBalance(updated.CreditBalance), 10) {
					t.Fatalf("expected credit balance to remain unchanged, got %.6f", models.CalculateBalance(updated.CreditBalance))
				}
			},
		},
		{
			name:          "role",
			body:          `{"Role":3}`,
			expectedField: "Role",
			assertUnchanged: func(t *testing.T, updated *models.User) {
				t.Helper()
				if updated.Role != 1 {
					t.Fatalf("expected role to remain 1, got %d", updated.Role)
				}
			},
		},
		{
			name:          "allow models",
			body:          `{"AllowModels":"gpt-4o-mini"}`,
			expectedField: "AllowModels",
			assertUnchanged: func(t *testing.T, updated *models.User) {
				t.Helper()
				if len(updated.AllowModels) != 0 {
					t.Fatalf("expected allow models to remain unchanged, got %v", updated.AllowModels)
				}
			},
		},
	}

	for _, tc := range testCases {
		rec := env.performUpdate(t, user.SecretKey, user.ID, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403, got %d: %s", tc.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Forbidden field for self update") {
			t.Fatalf("%s: expected forbidden self-update message, got %s", tc.name, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), tc.expectedField) {
			t.Fatalf("%s: expected forbidden field %s in response, got %s", tc.name, tc.expectedField, rec.Body.String())
		}

		updated := env.mustGetUser(t, user.ID)
		tc.assertUnchanged(t, updated)
	}
}

func TestUpdateSelfRejectsPrivilegedFieldsForManagementCapableSubUser(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "selfmanagerguard",
		email:         "selfmanagerguard@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 10,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	rec := env.performUpdate(t, user.SecretKey, user.ID, `{"Rates":10}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for management-capable sub-user self privilege change, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Forbidden field for self update") {
		t.Fatalf("expected forbidden self-update message, got %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Rates") {
		t.Fatalf("expected forbidden field name in response, got %s", rec.Body.String())
	}

	updated := env.mustGetUser(t, user.ID)
	if !floatEquals(updated.Rates, 1) {
		t.Fatalf("expected rates to remain unchanged, got %.6f", updated.Rates)
	}

	allowed := env.performUpdate(t, user.SecretKey, user.ID, `{"Alias":"manager_alias"}`)
	if allowed.Code != http.StatusOK {
		t.Fatalf("expected profile-only self update to remain allowed, got %d: %s", allowed.Code, allowed.Body.String())
	}
}

func TestGetSubUsersReturnsForbiddenWhenManagerAccessDenied(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "nonmanager",
		email:         "nonmanager@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	rec := env.performUsersGet(t, user.SecretKey, "/x-users")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for management scope without quota, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Management access") {
		t.Fatalf("expected management access error, got %s", rec.Body.String())
	}
}

func TestRole3UserKeepsManagerAccessAndCanAddSubUsers(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "subscriptionmanager",
		email:         "subscriptionmanager@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          3,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	statusRec := env.performDashboardStatus(t, user)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected dashboard status 200, got %d: %s", statusRec.Code, statusRec.Body.String())
	}

	var status UserStatus
	if err := json.NewDecoder(statusRec.Body).Decode(&status); err != nil {
		t.Fatalf("failed to decode dashboard status: %v", err)
	}
	if !status.Manage {
		t.Fatalf("expected role 3 dashboard status to keep manager access")
	}

	usersRec := env.performUsersGet(t, user.SecretKey, "/x-users")
	if usersRec.Code != http.StatusOK {
		t.Fatalf("expected role 3 user tree request to return 200, got %d: %s", usersRec.Code, usersRec.Body.String())
	}

	addRec := env.performAdd(t, user.SecretKey, `{"Name":"role3-created-child","Email":"role3-created-child@example.com","CreditGranted":10}`)
	if addRec.Code != http.StatusOK {
		t.Fatalf("expected role 3 add request to succeed, got %d: %s", addRec.Code, addRec.Body.String())
	}

	child, err := env.p.user.GetByName("role3-created-child")
	if err != nil {
		t.Fatalf("failed to load created role 3 child: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created role 3 child to exist")
	}
	if child.PID != user.ID {
		t.Fatalf("expected created role 3 child pid %d, got %d", user.ID, child.PID)
	}
}

func TestOwnerResourcesStarClearsAllowlist(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "resourceowner",
		email:         "resourceowner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	rec := env.performUpdate(t, user.SecretKey, user.ID, `{"Resources":"-*,+/v1/responses"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected resources set to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, user.ID)
	if _, ok := updated.Resources["/v1/responses"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected exact resources allowlist, got %#v", updated.Resources)
	}

	rec = env.performUpdate(t, user.SecretKey, user.ID, `{"Resources":"*"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected resources clear to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated = env.mustGetUser(t, user.ID)
	if len(updated.Resources) != 0 {
		t.Fatalf("expected owner resources to clear to unlimited, got %#v", updated.Resources)
	}

	rec = env.performUpdate(t, user.SecretKey, user.ID, `{"Resources":"-*"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected resources deny-all to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated = env.mustGetUser(t, user.ID)
	if _, ok := updated.Resources["None"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected deny-all sentinel, got %#v", updated.Resources)
	}
}

func TestOwnerResourcesStarKeepsChildWithinParentResources(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name:          "resource-parent-owner",
		email:         "resource-parent-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	owner.Resources["/v1/responses"] = struct{}{}
	if err := env.p.user.UpdateUser(owner); err != nil {
		t.Fatalf("failed to persist owner resources: %v", err)
	}
	env.mustUpdateRedisUser(t, owner)

	child := env.createUser(t, testUserSeed{
		name:          "resource-child",
		email:         "resource-child@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(owner)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"Resources":"*"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected resources reset to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if _, ok := updated.Resources["/v1/responses"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected child resources to inherit parent restriction, got %#v", updated.Resources)
	}

	rec = env.performUpdate(t, owner.SecretKey, child.ID, `{"Resources":"-*,+/v1/responses,+/v1/messages"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected resources subset update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated = env.mustGetUser(t, child.ID)
	if _, ok := updated.Resources["/v1/responses"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected child resources to stay within parent restriction, got %#v", updated.Resources)
	}
}

func TestOwnerResourcesUseOperatorBoundsForDescendant(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name:          "resource-operator-owner",
		email:         "resource-operator-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	owner.Resources["/v1/responses"] = struct{}{}
	if err := env.p.user.UpdateUser(owner); err != nil {
		t.Fatalf("failed to persist owner resources: %v", err)
	}
	env.mustUpdateRedisUser(t, owner)

	intermediate := env.createUser(t, testUserSeed{
		name:          "resource-intermediate",
		email:         "resource-intermediate@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 200, Balance: 200, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	intermediate.Resources["/v1/messages"] = struct{}{}
	if err := env.p.user.UpdateUser(intermediate); err != nil {
		t.Fatalf("failed to persist intermediate resources: %v", err)
	}
	env.mustUpdateRedisUser(t, intermediate)

	child := env.createUser(t, testUserSeed{
		name:          "resource-grandchild",
		email:         "resource-grandchild@example.com",
		pid:           intermediate.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.%d.", owner.ID, intermediate.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(owner)
	env.cacheUser(intermediate)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"Resources":"-*,+/v1/responses,+/v1/messages"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected owner-bounded descendant update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if _, ok := updated.Resources["/v1/responses"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected descendant resources to be bounded by operator, got %#v", updated.Resources)
	}
}

func TestScopedResourcesTreeDryRunAndApply(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name: "resource-scope-owner", email: "resource-scope-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-scope-target", email: "resource-scope-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "resource-scope-child", email: "resource-scope-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	grandchild := env.createUser(t, testUserSeed{
		name: "resource-scope-grandchild", email: "resource-scope-grandchild@example.com",
		pid: child.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", child.DNA, child.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	grandchild.Resources = models.AllowSet{"/v1/responses": struct{}{}}
	if err := env.p.user.UpdateUser(grandchild); err != nil {
		t.Fatalf("failed to persist grandchild resources: %v", err)
	}
	for _, user := range []*models.User{owner, target, child, grandchild} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}
	selfPreviewRec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"self","DryRun":true}`)
	if selfPreviewRec.Code != http.StatusOK {
		t.Fatalf("expected explicit self dry-run 200, got %d: %s", selfPreviewRec.Code, selfPreviewRec.Body.String())
	}
	var selfPreview scopedResourceUpdateResponse
	if err := json.Unmarshal(selfPreviewRec.Body.Bytes(), &selfPreview); err != nil {
		t.Fatalf("failed to decode explicit self dry-run: %v", err)
	}
	if selfPreview.Scope != resourceUpdateScopeSelf || selfPreview.MatchedCount != 1 || selfPreview.UpdatedCount != 1 {
		t.Fatalf("unexpected explicit self preview: %+v", selfPreview)
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 0 {
		t.Fatalf("explicit self dry-run mutated target: %#v", got)
	}

	body := `{"Resources":"-*,+/v1,+/messages","Scope":"tree","DryRun":true}`
	previewRec := env.performUpdate(t, owner.SecretKey, target.ID, body)
	if previewRec.Code != http.StatusOK {
		t.Fatalf("expected dry-run 200, got %d: %s", previewRec.Code, previewRec.Body.String())
	}
	var preview scopedResourceUpdateResponse
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("failed to decode scoped dry-run: %v", err)
	}
	if !preview.DryRun || preview.Scope != resourceUpdateScopeTree || preview.MatchedCount != 3 || preview.UpdatedCount != 2 || preview.UnchangedCount != 1 {
		t.Fatalf("unexpected dry-run response: %+v", preview)
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 0 {
		t.Fatalf("dry-run mutated target resources: %#v", got)
	}
	if got := env.mustGetUser(t, child.ID).Resources; len(got) != 0 {
		t.Fatalf("dry-run mutated child resources: %#v", got)
	}

	applyRec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1,+/messages","Scope":"tree"}`)
	if applyRec.Code != http.StatusOK {
		t.Fatalf("expected scoped update 200, got %d: %s", applyRec.Code, applyRec.Body.String())
	}
	var applied scopedResourceUpdateResponse
	if err := json.Unmarshal(applyRec.Body.Bytes(), &applied); err != nil {
		t.Fatalf("failed to decode scoped update: %v", err)
	}
	if applied.DryRun || applied.MatchedCount != 3 || applied.UpdatedCount != 2 || applied.UnchangedCount != 1 {
		t.Fatalf("unexpected apply response: %+v", applied)
	}
	for _, id := range []uint{target.ID, child.ID} {
		got := env.mustGetUser(t, id).Resources
		if len(got) != 2 {
			t.Fatalf("user %d expected two resources, got %#v", id, got)
		}
		if _, ok := got["/v1"]; !ok {
			t.Fatalf("user %d missing /v1: %#v", id, got)
		}
		if _, ok := got["/messages"]; !ok {
			t.Fatalf("user %d missing /messages: %#v", id, got)
		}
	}
	gotGrandchild := env.mustGetUser(t, grandchild.ID).Resources
	if len(gotGrandchild) != 1 {
		t.Fatalf("expected stricter grandchild resources to be preserved, got %#v", gotGrandchild)
	}
	if _, ok := gotGrandchild["/v1/responses"]; !ok {
		t.Fatalf("expected grandchild /v1/responses restriction, got %#v", gotGrandchild)
	}
}

func TestScopedResourcesDescendantsLeavesRootUnchanged(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name: "resource-desc-owner", email: "resource-desc-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-desc-target", email: "resource-desc-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "resource-desc-child", email: "resource-desc-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	target.Resources = models.AllowSet{"/v1": struct{}{}}
	if err := env.p.user.UpdateUser(target); err != nil {
		t.Fatalf("failed to persist target resources: %v", err)
	}
	for _, user := range []*models.User{owner, target, child} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1/responses","Scope":"descendants"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected descendants update 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var response scopedResourceUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode descendants response: %v", err)
	}
	if response.MatchedCount != 1 || response.UpdatedCount != 1 || response.RootID != target.ID {
		t.Fatalf("unexpected descendants response: %+v", response)
	}
	rootResources := env.mustGetUser(t, target.ID).Resources
	if len(rootResources) != 1 {
		t.Fatalf("descendants scope changed root: %#v", rootResources)
	}
	if _, ok := rootResources["/v1"]; !ok {
		t.Fatalf("descendants scope removed root /v1: %#v", rootResources)
	}
	childResources := env.mustGetUser(t, child.ID).Resources
	if len(childResources) != 1 {
		t.Fatalf("expected one child resource, got %#v", childResources)
	}
	if _, ok := childResources["/v1/responses"]; !ok {
		t.Fatalf("expected child to be constrained to /v1/responses, got %#v", childResources)
	}
}

func TestScopedResourcesTargetRespectsDirectParent(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-parent-bound-owner", email: "resource-parent-bound-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	parent := env.createUser(t, testUserSeed{
		name: "resource-parent-bound-parent", email: "resource-parent-bound-parent@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-parent-bound-target", email: "resource-parent-bound-target@example.com",
		pid: parent.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", parent.DNA, parent.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	parent.Resources = models.AllowSet{"/v1": struct{}{}}
	target.Resources = models.AllowSet{"/v1": struct{}{}}
	for _, user := range []*models.User{parent, target} {
		if err := env.p.user.UpdateUser(user); err != nil {
			t.Fatalf("failed to persist user %d resources: %v", user.ID, err)
		}
	}
	for _, user := range []*models.User{owner, parent, target} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	denied := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/messages","Scope":"tree"}`)
	if denied.Code != http.StatusBadRequest || !strings.Contains(denied.Body.String(), "operator allowlist") {
		t.Fatalf("expected direct-parent bound rejection, got %d: %s", denied.Code, denied.Body.String())
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 1 {
		t.Fatalf("rejected update changed target: %#v", got)
	}

	allowed := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1/responses","Scope":"tree"}`)
	if allowed.Code != http.StatusOK {
		t.Fatalf("expected parent-bounded update 200, got %d: %s", allowed.Code, allowed.Body.String())
	}
	got := env.mustGetUser(t, target.ID).Resources
	if len(got) != 1 {
		t.Fatalf("expected one bounded target resource, got %#v", got)
	}
	if _, ok := got["/v1/responses"]; !ok {
		t.Fatalf("expected /v1/responses target resource, got %#v", got)
	}
}

func TestScopedResourcesTargetRespectsEveryAncestor(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-chain-owner", email: "resource-chain-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	strictAncestor := env.createUser(t, testUserSeed{
		name: "resource-chain-strict", email: "resource-chain-strict@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	directParent := env.createUser(t, testUserSeed{
		name: "resource-chain-direct", email: "resource-chain-direct@example.com",
		pid: strictAncestor.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", strictAncestor.DNA, strictAncestor.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-chain-target", email: "resource-chain-target@example.com",
		pid: directParent.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", directParent.DNA, directParent.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	strictAncestor.Resources = models.AllowSet{"/v1": struct{}{}}
	if err := env.p.user.UpdateUser(strictAncestor); err != nil {
		t.Fatalf("failed to persist strict ancestor resources: %v", err)
	}
	for _, user := range []*models.User{owner, strictAncestor, directParent, target} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	denied := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/messages","Scope":"tree"}`)
	if denied.Code != http.StatusBadRequest || !strings.Contains(denied.Body.String(), "allowlist") {
		t.Fatalf("expected full ancestor-chain rejection, got %d: %s", denied.Code, denied.Body.String())
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 0 {
		t.Fatalf("rejected ancestor-chain update changed target: %#v", got)
	}

	allowed := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1/responses","Scope":"tree"}`)
	if allowed.Code != http.StatusOK {
		t.Fatalf("expected full ancestor-chain bounded update 200, got %d: %s", allowed.Code, allowed.Body.String())
	}
	got := env.mustGetUser(t, target.ID).Resources
	if len(got) != 1 {
		t.Fatalf("expected one ancestor-bounded target resource, got %#v", got)
	}
	if _, ok := got["/v1/responses"]; !ok {
		t.Fatalf("expected /v1/responses target resource, got %#v", got)
	}
}

func TestScopedPermissionsDualDryRunCountsAndAtomicApply(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "permission-scope-owner", email: "permission-scope-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "permission-scope-target", email: "permission-scope-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "permission-scope-child", email: "permission-scope-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	target.AllowModels = models.AllowSet{"gpt*": struct{}{}}
	child.Resources = models.AllowSet{"/v1": struct{}{}}
	for _, user := range []*models.User{target, child} {
		if err := env.p.user.UpdateUser(user); err != nil {
			t.Fatalf("failed to persist initial ACL for user %d: %v", user.ID, err)
		}
	}
	for _, user := range []*models.User{owner, target, child} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	// An invalid model command must roll back the valid resource command too.
	invalid := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","AllowModels":"-*,+gpt(*","Scope":"tree"}`)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "Invalid Model") {
		t.Fatalf("expected invalid dual update rejection, got %d: %s", invalid.Code, invalid.Body.String())
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 0 {
		t.Fatalf("invalid dual update partially wrote resources: %#v", got)
	}

	body := `{"Resources":"-*,+/v1","AllowModels":"-*,+gpt*","Scope":"tree","DryRun":true}`
	previewRec := env.performUpdate(t, owner.SecretKey, target.ID, body)
	if previewRec.Code != http.StatusOK {
		t.Fatalf("expected dual dry-run 200, got %d: %s", previewRec.Code, previewRec.Body.String())
	}
	var preview scopedResourceUpdateResponse
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("failed to decode dual dry-run: %v", err)
	}
	if preview.Action != "update_permissions" || preview.MatchedCount != 2 || preview.UpdatedCount != 2 || preview.UnchangedCount != 0 {
		t.Fatalf("unexpected dual dry-run summary: %+v", preview)
	}
	if preview.ResourcesUpdatedCount != 1 || preview.AllowModelsUpdatedCount != 1 {
		t.Fatalf("unexpected per-field dry-run counts: %+v", preview)
	}
	if len(preview.Results) != 2 || !preview.Results[0].ResourcesChanged || preview.Results[0].AllowModelsChanged || preview.Results[1].ResourcesChanged || !preview.Results[1].AllowModelsChanged {
		t.Fatalf("unexpected per-user dry-run changes: %+v", preview.Results)
	}
	if got := env.mustGetUser(t, target.ID); len(got.Resources) != 0 || len(got.AllowModels) != 1 {
		t.Fatalf("dry-run mutated target ACL: resources=%#v models=%#v", got.Resources, got.AllowModels)
	}
	if got := env.mustGetUser(t, child.ID); len(got.Resources) != 1 || len(got.AllowModels) != 0 {
		t.Fatalf("dry-run mutated child ACL: resources=%#v models=%#v", got.Resources, got.AllowModels)
	}

	applyRec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","AllowModels":"-*,+gpt*","Scope":"tree"}`)
	if applyRec.Code != http.StatusOK {
		t.Fatalf("expected dual apply 200, got %d: %s", applyRec.Code, applyRec.Body.String())
	}
	for _, id := range []uint{target.ID, child.ID} {
		got := env.mustGetUser(t, id)
		if _, ok := got.Resources["/v1"]; !ok || len(got.Resources) != 1 {
			t.Fatalf("user %d missing applied resource ACL: %#v", id, got.Resources)
		}
		if _, ok := got.AllowModels["gpt*"]; !ok || len(got.AllowModels) != 1 {
			t.Fatalf("user %d missing applied model ACL: %#v", id, got.AllowModels)
		}
	}
}

func TestScopedPermissionsDatabaseFailureRollsBackEveryUserAndACL(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "permission-rollback-owner", email: "permission-rollback-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "permission-rollback-target", email: "permission-rollback-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "permission-rollback-child", email: "permission-rollback-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	for _, user := range []*models.User{owner, target, child} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	triggerSQL := fmt.Sprintf(`
		CREATE TRIGGER fail_scoped_acl_update
		BEFORE UPDATE OF allow_models ON users
		WHEN OLD.id = %d
		BEGIN
			SELECT RAISE(ABORT, 'forced scoped ACL failure');
		END`, child.ID)
	if err := env.db.Exec(triggerSQL).Error; err != nil {
		t.Fatalf("failed to create scoped ACL rollback trigger: %v", err)
	}

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","AllowModels":"-*,+gpt*","Scope":"tree"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected forced scoped ACL failure 500, got %d: %s", rec.Code, rec.Body.String())
	}

	for _, id := range []uint{target.ID, child.ID} {
		dbUser := env.mustGetUser(t, id)
		if len(dbUser.Resources) != 0 || len(dbUser.AllowModels) != 0 {
			t.Fatalf("transaction failure partially persisted user %d: resources=%#v models=%#v", id, dbUser.Resources, dbUser.AllowModels)
		}
		cached, found := getUserByID(id, env.p)
		if !found || cached == nil || len(cached.Resources) != 0 || len(cached.AllowModels) != 0 {
			t.Fatalf("transaction failure mutated cache for user %d: found=%v user=%+v", id, found, cached)
		}
		redisUser, err := conf.Redis.GetUserByID(id)
		if err != nil || redisUser == nil || len(redisUser.Resources) != 0 || len(redisUser.AllowModels) != 0 {
			t.Fatalf("transaction failure mutated Redis for user %d: user=%+v err=%v", id, redisUser, err)
		}
	}
}

func TestScopedPermissionsRejectCrossTenantOwnerByNumericID(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	newTenantOwner := func(name string) *models.User {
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

	attacker := newTenantOwner("scope-cross-tenant-a")
	victimOwner := newTenantOwner("scope-cross-tenant-b")
	victimOwner.Resources = models.AllowSet{"/v1": struct{}{}}
	victimOwner.AllowModels = models.AllowSet{"gpt*": struct{}{}}
	if err := env.db.Model(&models.User{}).Where("id = ?", victimOwner.ID).Updates(map[string]interface{}{
		"resources": victimOwner.Resources, "allow_models": victimOwner.AllowModels,
	}).Error; err != nil {
		t.Fatalf("failed to seed victim owner ACLs: %v", err)
	}

	victimChild := env.createUser(t, testUserSeed{
		name: "scope-cross-tenant-child", email: "scope-cross-tenant-child@example.com",
		pid: victimOwner.ID, oid: victimOwner.ID, dna: fmt.Sprintf(".1.%d.", victimOwner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	victimChild.Resources = models.AllowSet{"/v1/chat": struct{}{}}
	victimChild.AllowModels = models.AllowSet{"gpt-4o*": struct{}{}}
	if err := env.db.Model(&models.User{}).Where("id = ?", victimChild.ID).Updates(map[string]interface{}{
		"resources": victimChild.Resources, "allow_models": victimChild.AllowModels,
	}).Error; err != nil {
		t.Fatalf("failed to seed victim child ACLs: %v", err)
	}

	for _, user := range []*models.User{attacker, victimOwner, victimChild} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	rec := env.performUpdate(t, attacker.SecretKey, victimOwner.ID, `{"Resources":"-*,+/v1/messages","AllowModels":"-*,+gpt-4*","Scope":"tree"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected cross-tenant scoped update 403, got %d: %s", rec.Code, rec.Body.String())
	}

	checks := []struct {
		user        *models.User
		resources   models.AllowSet
		allowModels models.AllowSet
	}{
		{user: victimOwner, resources: models.AllowSet{"/v1": struct{}{}}, allowModels: models.AllowSet{"gpt*": struct{}{}}},
		{user: victimChild, resources: models.AllowSet{"/v1/chat": struct{}{}}, allowModels: models.AllowSet{"gpt-4o*": struct{}{}}},
	}
	for _, check := range checks {
		dbUser := env.mustGetUser(t, check.user.ID)
		if !maps.Equal(dbUser.Resources, check.resources) || !maps.Equal(dbUser.AllowModels, check.allowModels) {
			t.Fatalf("cross-tenant request changed DB user %d: resources=%#v models=%#v", dbUser.ID, dbUser.Resources, dbUser.AllowModels)
		}
		cached, found := getUserByID(check.user.ID, env.p)
		if !found || cached == nil || !maps.Equal(cached.Resources, check.resources) || !maps.Equal(cached.AllowModels, check.allowModels) {
			t.Fatalf("cross-tenant request changed cache user %d: found=%v user=%+v", check.user.ID, found, cached)
		}
		redisUser, err := conf.Redis.GetUserByID(check.user.ID)
		if err != nil || redisUser == nil || !maps.Equal(redisUser.Resources, check.resources) || !maps.Equal(redisUser.AllowModels, check.allowModels) {
			t.Fatalf("cross-tenant request changed Redis user %d: user=%+v err=%v", check.user.ID, redisUser, err)
		}
	}
}

func TestScopedModelsRespectEveryAncestorAndPreserveStricterDescendant(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "model-chain-owner", email: "model-chain-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	strictAncestor := env.createUser(t, testUserSeed{
		name: "model-chain-strict", email: "model-chain-strict@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	directParent := env.createUser(t, testUserSeed{
		name: "model-chain-direct", email: "model-chain-direct@example.com",
		pid: strictAncestor.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", strictAncestor.DNA, strictAncestor.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	target := env.createUser(t, testUserSeed{
		name: "model-chain-target", email: "model-chain-target@example.com",
		pid: directParent.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", directParent.DNA, directParent.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "model-chain-child", email: "model-chain-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	strictAncestor.AllowModels = models.AllowSet{"gpt*": struct{}{}}
	child.AllowModels = models.AllowSet{"gpt-*-mini": struct{}{}}
	for _, user := range []*models.User{strictAncestor, child} {
		if err := env.p.user.UpdateUser(user); err != nil {
			t.Fatalf("failed to persist model ACL for user %d: %v", user.ID, err)
		}
	}
	for _, user := range []*models.User{owner, strictAncestor, directParent, target, child} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	denied := env.performUpdate(t, owner.SecretKey, target.ID, `{"AllowModels":"-*,+claude*","Scope":"tree"}`)
	if denied.Code != http.StatusBadRequest || !strings.Contains(denied.Body.String(), "Model exceeds operator allowlist") {
		t.Fatalf("expected ancestor model bound rejection, got %d: %s", denied.Code, denied.Body.String())
	}
	if got := env.mustGetUser(t, target.ID).AllowModels; len(got) != 0 {
		t.Fatalf("rejected model update changed target: %#v", got)
	}

	ambiguous := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","AllowModels":"-*,+gpt-4*","Scope":"tree"}`)
	if ambiguous.Code != http.StatusBadRequest || !strings.Contains(ambiguous.Body.String(), "ambiguous wildcard intersection") {
		t.Fatalf("expected ambiguous wildcard intersection 400, got %d: %s", ambiguous.Code, ambiguous.Body.String())
	}
	if got := env.mustGetUser(t, target.ID); len(got.Resources) != 0 || len(got.AllowModels) != 0 {
		t.Fatalf("ambiguous dual update partially changed target: resources=%#v models=%#v", got.Resources, got.AllowModels)
	}
	if got := env.mustGetUser(t, child.ID).AllowModels; len(got) != 1 {
		t.Fatalf("ambiguous update changed descendant models: %#v", got)
	}

	child.AllowModels = models.AllowSet{"gpt-4o*": struct{}{}}
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("failed to replace descendant with representable stricter glob: %v", err)
	}
	env.cacheUser(child)
	env.mustUpdateRedisUser(t, child)

	allowed := env.performUpdate(t, owner.SecretKey, target.ID, `{"AllowModels":"-*,+gpt-4*","Scope":"tree"}`)
	if allowed.Code != http.StatusOK {
		t.Fatalf("expected ancestor-bounded model update 200, got %d: %s", allowed.Code, allowed.Body.String())
	}
	var response scopedResourceUpdateResponse
	if err := json.Unmarshal(allowed.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode model-only response: %v", err)
	}
	if response.Action != "update_models" || response.ResourcesUpdatedCount != 0 || response.AllowModelsUpdatedCount != 1 || response.UpdatedCount != 1 {
		t.Fatalf("unexpected model-only response: %+v", response)
	}
	targetModels := env.mustGetUser(t, target.ID).AllowModels
	if _, ok := targetModels["gpt-4*"]; !ok || len(targetModels) != 1 {
		t.Fatalf("expected target gpt-4* restriction, got %#v", targetModels)
	}
	childModels := env.mustGetUser(t, child.ID).AllowModels
	if _, ok := childModels["gpt-4o*"]; !ok || len(childModels) != 1 {
		t.Fatalf("expected stricter descendant model glob preserved, got %#v", childModels)
	}
}

func TestScopedResourcesDescendantsWithNoMatches(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-empty-owner", email: "resource-empty-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-empty-target", email: "resource-empty-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	for _, user := range []*models.User{owner, target} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"descendants"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected empty descendants update 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if contentType := rec.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("expected JSON content type, got %q", contentType)
	}
	var response scopedResourceUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode empty descendants response: %v", err)
	}
	if response.MatchedCount != 0 || response.UpdatedCount != 0 || response.UnchangedCount != 0 || len(response.Results) != 0 {
		t.Fatalf("unexpected empty descendants response: %+v", response)
	}
	if got := env.mustGetUser(t, target.ID).Resources; len(got) != 0 {
		t.Fatalf("empty descendants update changed root: %#v", got)
	}
}

func TestScopedResourcesTreeChangeReturnsConflictWithoutWrites(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-conflict-owner", email: "resource-conflict-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-conflict-target", email: "resource-conflict-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	existingChild := env.createUser(t, testUserSeed{
		name: "resource-conflict-existing", email: "resource-conflict-existing@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	for _, user := range []*models.User{owner, target, existingChild} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	oldHook := scopedResourceAfterEnumerationHook
	var insertedChild *models.User
	scopedResourceAfterEnumerationHook = func(targetID uint) {
		if targetID != target.ID || insertedChild != nil {
			return
		}
		insertedChild = env.createUser(t, testUserSeed{
			name: "resource-conflict-inserted", email: "resource-conflict-inserted@example.com",
			pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
			tpd: conf.TPDThreshold + 1, userLimit: 1,
		})
	}
	t.Cleanup(func() {
		scopedResourceAfterEnumerationHook = oldHook
	})

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "tree changed") {
		t.Fatalf("expected changed-tree 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if insertedChild == nil {
		t.Fatal("expected test hook to insert a descendant")
	}
	for _, userID := range []uint{target.ID, existingChild.ID, insertedChild.ID} {
		if got := env.mustGetUser(t, userID).Resources; len(got) != 0 {
			t.Fatalf("conflicted request changed user %d resources: %#v", userID, got)
		}
	}
}

func TestScopedResourcesDelegatedManagerCanConstrainOwnDescendants(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-delegated-owner", email: "resource-delegated-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	manager := env.createUser(t, testUserSeed{
		name: "resource-delegated-manager", email: "resource-delegated-manager@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	child := env.createUser(t, testUserSeed{
		name: "resource-delegated-child", email: "resource-delegated-child@example.com",
		pid: manager.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", manager.DNA, manager.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	manager.Resources = models.AllowSet{"/v1": struct{}{}}
	if err := env.p.user.UpdateUser(manager); err != nil {
		t.Fatalf("failed to persist manager resources: %v", err)
	}
	for _, user := range []*models.User{owner, manager, child} {
		env.cacheUser(user)
		env.mustUpdateRedisUser(t, user)
	}

	rec := env.performUpdate(t, manager.SecretKey, manager.ID, `{"Resources":"-*,+/v1/responses","Scope":"descendants"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected delegated descendants update 200, got %d: %s", rec.Code, rec.Body.String())
	}
	managerResources := env.mustGetUser(t, manager.ID).Resources
	if len(managerResources) != 1 {
		t.Fatalf("descendants update changed delegated manager: %#v", managerResources)
	}
	if _, ok := managerResources["/v1"]; !ok {
		t.Fatalf("delegated manager lost /v1: %#v", managerResources)
	}
	childResources := env.mustGetUser(t, child.ID).Resources
	if len(childResources) != 1 {
		t.Fatalf("expected one delegated child resource, got %#v", childResources)
	}
	if _, ok := childResources["/v1/responses"]; !ok {
		t.Fatalf("expected delegated child /v1/responses, got %#v", childResources)
	}

	forbiddenTree := env.performUpdate(t, manager.SecretKey, manager.ID, `{"Resources":"-*,+/v1/responses","Scope":"tree"}`)
	if forbiddenTree.Code != http.StatusForbidden {
		t.Fatalf("expected delegated manager self/tree update 403, got %d: %s", forbiddenTree.Code, forbiddenTree.Body.String())
	}
	managerResources = env.mustGetUser(t, manager.ID).Resources
	if len(managerResources) != 1 {
		t.Fatalf("forbidden self/tree update changed delegated manager: %#v", managerResources)
	}
	if _, ok := managerResources["/v1"]; !ok {
		t.Fatalf("forbidden self/tree update removed manager /v1: %#v", managerResources)
	}
}

func TestScopedResourcesReconcilesStaleCacheForUnchangedRows(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-reconcile-owner", email: "resource-reconcile-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-reconcile-target", email: "resource-reconcile-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "resource-reconcile-child", email: "resource-reconcile-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	for _, user := range []*models.User{target, child} {
		user.Resources = models.AllowSet{"/v1": struct{}{}}
		if err := env.p.user.UpdateUser(user); err != nil {
			t.Fatalf("failed to persist user %d resources: %v", user.ID, err)
		}
	}
	env.cacheUser(owner)
	env.cacheUser(target)
	staleChild := cloneUserState(child)
	staleChild.Resources = make(models.AllowSet)
	env.cacheUser(staleChild)
	env.mustUpdateRedisUser(t, staleChild)

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected cache reconciliation update 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var response scopedResourceUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode cache reconciliation response: %v", err)
	}
	if response.MatchedCount != 2 || response.UpdatedCount != 0 || response.UnchangedCount != 2 {
		t.Fatalf("unexpected cache reconciliation response: %+v", response)
	}
	cachedChild, found := getUserByID(child.ID, env.p)
	if !found || cachedChild == nil || len(cachedChild.Resources) != 1 {
		t.Fatalf("expected reconciled child cache, found=%v user=%+v", found, cachedChild)
	}
	if _, ok := cachedChild.Resources["/v1"]; !ok {
		t.Fatalf("expected reconciled child cache /v1, got %#v", cachedChild.Resources)
	}
	redisChild, err := conf.Redis.GetUserByID(child.ID)
	if err != nil || redisChild == nil || len(redisChild.Resources) != 1 {
		t.Fatalf("expected reconciled child Redis state, user=%+v err=%v", redisChild, err)
	}
	if _, ok := redisChild.Resources["/v1"]; !ok {
		t.Fatalf("expected reconciled child Redis /v1, got %#v", redisChild.Resources)
	}
}

func TestScopedModelsReconcileStaleCacheForUnchangedRows(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "model-reconcile-owner", email: "model-reconcile-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "model-reconcile-target", email: "model-reconcile-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
	})
	child := env.createUser(t, testUserSeed{
		name: "model-reconcile-child", email: "model-reconcile-child@example.com",
		pid: target.ID, oid: owner.ID, dna: fmt.Sprintf("%s%d.", target.DNA, target.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	for _, user := range []*models.User{target, child} {
		user.AllowModels = models.AllowSet{"gpt*": struct{}{}}
		if err := env.p.user.UpdateUser(user); err != nil {
			t.Fatalf("failed to persist user %d model ACL: %v", user.ID, err)
		}
	}
	env.cacheUser(owner)
	env.cacheUser(target)
	staleChild := cloneUserState(child)
	staleChild.AllowModels = make(models.AllowSet)
	env.cacheUser(staleChild)
	env.mustUpdateRedisUser(t, staleChild)

	rec := env.performUpdate(t, owner.SecretKey, target.ID, `{"AllowModels":"-*,+gpt*","Scope":"tree"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected model cache reconciliation 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var response scopedResourceUpdateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode model reconciliation response: %v", err)
	}
	if response.Action != "update_models" || response.MatchedCount != 2 || response.UpdatedCount != 0 || response.AllowModelsUpdatedCount != 0 || response.UnchangedCount != 2 {
		t.Fatalf("unexpected model reconciliation response: %+v", response)
	}
	cachedChild, found := getUserByID(child.ID, env.p)
	if !found || cachedChild == nil {
		t.Fatalf("expected reconciled child cache, found=%v user=%+v", found, cachedChild)
	}
	if _, ok := cachedChild.AllowModels["gpt*"]; !ok || len(cachedChild.AllowModels) != 1 {
		t.Fatalf("expected reconciled child cache gpt*, got %#v", cachedChild.AllowModels)
	}
	redisChild, err := conf.Redis.GetUserByID(child.ID)
	if err != nil || redisChild == nil {
		t.Fatalf("expected reconciled child Redis state, user=%+v err=%v", redisChild, err)
	}
	if _, ok := redisChild.AllowModels["gpt*"]; !ok || len(redisChild.AllowModels) != 1 {
		t.Fatalf("expected reconciled child Redis gpt*, got %#v", redisChild.AllowModels)
	}
}

func TestAddUserInheritsResourcesFromLockedParent(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	owner := env.createUser(t, testUserSeed{
		name: "resource-locked-add-owner", email: "resource-locked-add-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	env.cacheUser(owner) // Keep an unrestricted pre-lock snapshot in memory.

	dbOwner := cloneUserState(owner)
	dbOwner.Resources = models.AllowSet{"/v1": struct{}{}}
	dbOwner.AllowModels = models.AllowSet{"gpt*": struct{}{}}
	if err := env.p.user.UpdateUser(dbOwner); err != nil {
		t.Fatalf("failed to persist locked parent resources: %v", err)
	}

	rec := env.performAdd(t, owner.SecretKey, `{"Name":"resource-locked-add-child","Email":"resource-locked-add-child@example.com","CreditGranted":0}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected child creation 200, got %d: %s", rec.Code, rec.Body.String())
	}
	child, err := env.p.user.GetByName("resource-locked-add-child")
	if err != nil || child == nil {
		t.Fatalf("failed to load created child: user=%v err=%v", child, err)
	}
	if len(child.Resources) != 1 {
		t.Fatalf("expected child to inherit one locked-parent resource, got %#v", child.Resources)
	}
	if _, ok := child.Resources["/v1"]; !ok {
		t.Fatalf("expected child to inherit locked-parent /v1, got %#v", child.Resources)
	}
	if _, ok := child.AllowModels["gpt*"]; !ok || len(child.AllowModels) != 1 {
		t.Fatalf("expected child to inherit locked-parent gpt* models, got %#v", child.AllowModels)
	}
	parentCache, found := getUserByID(owner.ID, env.p)
	if !found || parentCache == nil || len(parentCache.Resources) != 1 {
		t.Fatalf("expected refreshed parent cache resources, got found=%v user=%+v", found, parentCache)
	}
	if _, ok := parentCache.Resources["/v1"]; !ok {
		t.Fatalf("expected parent cache to retain /v1, got %#v", parentCache.Resources)
	}
	if _, ok := parentCache.AllowModels["gpt*"]; !ok || len(parentCache.AllowModels) != 1 {
		t.Fatalf("expected parent cache to retain gpt* models, got %#v", parentCache.AllowModels)
	}
	redisParent, err := conf.Redis.GetUserByID(owner.ID)
	if err != nil || redisParent == nil || len(redisParent.Resources) != 1 {
		t.Fatalf("expected refreshed parent Redis resources, user=%+v err=%v", redisParent, err)
	}
	if _, ok := redisParent.Resources["/v1"]; !ok {
		t.Fatalf("expected parent Redis to retain /v1, got %#v", redisParent.Resources)
	}
	if _, ok := redisParent.AllowModels["gpt*"]; !ok || len(redisParent.AllowModels) != 1 {
		t.Fatalf("expected parent Redis to retain gpt* models, got %#v", redisParent.AllowModels)
	}
}

func TestSignupCannotRestoreParentResourcesAfterScopedUpdate(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 0

	oldSingleTenant := conf.SingleTenant
	oldXAICredit := conf.XAICredit
	oldReferralRewardRate := conf.ReferralRewardRate
	oldGlobalEncryptionKey := GetGlobalEncryptionKey()
	oldHook := signParentCommittedHook
	oldScopeHook := scopedResourceAfterEnumerationHook
	conf.SingleTenant = true
	conf.XAICredit = 100
	conf.ReferralRewardRate = 0
	SetGlobalEncryptionKey(buildFixedLengthKey("", "signup-global-encryption", 32))
	t.Cleanup(func() {
		conf.SingleTenant = oldSingleTenant
		conf.XAICredit = oldXAICredit
		conf.ReferralRewardRate = oldReferralRewardRate
		SetGlobalEncryptionKey(oldGlobalEncryptionKey)
		signParentCommittedHook = oldHook
		scopedResourceAfterEnumerationHook = oldScopeHook
	})

	root := env.mustGetUser(t, 1)
	root.Resources = models.AllowSet{"/v1": struct{}{}}
	root.AllowModels = models.AllowSet{"gpt*": struct{}{}}
	if err := env.p.user.UpdateUser(root); err != nil {
		t.Fatalf("failed to persist signup parent resources: %v", err)
	}
	root.SecretKey = testSecretKey("root")
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)

	const signupEmail = "resource-signup-race@example.com"
	const signupCode = "654321"
	if err := conf.MailRedis.Set("sign:code:"+signupEmail, signupCode); err != nil {
		t.Fatalf("failed to seed signup code: %v", err)
	}

	parentCommitted := make(chan struct{})
	releaseSignup := make(chan struct{})
	signParentCommittedHook = func(parentID uint) {
		if parentID != root.ID {
			return
		}
		close(parentCommitted)
		<-releaseSignup
	}

	signupDone := make(chan SignResponse, 1)
	go func() {
		signupDone <- createAccountInternal(SignRequest{Email: signupEmail, Code: signupCode}, env.p)
	}()
	select {
	case <-parentCommitted:
	case <-time.After(3 * time.Second):
		t.Fatal("signup did not reach the post-commit hook")
	}

	scopeEnumerated := make(chan struct{})
	scopedResourceAfterEnumerationHook = func(targetID uint) {
		if targetID == root.ID {
			close(scopeEnumerated)
		}
	}
	scopeDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/x-users/%d", root.ID), nil)
		rec := httptest.NewRecorder()
		updatePermissionsWithScope(
			rec,
			req,
			env.p,
			cloneUserState(root),
			cloneUserState(root),
			scopedPermissionCommands{
				Resources: "-*,+/v1/responses", AllowModels: "-*,+gpt-4*",
				UpdateResources: true, UpdateModels: true,
			},
			resourceUpdateScopeTree,
			false,
		)
		scopeDone <- rec
	}()
	select {
	case <-scopeEnumerated:
	case <-time.After(3 * time.Second):
		t.Fatal("scoped update did not reach the pre-lock enumeration hook")
	}
	select {
	case rec := <-scopeDone:
		t.Fatalf("scoped update bypassed signup's runtime parent lock: %d %s", rec.Code, rec.Body.String())
	case <-time.After(100 * time.Millisecond):
	}

	close(releaseSignup)
	var signupResponse SignResponse
	select {
	case signupResponse = <-signupDone:
	case <-time.After(3 * time.Second):
		t.Fatal("signup did not finish after releasing hook")
	}
	if !signupResponse.Success {
		t.Fatalf("expected signup success, got %+v", signupResponse)
	}

	var scopeResponse *httptest.ResponseRecorder
	select {
	case scopeResponse = <-scopeDone:
	case <-time.After(3 * time.Second):
		t.Fatal("scoped update did not finish after signup")
	}
	if scopeResponse.Code != http.StatusOK {
		t.Fatalf("expected concurrent scoped update 200, got %d: %s", scopeResponse.Code, scopeResponse.Body.String())
	}

	assertRestricted := func(label string, resources models.AllowSet) {
		t.Helper()
		if len(resources) != 1 {
			t.Fatalf("%s expected one final resource, got %#v", label, resources)
		}
		if _, ok := resources["/v1/responses"]; !ok {
			t.Fatalf("%s expected final /v1/responses resource, got %#v", label, resources)
		}
	}
	assertRestricted("parent DB", env.mustGetUser(t, root.ID).Resources)
	assertModelsRestricted := func(label string, allowModels models.AllowSet) {
		t.Helper()
		if _, ok := allowModels["gpt-4*"]; !ok || len(allowModels) != 1 {
			t.Fatalf("%s expected final gpt-4* models, got %#v", label, allowModels)
		}
	}
	assertModelsRestricted("parent DB", env.mustGetUser(t, root.ID).AllowModels)
	cachedRoot, found := getUserByID(root.ID, env.p)
	if !found || cachedRoot == nil {
		t.Fatal("expected parent runtime cache after concurrent update")
	}
	assertRestricted("parent cache", cachedRoot.Resources)
	assertModelsRestricted("parent cache", cachedRoot.AllowModels)
	redisRoot, err := conf.Redis.GetUserByID(root.ID)
	if err != nil || redisRoot == nil {
		t.Fatalf("failed to read parent Redis state: user=%+v err=%v", redisRoot, err)
	}
	assertRestricted("parent Redis", redisRoot.Resources)
	assertModelsRestricted("parent Redis", redisRoot.AllowModels)
	created, err := env.p.user.GetByNameOrEmail("", signupEmail)
	if err != nil || created == nil {
		t.Fatalf("failed to load signed-up child: user=%+v err=%v", created, err)
	}
	assertRestricted("signed-up child DB", created.Resources)
	assertModelsRestricted("signed-up child DB", created.AllowModels)
}

func TestScopedResourcesRejectsMixedFieldsAndInvalidScope(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name: "resource-invalid-owner", email: "resource-invalid-owner@example.com",
		pid: 1, oid: 0, dna: ".1.", rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	target := env.createUser(t, testUserSeed{
		name: "resource-invalid-target", email: "resource-invalid-target@example.com",
		pid: owner.ID, oid: owner.ID, dna: fmt.Sprintf(".1.%d.", owner.ID), rates: 1, level: 1, gear: 1, role: 1, factor: 1,
		tpd: conf.TPDThreshold + 1, userLimit: 1,
	})
	env.cacheUser(owner)
	env.cacheUser(target)

	mixed := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree","Alias":"changed-alias"}`)
	if mixed.Code != http.StatusBadRequest || !strings.Contains(mixed.Body.String(), "only support Resources") {
		t.Fatalf("expected mixed scoped update rejection, got %d: %s", mixed.Code, mixed.Body.String())
	}
	invalid := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"family"}`)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "Invalid Scope") {
		t.Fatalf("expected invalid scope rejection, got %d: %s", invalid.Code, invalid.Body.String())
	}
	duplicate := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree","scope":"descendants"}`)
	if duplicate.Code != http.StatusBadRequest || !strings.Contains(duplicate.Body.String(), "Duplicate field") {
		t.Fatalf("expected duplicate scope rejection, got %d: %s", duplicate.Code, duplicate.Body.String())
	}
	exactDuplicate := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree","Scope":"descendants"}`)
	if exactDuplicate.Code != http.StatusBadRequest || !strings.Contains(exactDuplicate.Body.String(), "Duplicate field") {
		t.Fatalf("expected exact duplicate scope rejection, got %d: %s", exactDuplicate.Code, exactDuplicate.Body.String())
	}
	duplicateResources := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Resources":"-*,+/messages","Scope":"tree"}`)
	if duplicateResources.Code != http.StatusBadRequest || !strings.Contains(duplicateResources.Body.String(), "Duplicate field") {
		t.Fatalf("expected duplicate resources rejection, got %d: %s", duplicateResources.Code, duplicateResources.Body.String())
	}
	duplicateDryRun := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":"tree","DryRun":true,"DryRun":false}`)
	if duplicateDryRun.Code != http.StatusBadRequest || !strings.Contains(duplicateDryRun.Body.String(), "Duplicate field") {
		t.Fatalf("expected duplicate dry-run rejection, got %d: %s", duplicateDryRun.Code, duplicateDryRun.Body.String())
	}
	nullScope := env.performUpdate(t, owner.SecretKey, target.ID, `{"Resources":"-*,+/v1","Scope":null}`)
	if nullScope.Code != http.StatusBadRequest || !strings.Contains(nullScope.Body.String(), "Invalid Scope") {
		t.Fatalf("expected null scope rejection, got %d: %s", nullScope.Code, nullScope.Body.String())
	}
	if got := env.mustGetUser(t, target.ID); len(got.Resources) != 0 || got.Alias == "changed-alias" {
		t.Fatalf("invalid requests mutated target: resources=%#v alias=%q", got.Resources, got.Alias)
	}
}

func TestOwnerPermissionWildcardsKeepChildWithinParentBounds(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name:          "permission-parent-owner",
		email:         "permission-parent-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	owner.AllowIPs["10.0.0.1"] = struct{}{}
	owner.AllowModels["gpt*"] = struct{}{}
	owner.AllowLevels[2] = struct{}{}
	owner.ModelLimits["gpt*"] = models.ModelLimit{
		RPM: 10,
		RPH: 20,
		RPD: 30,
		TPM: 1000,
		TPH: 2000,
		TPD: 3000,
	}
	env.p.ownerLevels[owner.ID] = models.LevelSet{1: struct{}{}, 2: struct{}{}, 3: struct{}{}}
	if err := env.p.user.UpdateUser(owner); err != nil {
		t.Fatalf("failed to persist owner permissions: %v", err)
	}
	env.mustUpdateRedisUser(t, owner)

	child := env.createUser(t, testUserSeed{
		name:          "permission-child",
		email:         "permission-child@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(owner)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"AllowIPs":"*","AllowModels":"*","AllowLevels":"*","ModelLimits":"*"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected wildcard reset to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if _, ok := updated.AllowIPs["10.0.0.1"]; !ok || len(updated.AllowIPs) != 1 {
		t.Fatalf("expected child IPs to inherit parent restriction, got %#v", updated.AllowIPs)
	}
	if _, ok := updated.AllowModels["gpt*"]; !ok || len(updated.AllowModels) != 1 {
		t.Fatalf("expected child models to inherit parent restriction, got %#v", updated.AllowModels)
	}
	if _, ok := updated.AllowLevels[1]; !ok || len(updated.AllowLevels) != 2 {
		t.Fatalf("expected child levels to include current and parent levels, got %#v", updated.AllowLevels)
	}
	if _, ok := updated.AllowLevels[2]; !ok {
		t.Fatalf("expected child levels to inherit parent level 2, got %#v", updated.AllowLevels)
	}
	if limit, ok := updated.ModelLimits["gpt*"]; !ok || limit.RPM != 10 || len(updated.ModelLimits) != 1 {
		t.Fatalf("expected child model limits to inherit parent restriction, got %#v", updated.ModelLimits)
	}

	rec = env.performUpdate(t, owner.SecretKey, child.ID, `{"AllowIPs":"-*,+10.0.0.1,+192.168.0.1","AllowModels":"-*,+gpt*,+claude*","AllowLevels":"-*,+2,+3","ModelLimits":"-gpt*"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected bounded explicit update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated = env.mustGetUser(t, child.ID)
	if _, ok := updated.AllowIPs["10.0.0.1"]; !ok || len(updated.AllowIPs) != 1 {
		t.Fatalf("expected child IPs to stay within parent restriction, got %#v", updated.AllowIPs)
	}
	if _, ok := updated.AllowModels["gpt*"]; !ok || len(updated.AllowModels) != 1 {
		t.Fatalf("expected child models to stay within parent restriction, got %#v", updated.AllowModels)
	}
	if _, ok := updated.AllowLevels[1]; !ok || len(updated.AllowLevels) != 2 {
		t.Fatalf("expected child levels to keep current and allowed parent levels, got %#v", updated.AllowLevels)
	}
	if _, ok := updated.AllowLevels[2]; !ok {
		t.Fatalf("expected child levels to keep parent level 2, got %#v", updated.AllowLevels)
	}
	if limit, ok := updated.ModelLimits["gpt*"]; !ok || limit.RPM != 10 || len(updated.ModelLimits) != 1 {
		t.Fatalf("expected child model limits to keep parent restriction, got %#v", updated.ModelLimits)
	}
}

func TestOwnerPartialPermissionUpdatesTrimStaleOutOfBoundsEntries(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name:          "partial-bound-owner",
		email:         "partial-bound-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	owner.Resources["/v1"] = struct{}{}
	owner.AllowIPs["10.0.0.0/8"] = struct{}{}
	owner.AllowModels["gpt*"] = struct{}{}
	owner.AllowLevels[2] = struct{}{}
	env.p.ownerLevels[owner.ID] = models.LevelSet{1: struct{}{}, 2: struct{}{}, 3: struct{}{}}
	if err := env.p.user.UpdateUser(owner); err != nil {
		t.Fatalf("failed to persist owner permissions: %v", err)
	}
	env.mustUpdateRedisUser(t, owner)

	child := env.createUser(t, testUserSeed{
		name:          "partial-bound-child",
		email:         "partial-bound-child@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child.Resources["/v1/responses"] = struct{}{}
	child.Resources["/v2/messages"] = struct{}{}
	child.AllowIPs["10.1.2.3"] = struct{}{}
	child.AllowIPs["192.168.0.1"] = struct{}{}
	child.AllowModels["gpt-4o"] = struct{}{}
	child.AllowModels["claude-3"] = struct{}{}
	child.AllowLevels[2] = struct{}{}
	child.AllowLevels[3] = struct{}{}
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("failed to persist child stale permissions: %v", err)
	}
	env.mustUpdateRedisUser(t, child)
	env.cacheUser(owner)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"Resources":"-/v1/responses","AllowIPs":"-10.1.2.3","AllowModels":"-gpt-4o","AllowLevels":"-2"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected partial permission update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if _, ok := updated.Resources["/v1"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected stale resources to collapse to operator resources, got %#v", updated.Resources)
	}
	if _, ok := updated.AllowIPs["10.0.0.0/8"]; !ok || len(updated.AllowIPs) != 1 {
		t.Fatalf("expected stale IPs to collapse to operator IPs, got %#v", updated.AllowIPs)
	}
	if _, ok := updated.AllowModels["gpt*"]; !ok || len(updated.AllowModels) != 1 {
		t.Fatalf("expected stale models to collapse to operator models, got %#v", updated.AllowModels)
	}
	if _, ok := updated.AllowLevels[3]; ok {
		t.Fatalf("expected stale level 3 to be removed, got %#v", updated.AllowLevels)
	}
	if _, ok := updated.AllowLevels[1]; !ok || len(updated.AllowLevels) != 1 {
		t.Fatalf("expected only current level to remain after partial level removal, got %#v", updated.AllowLevels)
	}
}

func TestNonOwnerUpdateInheritsOperatorResourcesAndModelLimits(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	owner := env.createUser(t, testUserSeed{
		name:          "non-owner-bound-owner",
		email:         "non-owner-bound-owner@example.com",
		pid:           1,
		oid:           0,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	parent := env.createUser(t, testUserSeed{
		name:          "non-owner-bound-parent",
		email:         "non-owner-bound-parent@example.com",
		pid:           owner.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 200, Balance: 200, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	parent.Resources["/v1/responses"] = struct{}{}
	parent.ModelLimits["gpt*"] = models.ModelLimit{
		RPM: 10,
		RPH: 20,
		RPD: 30,
		TPM: 1000,
		TPH: 2000,
		TPD: 3000,
	}
	if err := env.p.user.UpdateUser(parent); err != nil {
		t.Fatalf("failed to persist parent restrictions: %v", err)
	}
	env.mustUpdateRedisUser(t, parent)

	child := env.createUser(t, testUserSeed{
		name:          "non-owner-bound-child",
		email:         "non-owner-bound-child@example.com",
		pid:           parent.ID,
		oid:           owner.ID,
		dna:           fmt.Sprintf(".1.%d.%d.", owner.ID, parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(owner)
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"Alias":"bounded-child"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected non-owner update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}
	updated := env.mustGetUser(t, child.ID)
	if _, ok := updated.Resources["/v1/responses"]; !ok || len(updated.Resources) != 1 {
		t.Fatalf("expected child resources to inherit operator restriction, got %#v", updated.Resources)
	}
	if limit, ok := updated.ModelLimits["gpt*"]; !ok || limit.RPM != 10 || len(updated.ModelLimits) != 1 {
		t.Fatalf("expected child model limits to inherit operator restriction, got %#v", updated.ModelLimits)
	}
}

func TestRole3UserBelowDelegationThresholdCanAddDirectChildButFreezesChildUserLimit(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	user := env.createUser(t, testUserSeed{
		name:          "subscriptionlimited",
		email:         "subscriptionlimited@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          3,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(user)

	addRec := env.performAdd(t, user.SecretKey, `{"Name":"role3-direct-child","Email":"role3-direct-child@example.com","CreditGranted":10,"UserLimit":3}`)
	if addRec.Code != http.StatusOK {
		t.Fatalf("expected role 3 add request below delegation threshold to succeed, got %d: %s", addRec.Code, addRec.Body.String())
	}

	child, err := env.p.user.GetByName("role3-direct-child")
	if err != nil {
		t.Fatalf("failed to load created role 3 direct child: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created role 3 direct child to exist")
	}
	if child.PID != user.ID {
		t.Fatalf("expected created role 3 direct child pid %d, got %d", user.ID, child.PID)
	}
	if child.UserLimit != 0 {
		t.Fatalf("expected child user limit to be frozen to 0 below delegation threshold, got %d", child.UserLimit)
	}
}

func TestQuotaExhaustedUserKeepsManagerAccessButCannotAddSubUsers(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.UserApiBalance = 100

	parent := env.createUser(t, testUserSeed{
		name:          "quotafullparent",
		email:         "quotafullparent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     1,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "quotafullchild",
		email:         "quotafullchild@example.com",
		pid:           parent.ID,
		oid:           parent.OID,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           0,
		userLimit:     0,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	statusRec := env.performDashboardStatus(t, parent)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected dashboard status 200, got %d: %s", statusRec.Code, statusRec.Body.String())
	}

	var status UserStatus
	if err := json.NewDecoder(statusRec.Body).Decode(&status); err != nil {
		t.Fatalf("failed to decode dashboard status: %v", err)
	}
	if !status.Manage {
		t.Fatalf("expected quota-exhausted user to keep manager access for existing sub-users")
	}

	usersRec := env.performUsersGet(t, parent.SecretKey, "/x-users")
	if usersRec.Code != http.StatusOK {
		t.Fatalf("expected quota-exhausted user list request to succeed, got %d: %s", usersRec.Code, usersRec.Body.String())
	}

	addRec := env.performAdd(t, parent.SecretKey, `{"Name":"new-quota-child","Email":"new-quota-child@example.com","CreditGranted":10}`)
	if addRec.Code != http.StatusForbidden {
		t.Fatalf("expected quota-exhausted add request to return 403, got %d: %s", addRec.Code, addRec.Body.String())
	}
	if !strings.Contains(addRec.Body.String(), "remaining sub-user quota") {
		t.Fatalf("expected quota exhaustion message, got %s", addRec.Body.String())
	}
}

func TestAddUserKeepsExplicitUserLimit(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "manual-limit-parent",
		email:         "manual-limit-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)

	rec := env.performAdd(t, parent.SecretKey, `{"Name":"manual-limit-child","Email":"manual-limit-child@example.com","CreditGranted":500,"UserLimit":3}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected add request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	child, err := env.p.user.GetByName("manual-limit-child")
	if err != nil {
		t.Fatalf("failed to load created child: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created child to exist")
	}
	if child.UserLimit != 3 {
		t.Fatalf("expected explicit user limit 3 to be preserved, got %d", child.UserLimit)
	}
}

func TestAddUserDefaultsUserLimitToZeroWhenOmitted(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "implicit-limit-parent",
		email:         "implicit-limit-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 500, Balance: 500, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(parent)

	rec := env.performAdd(t, parent.SecretKey, `{"Name":"implicit-limit-child","Email":"implicit-limit-child@example.com","CreditGranted":500}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected add request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	child, err := env.p.user.GetByName("implicit-limit-child")
	if err != nil {
		t.Fatalf("failed to load created child: %v", err)
	}
	if child == nil {
		t.Fatalf("expected created child to exist")
	}
	if child.UserLimit != 0 {
		t.Fatalf("expected omitted user limit to default to 0, got %d", child.UserLimit)
	}
}

func TestUpdateUserDoesNotAutoAdjustLimitsWhenRecharged(t *testing.T) {
	env := newHandlerTestEnv(t)

	owner := env.createUser(t, testUserSeed{
		name:          "stable-limit-owner",
		email:         "stable-limit-owner@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "stable-limit-child",
		email:         "stable-limit-child@example.com",
		pid:           owner.ID,
		oid:           owner.OID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     2,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child.HardLimit = 50
	if err := env.p.user.UpdateUser(child); err != nil {
		t.Fatalf("failed to persist child limits: %v", err)
	}
	env.cacheUser(owner)
	env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, `{"CreditGranted":500}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected update request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if updated.UserLimit != 2 {
		t.Fatalf("expected user limit to remain 2 after recharge, got %d", updated.UserLimit)
	}
	if updated.HardLimit != 50 {
		t.Fatalf("expected hard limit to remain 50 after recharge, got %.2f", updated.HardLimit)
	}
}

func TestUpdateUserKeepsStoredUserLimitWhenTPDFallsBelowThreshold(t *testing.T) {
	env := newHandlerTestEnv(t)

	owner := env.createUser(t, testUserSeed{
		name:          "tpd-limit-owner",
		email:         "tpd-limit-owner@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 10,
		userLimit:     80,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "tpd-limit-child",
		email:         "tpd-limit-child@example.com",
		pid:           owner.ID,
		oid:           owner.OID,
		dna:           fmt.Sprintf(".1.%d.", owner.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 10,
		userLimit:     6,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	env.cacheUser(owner)
	child = env.cacheUser(child)

	rec := env.performUpdate(t, owner.SecretKey, child.ID, fmt.Sprintf(`{"TPD":%d}`, conf.TPDThreshold-1))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected update request to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if updated.UserLimit != 6 {
		t.Fatalf("expected configured user limit 6 to be preserved, got %d", updated.UserLimit)
	}

	updated.SecretKey = child.SecretKey
	statusRec := env.performDashboardStatus(t, updated)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected dashboard status 200, got %d: %s", statusRec.Code, statusRec.Body.String())
	}

	var status UserStatus
	if err := json.NewDecoder(statusRec.Body).Decode(&status); err != nil {
		t.Fatalf("failed to decode dashboard status: %v", err)
	}
	if status.Manage {
		t.Fatalf("expected low-TPD user to lose manager access even with stored user limit")
	}
}

func TestUpdateUserByPathName(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "pathnameparent",
		email:         "pathnameparent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "pathupdatechild",
		email:         "pathupdatechild@example.com",
		pid:           parent.ID,
		oid:           parent.OID,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     0,
		creditBalance: models.CreditBalance{},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	req := httptest.NewRequest(http.MethodPut, "/x-users/"+child.Name, strings.NewReader(`{"Alias":"pathalias"}`))
	req.Header.Set("Authorization", "Bearer "+parent.SecretKey)
	req.Header.Set("Content-Type", "application/json")
	pathRec := httptest.NewRecorder()
	UsersHandler(env.p)(pathRec, req)
	if pathRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", pathRec.Code, pathRec.Body.String())
	}

	childDB := env.mustGetUser(t, child.ID)
	if childDB.Alias != "pathalias" {
		t.Fatalf("expected child alias updated via path name, got %q", childDB.Alias)
	}
}

func TestDeleteUserByQueryName(t *testing.T) {
	env := newHandlerTestEnv(t)

	parent := env.createUser(t, testUserSeed{
		name:          "querydeleteparent",
		email:         "querydeleteparent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     10,
		userN:         1,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	child := env.createUser(t, testUserSeed{
		name:          "querydeletechild",
		email:         "querydeletechild@example.com",
		pid:           parent.ID,
		oid:           parent.OID,
		dna:           fmt.Sprintf(".1.%d.", parent.ID),
		rates:         1,
		level:         1,
		gear:          1,
		role:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     0,
		creditBalance: models.CreditBalance{{Amount: 10, Balance: 10, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performDeleteQuery(t, parent.SecretKey, "name="+url.QueryEscape(child.Name))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := env.p.user.Get(child.ID); err == nil {
		t.Fatalf("expected child to be deleted")
	}
}

func TestRotateSelfKeyRefreshesRuntimeCacheAndRejectsOldKey(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "rotateselfcache",
		email:         "rotateselfcache@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(user)

	oldKey := user.SecretKey
	newKey := testSecretKey("rotateselfcache-new")
	confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
	req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, confirm)))
	req.Header.Set("Authorization", "Bearer "+oldKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	rotateSelfKey(rec, req, env.p)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected rotation to return 200, got %d: %s", rec.Code, rec.Body.String())
	}

	cached := env.mustGetCachedUser(t, user.ID)
	if cached.PartialKey != newKey[len(newKey)-20:] {
		t.Fatalf("expected runtime cache partial to be rotated, got %q", cached.PartialKey)
	}
	if _, ok := env.p.keyToIDCache.Load(oldKey); ok {
		t.Fatalf("expected old key mapping to be removed from runtime cache")
	}
	if credential, ok := env.p.keyToIDCache.Load(newKey); !ok || credential.(cachedCredential).id != user.ID {
		t.Fatalf("expected new key mapping to be available in runtime cache")
	}
	if conf.Redis.Exists("id:" + oldKey[len(oldKey)-20:]) {
		t.Fatalf("expected old partial mapping to be removed from Redis")
	}

	oldReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	oldReq.Header.Set("Authorization", "Bearer "+oldKey)
	if ctx, status, err := authenticateRequest(oldReq, env.p); err == nil || status != http.StatusUnauthorized || ctx != nil {
		t.Fatalf("expected old key to be rejected after rotation, status=%d ctx=%v err=%v", status, ctx, err)
	}

	newReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	newReq.Header.Set("Authorization", "Bearer "+newKey)
	if ctx, status, err := authenticateRequest(newReq, env.p); err != nil || status != http.StatusOK || ctx == nil || ctx.User.ID != user.ID {
		t.Fatalf("expected new key to authenticate after rotation, status=%d ctx=%v err=%v", status, ctx, err)
	}
}

func TestRotateSelfKeyRejectsImmediateRepeat(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "rotateselfcooldown",
		email:         "rotateselfcooldown@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(user)

	oldKey := user.SecretKey
	firstNewKey := testSecretKey("rotateselfcooldown-first")
	secondNewKey := testSecretKey("rotateselfcooldown-second")
	confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"

	firstReq := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, firstNewKey, confirm)))
	firstReq.Header.Set("Authorization", "Bearer "+oldKey)
	firstReq.Header.Set("Content-Type", "application/json")
	firstRec := httptest.NewRecorder()
	rotateSelfKey(firstRec, firstReq, env.p)
	if firstRec.Code != http.StatusOK {
		t.Fatalf("expected first rotation to return 200, got %d: %s", firstRec.Code, firstRec.Body.String())
	}

	secondReq := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, secondNewKey, confirm)))
	secondReq.Header.Set("Authorization", "Bearer "+firstNewKey)
	secondReq.Header.Set("Content-Type", "application/json")
	secondRec := httptest.NewRecorder()
	rotateSelfKey(secondRec, secondReq, env.p)
	if secondRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected immediate repeat rotation to return 429, got %d: %s", secondRec.Code, secondRec.Body.String())
	}
	if secondRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected repeat rotation response to include Retry-After")
	}
	if !strings.Contains(secondRec.Body.String(), "regenerated recently") {
		t.Fatalf("expected cooldown error message, got %s", secondRec.Body.String())
	}

	dbUser := env.mustGetUser(t, user.ID)
	if dbUser.PartialKey != firstNewKey[len(firstNewKey)-20:] {
		t.Fatalf("expected DB partial to remain at first rotated key, got %q", dbUser.PartialKey)
	}
	decryptedSecretKey, err := xcrypto.Decrypt(dbUser.SecretKey, firstNewKey)
	if err != nil {
		t.Fatalf("failed to decrypt DB secret key with first rotated key: %v", err)
	}
	if decryptedSecretKey != firstNewKey {
		t.Fatalf("expected DB secret key to remain first rotated key")
	}
}

func TestAuthenticateRequestRejectsStaleKeyToIDMappingAfterRotation(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "staleauthmapping",
		email:         "staleauthmapping@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	env.cacheUser(user)

	oldKey := user.SecretKey
	newKey := testSecretKey("staleauthmapping-new")
	dbUser := env.mustGetUser(t, user.ID)
	decryptedEncryptionKey, err := xcrypto.Decrypt(dbUser.EncryptionKey, oldKey)
	if err != nil {
		t.Fatalf("failed to decrypt user encryption key: %v", err)
	}
	dbUser.EncryptionKey, err = xcrypto.Encrypt(decryptedEncryptionKey, newKey)
	if err != nil {
		t.Fatalf("failed to re-encrypt user encryption key: %v", err)
	}
	dbUser.SecretKey, err = xcrypto.Encrypt(newKey, newKey)
	if err != nil {
		t.Fatalf("failed to encrypt rotated key: %v", err)
	}
	dbUser.PartialKey = newKey[len(newKey)-20:]
	if err := env.p.user.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to persist rotated user: %v", err)
	}
	if err := conf.Redis.UpdateUser(dbUser); err != nil {
		t.Fatalf("failed to update rotated Redis user: %v", err)
	}

	cacheKey := user.ID
	env.p.userCache.Store(cacheKey, cloneUserState(dbUser))
	env.p.rememberUserKey(oldKey, user)

	oldReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	oldReq.Header.Set("Authorization", "Bearer "+oldKey)
	if ctx, status, err := authenticateRequest(oldReq, env.p); err == nil || status != http.StatusUnauthorized || ctx != nil {
		t.Fatalf("expected stale old key mapping to be rejected, status=%d ctx=%v err=%v", status, ctx, err)
	}
	if _, ok := env.p.keyToIDCache.Load(oldKey); ok {
		t.Fatalf("expected stale old key mapping to be pruned")
	}

	newReq := httptest.NewRequest(http.MethodGet, "/x-users", nil)
	newReq.Header.Set("Authorization", "Bearer "+newKey)
	if ctx, status, err := authenticateRequest(newReq, env.p); err != nil || status != http.StatusOK || ctx == nil || ctx.User.ID != user.ID {
		t.Fatalf("expected new key to authenticate, status=%d ctx=%v err=%v", status, ctx, err)
	}
}

func TestRotateSelfKeyPreservesLatestUsageAndQueuedSnapshotsCannotRevertKey(t *testing.T) {
	env := newHandlerTestEnv(t)

	user := env.createUser(t, testUserSeed{
		name:          "rotateselfusage",
		email:         "rotateselfusage@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          1,
		factor:        1,
		tpd:           conf.TPDThreshold + 1,
		userLimit:     8,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-2 * time.Minute),
	})
	cached := env.cacheUser(user)
	cached.CreditUsed = 12.5
	cached.Requests = 7
	cached.CreditBalance = models.UpdateBalance(cached.CreditBalance, -12.5, "Deduction")
	cached.UpdatedAt = time.Now().Add(-time.Minute)
	env.mustUpdateRedisUser(t, cached)

	env.p.userChan <- userItem{ID: user.ID}
	oldKey := user.SecretKey
	newKey := testSecretKey("rotateselfusage-new")
	confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
	req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, confirm)))
	req.Header.Set("Authorization", "Bearer "+oldKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	rotateSelfKey(rec, req, env.p)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected rotation to return 200, got %d: %s", rec.Code, rec.Body.String())
	}

	dbUser := env.mustGetUser(t, user.ID)
	if dbUser.PartialKey != newKey[len(newKey)-20:] {
		t.Fatalf("expected DB partial to be rotated, got %q", dbUser.PartialKey)
	}
	decryptedSecretKey, err := xcrypto.Decrypt(dbUser.SecretKey, newKey)
	if err != nil {
		t.Fatalf("failed to decrypt rotated DB secret key: %v", err)
	}
	if decryptedSecretKey != newKey {
		t.Fatalf("expected DB secret key to decrypt to new key")
	}
	if !floatEquals(dbUser.CreditUsed, 12.5) || dbUser.Requests != 7 {
		t.Fatalf("expected DB usage to be preserved, credit_used=%.6f requests=%d", dbUser.CreditUsed, dbUser.Requests)
	}
	if got := models.CalculateBalance(dbUser.CreditBalance); !floatEquals(got, 87.5) {
		t.Fatalf("expected DB balance 87.5, got %.6f", got)
	}

	redisUser, err := conf.Redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatalf("failed to load rotated Redis user: %v", err)
	}
	if redisUser.PartialKey != newKey[len(newKey)-20:] {
		t.Fatalf("expected Redis partial to be rotated, got %q", redisUser.PartialKey)
	}
	if !floatEquals(redisUser.CreditUsed, 12.5) || redisUser.Requests != 7 {
		t.Fatalf("expected Redis usage to be preserved, credit_used=%.6f requests=%d", redisUser.CreditUsed, redisUser.Requests)
	}

	// A queued ID must use the current key and all subsequent live usage.
	cached.CreditUsed += 3
	cached.Requests += 2
	cached.CreditBalance = models.UpdateBalance(cached.CreditBalance, -3, "Deduction")
	if err := env.p.persistUserUsage((<-env.p.userChan).ID); err != nil {
		t.Fatal(err)
	}
	reconciled, err := conf.Redis.GetUserByID(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.PartialKey != newKey[len(newKey)-20:] {
		t.Fatalf("expected reconciled queued snapshot to keep rotated partial, got %q", reconciled.PartialKey)
	}
	if !floatEquals(reconciled.CreditUsed, 15.5) || reconciled.Requests != 9 {
		t.Fatalf("expected reconciled queued snapshot usage to be merged, credit_used=%.6f requests=%d", reconciled.CreditUsed, reconciled.Requests)
	}
	if got := models.CalculateBalance(reconciled.CreditBalance); !floatEquals(got, 84.5) {
		t.Fatalf("expected reconciled balance 84.5, got %.6f", got)
	}
}

func TestUpdateUserModelMapperSkipsMissingTargetModel(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := env.createUser(t, testUserSeed{
		name:      "mapper-skip-missing",
		email:     "mapper-skip-missing@example.com",
		pid:       root.ID,
		oid:       root.ID,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"ModelMapper":"*=101,gpt-5.2*=missing-model-2026"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if got := updated.ModelMapper["*"]; got != "101" {
		t.Fatalf("expected valid mapper to be saved, got %q in %#v", got, updated.ModelMapper)
	}
	if _, ok := updated.ModelMapper["gpt-5.2*"]; ok {
		t.Fatalf("expected mapper with missing target model to be skipped, got %#v", updated.ModelMapper)
	}
}

func TestUpdateUserModelMapperStillRejectsInvalidFormat(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	child := env.createUser(t, testUserSeed{
		name:      "mapper-invalid-format",
		email:     "mapper-invalid-format@example.com",
		pid:       root.ID,
		oid:       root.ID,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})

	rec := env.performUpdate(t, root.SecretKey, child.ID, `{"ModelMapper":"not-a-mapping"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), invalidModelMapperMessage) {
		t.Fatalf("expected invalid mapper error, got %s", rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if len(updated.ModelMapper) != 0 {
		t.Fatalf("expected invalid format to leave mapper unchanged, got %#v", updated.ModelMapper)
	}
}

func TestNonOwnerUpdateUserModelMapperSkipsMissingTargetModel(t *testing.T) {
	env := newHandlerTestEnv(t)
	parent := env.createUser(t, testUserSeed{
		name:      "mapper-non-owner-parent",
		email:     "mapper-non-owner-parent@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 10,
		creditBalance: models.CreditBalance{
			{Amount: 100, Balance: 100, Reference: "parent", ExpiresAt: integrationTestFutureTime(1, 0)},
		},
	})
	child := env.createUser(t, testUserSeed{
		name:      "mapper-non-owner-child",
		email:     "mapper-non-owner-child@example.com",
		pid:       parent.ID,
		oid:       1,
		dna:       fmt.Sprintf(".1.%d.", parent.ID),
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	env.cacheUser(parent)
	env.cacheUser(child)

	rec := env.performUpdate(t, parent.SecretKey, child.ID, `{"ModelMapper":"*=101,gpt-5.2*=missing-model-2026"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	updated := env.mustGetUser(t, child.ID)
	if got := updated.ModelMapper["*"]; got != "101" {
		t.Fatalf("expected valid mapper to be saved, got %q in %#v", got, updated.ModelMapper)
	}
	if _, ok := updated.ModelMapper["gpt-5.2*"]; ok {
		t.Fatalf("expected mapper with missing target model to be skipped, got %#v", updated.ModelMapper)
	}
}

func (env *handlerTestEnv) createUser(t *testing.T, seed testUserSeed) *models.User {
	t.Helper()

	rawSecret := testSecretKey(seed.name)
	ownerEncryptionKey := buildFixedLengthKey("", "enc-"+seed.name, 32)
	encryptionKey, err := xcrypto.Encrypt(ownerEncryptionKey, rawSecret)
	if err != nil {
		t.Fatalf("failed to prepare encryption key for %s: %v", seed.name, err)
	}
	user := &models.User{
		OID:            seed.oid,
		PID:            seed.pid,
		DNA:            seed.dna,
		Name:           seed.name,
		Email:          seed.email,
		Level:          max(seed.level, 1),
		Gear:           max(seed.gear, 1),
		Role:           seed.role,
		Rates:          max(seed.rates, 1),
		Factor:         max(seed.factor, 1),
		CreditBalance:  append(models.CreditBalance(nil), seed.creditBalance...),
		ChargeAmount:   models.CalculateBalance(seed.creditBalance),
		DailyLimit:     conf.MaxCreditLimit,
		HardLimit:      conf.MaxCreditLimit,
		SoftLimit:      conf.MaxCreditLimit,
		RPM:            999999999999999999,
		RPH:            999999999999999999,
		RPD:            999999999999999999,
		TPM:            999999999999999999,
		TPH:            999999999999999999,
		TPD:            max(seed.tpd, conf.TPDThreshold+1),
		UserLimit:      seed.userLimit,
		UserN:          seed.userN,
		EncryptionKey:  encryptionKey,
		SecretKey:      rawSecret,
		PublicKey:      testPublicKey(seed.name),
		Resources:      make(models.AllowSet),
		AllowIPs:       make(models.AllowSet),
		AllowModels:    make(models.AllowSet),
		AllowLevels:    models.LevelSet{max(seed.level, 1): struct{}{}},
		AllowedDomains: make(models.AllowSet),
		ModelLimits:    make(models.ModelLimits),
		ModelMapper:    make(models.ModelMapper),
		LevelMapper:    make(models.LevelMapper),
		BillingEmail:   seed.email,
		Alias:          seed.name,
		Status:         true,
		Suspended:      false,
		CreatedAt:      seed.updatedAt,
		UpdatedAt:      seed.updatedAt,
	}
	if user.CreatedAt.IsZero() {
		user.CreatedAt = time.Now()
	}
	if user.UpdatedAt.IsZero() {
		user.UpdatedAt = time.Now()
	}

	if err := env.p.user.Add(user); err != nil {
		t.Fatalf("failed to add user %s: %v", seed.name, err)
	}

	runtimeUser := cloneUserState(user)
	runtimeUser.SecretKey = rawSecret
	runtimeUser.PartialKey = rawSecret[len(rawSecret)-20:]
	runtimeUser.VirtualLevel = runtimeUser.Level
	runtimeUser.UpdatedAt = seed.updatedAt
	if runtimeUser.UpdatedAt.IsZero() {
		runtimeUser.UpdatedAt = time.Now()
	}

	if err := env.db.Model(&models.User{}).Where("id = ?", runtimeUser.ID).Update("updated_at", runtimeUser.UpdatedAt).Error; err != nil {
		t.Fatalf("failed to update user timestamp: %v", err)
	}
	return runtimeUser
}

func (env *handlerTestEnv) cacheUser(user *models.User) *models.User {
	cached := cloneUserState(user)
	cacheKey := cached.ID
	env.p.userCache.Store(cacheKey, cached)
	env.p.userTime.Store(cacheKey, cached.UpdatedAt)
	if strings.HasPrefix(cached.SecretKey, "sk-Xvs") {
		env.p.rememberUserKey(cached.SecretKey, cached)
	}
	return cached
}

func (env *handlerTestEnv) mustUpdateRedisUser(t *testing.T, user *models.User) {
	t.Helper()
	if err := conf.Redis.UpdateUser(user); err != nil {
		t.Fatalf("failed to update redis user %d: %v", user.ID, err)
	}
}

func (env *handlerTestEnv) performUpdate(t *testing.T, actorKey string, userID uint, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/x-users/%d", userID), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	UpdateUser(rec, req, env.p)
	return rec
}

func (env *handlerTestEnv) performUpdateQuery(t *testing.T, actorKey string, query string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/x-users?"+query, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)
	return rec
}

func (env *handlerTestEnv) performBatchCredit(t *testing.T, actorKey string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/x-users/batch-credit", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)
	return rec
}

func (env *handlerTestEnv) performAdd(t *testing.T, actorKey string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/x-users", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	AddUser(rec, req, env.p)
	return rec
}

func (env *handlerTestEnv) performDelete(t *testing.T, actorKey string, userID uint) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/x-users/%d", userID), nil)
	req.Header.Set("Authorization", "Bearer "+actorKey)
	rec := httptest.NewRecorder()
	DelUser(rec, req, env.p)
	return rec
}

func (env *handlerTestEnv) performDeleteQuery(t *testing.T, actorKey string, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodDelete, "/x-users?"+query, nil)
	req.Header.Set("Authorization", "Bearer "+actorKey)
	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)
	return rec
}

func (env *handlerTestEnv) performUsersGet(t *testing.T, actorKey string, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+actorKey)
	rec := httptest.NewRecorder()
	UsersHandler(env.p)(rec, req)
	return rec
}

func (env *handlerTestEnv) performDashboardStatus(t *testing.T, user *models.User) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/status", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)
	rec := httptest.NewRecorder()
	env.p.handleProxyResponse(rec, req, user.SecretKey, req.Header.Get("Authorization"), user, 1, time.Now(), newRequestQuotaState(user))
	return rec
}

func (env *handlerTestEnv) performDashboardInfo(t *testing.T, user *models.User) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/dashboard/info", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)
	rec := httptest.NewRecorder()
	env.p.Proxy(rec, req)
	return rec
}

func (env *handlerTestEnv) mustGetUser(t *testing.T, userID uint) *models.User {
	t.Helper()
	user, err := env.p.user.Get(userID)
	if err != nil {
		t.Fatalf("failed to load user %d: %v", userID, err)
	}
	return user
}

func (env *handlerTestEnv) mustGetCachedUser(t *testing.T, userID uint) *models.User {
	t.Helper()
	cacheKey := userID
	value, ok := env.p.userCache.Load(cacheKey)
	if !ok {
		t.Fatalf("expected cached user %d", userID)
	}
	user, ok := value.(*models.User)
	if !ok || user == nil {
		t.Fatalf("expected cached user pointer for %d", userID)
	}
	return user
}

func (env *handlerTestEnv) mustGetEmailEnqueuedLogs(t *testing.T) []string {
	t.Helper()
	logs, err := conf.Redis.GetListRange("EmailEnqueued", 0, -1)
	if err != nil {
		t.Fatalf("failed to read EmailEnqueued logs: %v", err)
	}
	return logs
}

func testSecretKey(seed string) string {
	return buildFixedLengthKey("sk-Xvs", seed, 51)
}

func testPublicKey(seed string) string {
	return buildFixedLengthKey("pk-Xvs", seed, 32)
}

func buildFixedLengthKey(prefix string, seed string, totalLength int) string {
	if len(seed) > totalLength-len(prefix) {
		seed = seed[:totalLength-len(prefix)]
	}
	padding := totalLength - len(prefix) - len(seed)
	if padding < 0 {
		padding = 0
	}
	return prefix + strings.Repeat("x", padding) + seed
}

func mutateKeyKeepingLast32(key string) string {
	if len(key) <= 32 {
		return key
	}

	mutated := []byte(key)
	cutoff := len(mutated) - 32
	idx := len("sk-Xvs")
	if idx >= cutoff {
		idx = cutoff - 1
	}
	if idx < 0 {
		return key
	}

	switch mutated[idx] {
	case 'x':
		mutated[idx] = 'y'
	default:
		mutated[idx] = 'x'
	}

	return string(mutated)
}

func assertCreditBucket(t *testing.T, credit models.Credit, expectedBalance float64, expectedExpiry time.Time) {
	t.Helper()
	if !floatEquals(credit.Balance, expectedBalance) {
		t.Fatalf("expected balance %.6f, got %.6f", expectedBalance, credit.Balance)
	}
	if !credit.ExpiresAt.Equal(expectedExpiry) {
		t.Fatalf("expected expiry %v, got %v", expectedExpiry, credit.ExpiresAt)
	}
}

func floatEquals(a, b float64) bool {
	if a > b {
		return a-b < 1e-6
	}
	return b-a < 1e-6
}

// In single-node mode the consumer of user change notifications needs the lock
// of each user it is told about. Batch credit locks every target, so it has to
// notify after unlocking: otherwise the consumer waits for a lock, its channel
// fills, and the request waits on the channel forever. The channel is shrunk
// here so a dozen targets fill it as a thousand do in production.
func TestBatchCreditNotifiesAfterReleasingUserLocks(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.XAPIFee = 0

	production := userChangeChan
	changes := make(chan UserChange, 4)
	userChangeChan = changes
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case change := <-changes:
				mu := env.p.getUserLock(change.UserID)
				mu.RLock()
				mu.RUnlock()
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		userChangeChan = production
	})

	parent := env.createUser(t, testUserSeed{
		name:          "batch-notify-parent",
		email:         "batch-notify-parent@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         1,
		gear:          2,
		role:          1,
		factor:        1,
		tpd:           1000,
		userLimit:     64,
		creditBalance: models.CreditBalance{{Amount: 1000, Balance: 1000, Reference: "parent", ExpiresAt: integrationTestFutureTime(2, 0)}},
		updatedAt:     time.Now().Add(-5 * time.Minute),
	})
	const targets = 12
	for i := 0; i < targets; i++ {
		child := env.createUser(t, testUserSeed{
			name:      fmt.Sprintf("batch-notify-child-%d", i+1),
			email:     fmt.Sprintf("batch-notify-child-%d@example.com", i+1),
			pid:       parent.ID,
			oid:       1,
			dna:       fmt.Sprintf(".1.%d.", parent.ID),
			rates:     1,
			level:     1,
			gear:      1,
			role:      1,
			factor:    1,
			tpd:       1000,
			updatedAt: time.Now().Add(-5 * time.Minute),
		})
		env.cacheUser(child)
	}
	env.cacheUser(parent)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- env.performBatchCredit(t, parent.SecretKey, `{"CreditGranted":10,"Order":"id_asc"}`) }()

	select {
	case rec := <-done:
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var result batchCreditResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("failed to decode response: %v", err)
		}
		if result.AppliedCount != targets {
			t.Fatalf("applied %d targets, want %d", result.AppliedCount, targets)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("batch credit never returned: it is notifying while it holds the targets' locks")
	}
}

func rotateTestKeyKeepingSuffix(t *testing.T, p *ProxyHandler, oldKey string) string {
	t.Helper()
	newKey := mutateKeyKeepingLast32(oldKey)
	if oldKey == newKey || invalidUserKey(oldKey) != invalidUserKey(newKey) {
		t.Fatal("expected a distinct replacement key with the same suffix")
	}
	confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
	req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, newKey, confirm)))
	req.Header.Set("Authorization", "Bearer "+oldKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	rotateSelfKey(rec, req, p)
	if rec.Code != http.StatusOK {
		t.Fatalf("rotation: %d %s", rec.Code, rec.Body.String())
	}
	return newKey
}

func TestPeerRefreshRevokesKeyWithUnchangedSuffix(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = false
	user := env.createUser(t, testUserSeed{
		name: "rotatepeer", email: "rotatepeer@example.com", pid: 1, oid: 1, dna: ".1.",
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, ExpiresAt: time.Now().AddDate(0, 1, 0)}},
	})
	peer := &ProxyHandler{user: env.p.user, local: env.p.local}
	oldKey := user.SecretKey
	if _, err := getUserByKeyErr(oldKey, peer); err != nil {
		t.Fatal(err)
	}
	newKey := rotateTestKeyKeepingSuffix(t, env.p, oldKey)
	peer.handleUserChange(UserChange{UserID: user.ID})
	if _, ok := getUserFromCache(oldKey, peer); ok {
		t.Error("peer accepted the old key after refresh")
	}
	if _, err := getUserByKeyErr(oldKey, peer); err == nil {
		t.Error("peer reloaded the old key after rotation")
	}
	if _, err := env.redis.GetUserByKey(newKey); err != nil {
		t.Errorf("missing replacement credential in Redis: %v", err)
	}
	if _, err := getUserByKeyErr(newKey, peer); err != nil {
		t.Fatal(err)
	}
	if _, ok := getUserFromCache(newKey, peer); !ok {
		t.Fatal("replacement credential did not warm the cache")
	}
}
