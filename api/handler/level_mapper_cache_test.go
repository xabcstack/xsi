package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/models"
)

func TestGetLevelWithConfigCachesOwnerExactLevelFromWildcard(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "level-owner-cache",
		email:     "level-owner-cache@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	env.cacheUser(user)

	if err := conf.OwnerConfigs.UpdateConfig(1, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("failed to seed owner level mapper: %v", err)
	}

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getLevelWithConfig(snapshot, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != 1 {
		t.Fatalf("expected level 1, got %d", got)
	}

	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if ownerConfig.RuntimeLevelMapper["gpt-4o"] != 1 {
		t.Fatalf("expected owner runtime cache to store exact mapping, got %#v", ownerConfig.RuntimeLevelMapper)
	}
	if _, persisted := ownerConfig.LevelMapper["gpt-4o"]; persisted {
		t.Fatalf("runtime exact mapping leaked into persisted config: %#v", ownerConfig.LevelMapper)
	}
}

func TestGetLevelWithConfigCachesUserExactLevelFromWildcard(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "level-user-cache",
		email:     "level-user-cache@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	user.Gear = 0
	user.LevelMapper["gpt-*"] = 1
	env.cacheUser(user)

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getLevelWithConfig(snapshot, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != 1 {
		t.Fatalf("expected level 1, got %d", got)
	}

	live := env.mustGetCachedUser(t, user.ID)
	if live.LevelMapper["gpt-4o"] != 1 {
		t.Fatalf("expected live user cache to store exact mapping, got %#v", live.LevelMapper)
	}
	if snapshot.LevelMapper["gpt-4o"] != 1 {
		t.Fatalf("expected snapshot to store exact mapping, got %#v", snapshot.LevelMapper)
	}
}

func TestGetLevelWithConfigCachesIdentityForValidModel(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "level-identity-cache",
		email:     "level-identity-cache@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	env.cacheUser(user)

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getLevelWithConfig(snapshot, "qwen3-32b", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != 1 {
		t.Fatalf("expected level 1, got %d", got)
	}

	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if ownerConfig.RuntimeLevelMapper["qwen3-32b"] != 1 {
		t.Fatalf("expected owner runtime cache to store identity mapping, got %#v", ownerConfig.RuntimeLevelMapper)
	}
	if _, persisted := ownerConfig.LevelMapper["qwen3-32b"]; persisted {
		t.Fatalf("runtime identity mapping leaked into persisted config: %#v", ownerConfig.LevelMapper)
	}
}

func TestGetLevelWithConfigPrefersRuntimeExactAndConfigUpdateInvalidatesIt(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "level-runtime-precedence",
		email:     "level-runtime-precedence@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	env.cacheUser(user)

	if err := conf.OwnerConfigs.UpdateConfig(1, "LEVEL_MAPPER", "gpt-4o=1"); err != nil {
		t.Fatalf("seed owner level mapper: %v", err)
	}
	conf.OwnerConfigs.SetRuntimeLevelMapperValue(1, "gpt-4o", 2)
	if got := env.p.getLevelWithConfig(user, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(1)); got != 2 {
		t.Fatalf("runtime exact cache did not take precedence: got %d, want 2", got)
	}

	if err := conf.OwnerConfigs.UpdateConfig(1, "LEVEL_MAPPER", "gpt-4o=3"); err != nil {
		t.Fatalf("update owner level mapper: %v", err)
	}
	config := conf.OwnerConfigs.GetOrLoadConfig(1)
	if len(config.RuntimeLevelMapper) != 0 {
		t.Fatalf("config update retained stale runtime cache: %#v", config.RuntimeLevelMapper)
	}
	if got := env.p.getLevelWithConfig(user, "gpt-4o", config); got != 3 {
		t.Fatalf("new persisted rule was shadowed after update: got %d, want 3", got)
	}
}

func TestCleanupRuntimeOwnerLevelMappersCompactsExactCache(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "level-owner-compact",
		email:     "level-owner-compact@example.com",
		pid:       1,
		oid:       1,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      1,
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	env.cacheUser(user)

	if err := conf.OwnerConfigs.UpdateConfig(1, "LEVEL_MAPPER", "gpt-*=1,101=1"); err != nil {
		t.Fatalf("failed to seed owner level mapper: %v", err)
	}

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	if got := env.p.getLevelWithConfig(snapshot, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(user.OID)); got != 1 {
		t.Fatalf("expected level 1, got %d", got)
	}

	before := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if before.RuntimeLevelMapper["gpt-4o"] != 1 {
		t.Fatalf("expected exact runtime cache before cleanup, got %#v", before.RuntimeLevelMapper)
	}

	env.p.cleanupRuntimeOwnerLevelMappers()

	after := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	if _, ok := after.RuntimeLevelMapper["gpt-4o"]; ok {
		t.Fatalf("expected exact runtime cache to be compacted, got %#v", after.RuntimeLevelMapper)
	}
	if after.LevelMapper["gpt-*"] != 1 {
		t.Fatalf("expected wildcard mapping to remain, got %#v", after.LevelMapper)
	}
	if after.LevelMapper["101"] != 1 {
		t.Fatalf("cleanup removed persisted exact mapping: %#v", after.LevelMapper)
	}
}

func TestOwnerConfigGETResponsesExcludeRuntimeLevelMapper(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	if err := conf.OwnerConfigs.UpdateConfig(root.ID, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed owner mapper: %v", err)
	}
	conf.OwnerConfigs.SetRuntimeLevelMapperValue(root.ID, "101", 1)

	tests := []struct {
		name    string
		path    string
		handle  func(http.ResponseWriter, *http.Request, *ProxyHandler)
		extract func(map[string]interface{}) map[string]interface{}
	}{
		{
			name:   "x-conf",
			path:   "/x-conf",
			handle: getConf,
			extract: func(payload map[string]interface{}) map[string]interface{} {
				mapper, _ := payload["LevelMapper"].(map[string]interface{})
				return mapper
			},
		},
		{
			name:   "x-config",
			path:   "/x-config",
			handle: getConfig,
			extract: func(payload map[string]interface{}) map[string]interface{} {
				configs, _ := payload["configs"].(map[string]interface{})
				mapper, _ := configs["LEVEL_MAPPER"].(map[string]interface{})
				return mapper
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.path, nil)
			req.Header.Set("Authorization", "Bearer "+root.SecretKey)
			rec := httptest.NewRecorder()
			test.handle(rec, req, env.p)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s returned %d: %s", test.path, rec.Code, rec.Body.String())
			}

			var payload map[string]interface{}
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode %s response: %v", test.path, err)
			}
			mapper := test.extract(payload)
			if mapper["gpt-*"] != float64(1) {
				t.Fatalf("GET %s omitted persisted mapper: %#v", test.path, mapper)
			}
			if _, leaked := mapper["101"]; leaked {
				t.Fatalf("GET %s exposed runtime exact cache: %#v", test.path, mapper)
			}
		})
	}
}

