package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"xsi/conf"
	"xsi/internal/xcrypto"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/repo"
)

type keyHandlerTestEnv struct {
	db    *gorm.DB
	p     *ProxyHandler
	redis *repo.RedisClient
	mini  *miniredis.Miniredis
}

func newKeyHandlerTestEnv(t *testing.T) *keyHandlerTestEnv {
	t.Helper()

	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	dbPath := filepath.Join(t.TempDir(), "key-handler-test.sqlite")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatalf("failed to migrate user schema: %v", err)
	}
	if err := db.Exec(`
		CREATE TABLE keys (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			oid INTEGER NOT NULL,
			name TEXT DEFAULT '',
			level INTEGER NOT NULL DEFAULT 1,
			provider TEXT DEFAULT 'https://api.openai.com',
			secret_key TEXT NOT NULL,
			partial_key TEXT NOT NULL,
			config TEXT NOT NULL DEFAULT '{}',
			no_sleep NUMERIC NOT NULL DEFAULT 0,
			status NUMERIC NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`).Error; err != nil {
		t.Fatalf("failed to create key table: %v", err)
	}
	if err := db.Exec(`CREATE INDEX idx_keys_oid ON keys(oid)`).Error; err != nil {
		t.Fatalf("failed to create key oid index: %v", err)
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

	p := &ProxyHandler{
		key:               repo.NewKeyRepository(db),
		user:              repo.NewUserRepository(db),
		local:             repo.NewLocal(),
		recentInvalidAuth: newRecentInvalidAuthCache(authRecentInvalidKeyLimit),
		invalidAuthIPs:    newInvalidAuthIPCache(authInvalidIPLimit),
		usage:             repo.NewUsage(conf.SingleMode),
		ownerRoundRobins:  make(map[uint]map[int]*xload.RoundRobin[models.Key]),
		ownerLevels:       make(map[uint]models.LevelSet),
		date:              time.Now().Format(conf.DateFormat),
		month:             time.Now().Format(conf.MonthFormat),
		timers:            make(map[string]map[uint]*time.Timer),
		sleepingKeyIndex:  make(map[uint]map[int]map[uint]*models.Key),
		modelFailovers:    make(map[uint]map[string]*modelFailoverState),
	}

	t.Cleanup(func() {
		p.beginShutdown()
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
	})

	return &keyHandlerTestEnv{
		db:    db,
		p:     p,
		redis: redisClient,
		mini:  mini,
	}
}

func (env *keyHandlerTestEnv) createOwner(t *testing.T, seed testUserSeed) *models.User {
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
		UserLimit:      max(seed.userLimit, 1),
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
		t.Fatalf("failed to add owner user %s: %v", seed.name, err)
	}

	runtimeUser := cloneUserState(user)
	runtimeUser.SecretKey = rawSecret
	runtimeUser.PartialKey = rawSecret[len(rawSecret)-20:]
	runtimeUser.VirtualLevel = runtimeUser.Level
	runtimeUser.UpdatedAt = user.UpdatedAt
	if runtimeUser.OID == 0 {
		runtimeUser.OID = runtimeUser.ID
	}

	env.cacheUser(runtimeUser)
	return runtimeUser
}

func (env *keyHandlerTestEnv) cacheUser(user *models.User) {
	cached := cloneUserState(user)
	cacheKey := cached.ID
	env.p.userCache.Store(cacheKey, cached)
	env.p.userTime.Store(cacheKey, cached.UpdatedAt)
	if cached.SecretKey != "" {
		env.p.rememberUserKey(cached.SecretKey, cached)
	}
}

func TestKeysHandlerSummaryOmitsSecretAndConfig(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "summary-owner",
		email:         "summary-owner@example.com",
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

	key, _, _ := mustCreateProviderKey(t, env, owner)
	key.NoSleep = true
	if err := env.p.key.Update(key); err != nil {
		t.Fatalf("failed to update NoSleep flag: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/x-keys?fields=summary", nil)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()

	KeysHandler(env.p)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("expected 1 key in response, got %d", len(payload))
	}

	item := payload[0]
	if _, ok := item["SecretKey"]; ok {
		t.Fatalf("summary response should not include SecretKey: %+v", item)
	}
	if _, ok := item["Config"]; ok {
		t.Fatalf("summary response should not include Config: %+v", item)
	}
	if got := item["PartialKey"]; got != key.PartialKey {
		t.Fatalf("expected PartialKey %q, got %#v", key.PartialKey, got)
	}
	if got := item["ProviderType"]; got != "vertex" {
		t.Fatalf("expected ProviderType vertex, got %#v", got)
	}
	if got, ok := item["NoSleep"].(bool); !ok || !got {
		t.Fatalf("expected summary response to include NoSleep=true, got %#v", item["NoSleep"])
	}
}

func TestKeysHandlerDefaultsToFullFields(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "default-full-owner",
		email:         "default-full-owner@example.com",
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

	_, plainSecret, privateKey := mustCreateProviderKey(t, env, owner)

	req := httptest.NewRequest(http.MethodGet, "/x-keys", nil)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()

	KeysHandler(env.p)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("expected 1 key in response, got %d", len(payload))
	}

	item := payload[0]
	if got := item["SecretKey"]; got != plainSecret {
		t.Fatalf("expected default response to include SecretKey %q, got %#v", plainSecret, got)
	}
	if got, ok := item["NoSleep"].(bool); !ok || got {
		t.Fatalf("expected default response to include NoSleep=false, got %#v", item["NoSleep"])
	}

	config, ok := item["Config"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected default response to include Config object, got %#v", item["Config"])
	}
	if got := config["private_key"]; got != privateKey {
		t.Fatalf("expected default response to include decrypted private_key, got %#v", got)
	}
}