func TestAutoConfigMappingDoesNotPersistRuntimeLevelMapper(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "auto-config-runtime-level")
	encryptionKey := ownerEncryptionKey(t, owner)
	key := &models.Key{
		OID:       owner.ID,
		Name:      "openai",
		Level:     1,
		Provider:  "https://api.openai.com",
		SecretKey: strings.Repeat("k", 32),
		Config:    make(models.ConfigMap),
		Status:    true,
	}
	if err := env.p.key.Add(key, encryptionKey); err != nil {
		t.Fatalf("add key: %v", err)
	}

	conf.OwnerConfigs.GetOrLoadConfig(owner.ID)
	conf.OwnerConfigs.SetRuntimeLevelMapperValue(owner.ID, "101", 1)
	req := httptest.NewRequest(http.MethodPost, "/x-keys", nil)
	result, err := autoConfigMapping(req, env.p, owner, key, encryptionKey)
	if err != nil {
		t.Fatalf("autoConfigMapping: %v", err)
	}
	if result == nil || len(result.Added) == 0 {
		t.Fatalf("expected auto mapping to persist provider patterns, got %#v", result)
	}

	raw, err := env.redis.HGet("conf:"+strconv.FormatUint(uint64(owner.ID), 10), "LEVEL_MAPPER")
	if err != nil {
		t.Fatalf("read persisted LEVEL_MAPPER: %v", err)
	}
	mapper, _ := conf.NormalizeLevelMapper(raw)
	if _, leaked := mapper["101"]; leaked {
		t.Fatalf("auto mapping persisted runtime exact cache: %q", raw)
	}
	if len(mapper) == 0 {
		t.Fatalf("auto mapping did not persist configured patterns: %q", raw)
	}
}

func TestResetLevelMapperForCompactsExactCacheAgainstWildcard(t *testing.T) {
	mapper := map[string]int{
		"gpt-*":  1,
		"gpt-4o": 1,
	}

	resetLevelMapperFor(1, mapper, models.LevelSet{1: {}})

	if _, ok := mapper["gpt-4o"]; ok {
		t.Fatalf("expected exact cache to be compacted, got %#v", mapper)
	}
	if mapper["gpt-*"] != 1 {
		t.Fatalf("expected wildcard mapping to remain, got %#v", mapper)
	}
}