func TestKeysHandlerFullFieldReturnsSingleKeySecretAndConfig(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "detail-owner",
		email:         "detail-owner@example.com",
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

	key, plainSecret, privateKey := mustCreateProviderKey(t, env, owner)

	req := httptest.NewRequest(
		http.MethodGet,
		fmt.Sprintf("/x-keys/%d?fields=full", key.ID),
		nil,
	)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()

	KeysHandler(env.p)(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("expected 1 key in response, got %d", len(payload))
	}

	item := payload[0]
	if got := item["SecretKey"]; got != plainSecret {
		t.Fatalf("expected SecretKey %q, got %#v", plainSecret, got)
	}
	if got, ok := item["NoSleep"].(bool); !ok || got {
		t.Fatalf("expected detailed response to include NoSleep=false, got %#v", item["NoSleep"])
	}

	config, ok := item["Config"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected Config object, got %#v", item["Config"])
	}
	if got := config["provider_type"]; got != "vertex" {
		t.Fatalf("expected provider_type vertex, got %#v", got)
	}
	if got := config["private_key"]; got != privateKey {
		t.Fatalf("expected decrypted private_key, got %#v", got)
	}
}

func TestGetConfIncludesNoSleepForSleepingAndDisabledKeys(t *testing.T) {
	env := newKeyHandlerTestEnv(t)

	owner := env.createOwner(t, testUserSeed{
		name:          "conf-nosleep-owner",
		email:         "conf-nosleep-owner@example.com",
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

	sleepingKey, _, _ := mustCreateProviderKey(t, env, owner)
	disabledKey, _, _ := mustCreateProviderKey(t, env, owner)
	disabledKey.NoSleep = true
	disabledKey.Status = false
	if err := env.p.key.Update(disabledKey); err != nil {
		t.Fatalf("failed to update disabled key: %v", err)
	}
	if err := conf.Redis.DelKeys(fmt.Sprintf("keys:%d", owner.ID)); err != nil {
		t.Fatalf("failed to invalidate owner key cache: %v", err)
	}

	timer := time.NewTimer(time.Hour)
	defer timer.Stop()

	env.p.timersMu.Lock()
	env.p.timers["key"] = map[uint]*time.Timer{
		sleepingKey.ID: timer,
	}
	env.p.timersMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/x-gkey", nil)
	req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
	rec := httptest.NewRecorder()

	getConf(rec, req, env.p)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var payload map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	sleepingKeys, ok := payload["SleepingKeys"].([]interface{})
	if !ok || len(sleepingKeys) != 1 {
		t.Fatalf("expected one sleeping key, got %#v", payload["SleepingKeys"])
	}
	sleepingItem, ok := sleepingKeys[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected sleeping key object, got %#v", sleepingKeys[0])
	}
	if got, ok := sleepingItem["NoSleep"].(bool); !ok || got {
		t.Fatalf("expected sleeping key NoSleep=false, got %#v", sleepingItem["NoSleep"])
	}

	disabledKeys, ok := payload["DisabledKeys"].([]interface{})
	if !ok || len(disabledKeys) != 1 {
		t.Fatalf("expected one disabled key, got %#v", payload["DisabledKeys"])
	}
	disabledItem, ok := disabledKeys[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected disabled key object, got %#v", disabledKeys[0])
	}
	if got, ok := disabledItem["NoSleep"].(bool); !ok || !got {
		t.Fatalf("expected disabled key NoSleep=true, got %#v", disabledItem["NoSleep"])
	}
}

func TestKeysHandlerDeleteRejectsNonNumericPaths(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "invalid-key-delete-path")
	key, _, _ := mustCreateProviderKey(t, env, owner)

	for _, suffix := range []string{
		"unauthorized",
		fmt.Sprintf("unauthorized/%d", key.ID),
		"not-a-key",
		fmt.Sprintf("%d/extra", key.ID),
	} {
		t.Run(suffix, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, "/x-keys/"+suffix, nil)
			req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
			rec := httptest.NewRecorder()
			KeysHandler(env.p).ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("invalid delete path returned %d: %s", rec.Code, rec.Body.String())
			}
			stored, err := env.p.key.Get(key.ID)
			if err != nil || stored == nil || !stored.Status {
				t.Fatalf("invalid delete path changed provider key: key = %v, err = %v", stored, err)
			}
		})
	}
}

func mustCreateProviderKey(t *testing.T, env *keyHandlerTestEnv, owner *models.User) (*models.Key, string, string) {
	t.Helper()

	encryptionKey, err := xcrypto.Decrypt(owner.EncryptionKey, owner.SecretKey)
	if err != nil {
		t.Fatalf("failed to decrypt owner encryption key: %v", err)
	}

	plainSecret := testSecretKey(owner.Name + "-provider")
	privateKey := "-----BEGIN PRIVATE KEY-----\nline-1\nline-2\n-----END PRIVATE KEY-----\n"
	config := models.ConfigMap(processKeyConfig(map[string]interface{}{
		"provider_type": "vertex",
		"base_url":      "https://aiplatform.googleapis.com",
		"project_id":    "demo-project",
		"client_email":  "vertex@example.com",
		"private_key":   privateKey,
	}, encryptionKey))

	key := &models.Key{
		OID:       owner.ID,
		Name:      "vertex-demo",
		Level:     2,
		Provider:  "https://aiplatform.googleapis.com",
		SecretKey: plainSecret,
		Config:    config,
		Status:    true,
	}

	if err := env.p.key.Add(key, encryptionKey); err != nil {
		t.Fatalf("failed to add provider key: %v", err)
	}

	return key, plainSecret, privateKey
}
