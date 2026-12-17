package conf

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"xsi/models"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

func TestLoadConfigRejectsStaleSnapshotAfterConcurrentInstanceUpdate(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	loader := InitOwnerConfigManagerWithOptions(redisClient, false)
	updater := InitOwnerConfigManagerWithOptions(redisClient, false)

	const oid = uint(73)
	const initialVersion = "41"
	oldRaw := "gpt-*=1; claude-*=2"
	if err := redisClient.HSet("conf:73", "LEVEL_MAPPER", oldRaw); err != nil {
		t.Fatalf("seed old mapper: %v", err)
	}
	if err := redisClient.HSet("conf:73", "version", initialVersion); err != nil {
		t.Fatalf("seed old version: %v", err)
	}

	snapshotFetched := make(chan struct{})
	releaseSnapshot := make(chan struct{})
	var fetchedOnce sync.Once
	var releaseOnce sync.Once
	releaseLoad := func() { releaseOnce.Do(func() { close(releaseSnapshot) }) }
	t.Cleanup(releaseLoad)
	afterSnapshot := func(gotOID uint) {
		if gotOID != oid {
			return
		}
		fetchedOnce.Do(func() { close(snapshotFetched) })
		<-releaseSnapshot
	}

	loaded := make(chan *OwnerConfig, 1)
	go func() {
		loaded <- loader.loadConfigOnceWithObserver(oid, afterSnapshot)
	}()
	<-snapshotFetched

	newRaw := "gpt-*=9"
	if err := updater.UpdateConfig(oid, "LEVEL_MAPPER", newRaw); err != nil {
		releaseLoad()
		t.Fatalf("concurrent update: %v", err)
	}
	releaseLoad()

	cfg := <-loaded
	if got := cfg.LevelMapper["gpt-*"]; got != 9 {
		t.Fatalf("loaded stale mapper level %d, want 9", got)
	}
	if _, exists := cfg.LevelMapper["claude-*"]; exists {
		t.Fatalf("stale mapper entry survived concurrent update: %#v", cfg.LevelMapper)
	}

	storedMapper, err := redisClient.HGet("conf:73", "LEVEL_MAPPER")
	if err != nil {
		t.Fatalf("read stored mapper: %v", err)
	}
	_, normalizedNew := NormalizeLevelMapper(newRaw)
	if storedMapper != normalizedNew {
		t.Fatalf("stale normalization overwrote Redis: got %q, want %q", storedMapper, normalizedNew)
	}
	storedVersion, err := redisClient.HGet("conf:73", "version")
	if err != nil {
		t.Fatalf("read stored version: %v", err)
	}
	version, err := strconv.ParseInt(storedVersion, 10, 64)
	if err != nil {
		t.Fatalf("parse stored version %q: %v", storedVersion, err)
	}
	if version <= 41 {
		t.Fatalf("version did not advance monotonically: got %d", version)
	}
}

func TestOwnerConfigUpdatesUseOneMonotonicRedisVersionSequence(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	first := InitOwnerConfigManagerWithOptions(redisClient, false)
	second := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := first.UpdateConfig(5, "MODEL_MAPPER", "a=b"); err != nil {
		t.Fatalf("first update: %v", err)
	}
	version1, err := redisClient.HGet("conf:5", "version")
	if err != nil {
		t.Fatalf("read first version: %v", err)
	}
	if err := second.UpdateConfigs(5, map[string]string{"RESOURCES": "/v1", "STICKY_LEVELS": "2"}); err != nil {
		t.Fatalf("second update: %v", err)
	}
	version2, err := redisClient.HGet("conf:5", "version")
	if err != nil {
		t.Fatalf("read second version: %v", err)
	}

	v1, err := strconv.ParseInt(version1, 10, 64)
	if err != nil {
		t.Fatalf("parse first version %q: %v", version1, err)
	}
	v2, err := strconv.ParseInt(version2, 10, 64)
	if err != nil {
		t.Fatalf("parse second version %q: %v", version2, err)
	}
	if v2 != v1+1 {
		t.Fatalf("versions are not one Redis sequence: first=%d second=%d", v1, v2)
	}

	if err := first.DeleteConfig(5, "MODEL_MAPPER"); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	version3, err := redisClient.HGet("conf:5", "version")
	if err != nil {
		t.Fatalf("read delete version: %v", err)
	}
	v3, err := strconv.ParseInt(version3, 10, 64)
	if err != nil {
		t.Fatalf("parse delete version %q: %v", version3, err)
	}
	if v3 != v2+1 {
		t.Fatalf("delete did not use the Redis version sequence: second=%d delete=%d", v2, v3)
	}
	if _, err := redisClient.HGet("conf:5", "MODEL_MAPPER"); err == nil {
		t.Fatal("deleted config field still exists in Redis")
	}
}

func TestOwnerConfigMutationReloadsWhenLocalVersionHasGap(t *testing.T) {
	tests := []struct {
		name           string
		mutate         func(*OwnerConfigManager, uint) error
		assertMutation func(*testing.T, *OwnerConfig)
	}{
		{
			name: "single update",
			mutate: func(manager *OwnerConfigManager, oid uint) error {
				return manager.UpdateConfig(oid, "RESOURCES", "/single")
			},
			assertMutation: func(t *testing.T, config *OwnerConfig) {
				t.Helper()
				if _, ok := config.Resources["/single"]; !ok {
					t.Fatalf("single-field update missing from local config: %#v", config.Resources)
				}
			},
		},
		{
			name: "batch update",
			mutate: func(manager *OwnerConfigManager, oid uint) error {
				return manager.UpdateConfigs(oid, map[string]string{
					"RESOURCES":     "/batch",
					"STICKY_LEVELS": "2",
				})
			},
			assertMutation: func(t *testing.T, config *OwnerConfig) {
				t.Helper()
				if _, ok := config.Resources["/batch"]; !ok {
					t.Fatalf("batch update missing resource from local config: %#v", config.Resources)
				}
				if _, ok := config.StickyLevels[2]; !ok {
					t.Fatalf("batch update missing sticky level from local config: %#v", config.StickyLevels)
				}
			},
		},
		{
			name: "delete",
			mutate: func(manager *OwnerConfigManager, oid uint) error {
				return manager.DeleteConfig(oid, "MODEL_FAILOVER")
			},
			assertMutation: func(t *testing.T, config *OwnerConfig) {
				t.Helper()
				if len(config.ModelFailover) != 0 {
					t.Fatalf("deleted failover remains in local config: %#v", config.ModelFailover)
				}
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mini := miniredis.RunT(t)
			redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
			writer := InitOwnerConfigManagerWithOptions(redisClient, false)
			staleWriter := InitOwnerConfigManagerWithOptions(redisClient, false)

			const oid = uint(91)
			if err := writer.UpdateConfigs(oid, map[string]string{
				"MODEL_MAPPER":   "gpt=stale",
				"MODEL_FAILOVER": "primary=backup",
				"RESOURCES":      "/initial",
			}); err != nil {
				t.Fatalf("seed version 1: %v", err)
			}

			staleConfig := staleWriter.LoadConfig(oid)
			if got := staleConfig.ModelMapper["gpt"]; got != "stale" {
				t.Fatalf("load version 1 mapper = %q, want stale", got)
			}

			if err := writer.UpdateConfig(oid, "MODEL_MAPPER", "gpt=fresh"); err != nil {
				t.Fatalf("writer update to version 2: %v", err)
			}
			if err := test.mutate(staleWriter, oid); err != nil {
				t.Fatalf("stale writer mutation to version 3: %v", err)
			}

			config := staleWriter.GetOrLoadConfig(oid)
			if got := config.ModelMapper["gpt"]; got != "fresh" {
				t.Fatalf("local config lost intervening writer update: mapper = %q, want fresh", got)
			}
			test.assertMutation(t, config)

			staleWriter.mu.RLock()
			localVersion := staleWriter.versions[oid]
			loadedFromRedis := staleWriter.configs[oid] != nil && staleWriter.configs[oid].loadedFromRedis
			staleWriter.mu.RUnlock()
			if localVersion != 3 {
				t.Fatalf("local version = %d, want 3", localVersion)
			}
			if !loadedFromRedis {
				t.Fatal("version-gap mutation did not finish with a complete Redis snapshot")
			}
		})
	}
}

func TestGetOrLoadConfigUsesCopyOnWriteOnUpdate(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := ocm.UpdateConfig(7, "MODEL_MAPPER", "gpt-4o=gpt-4.1"); err != nil {
		t.Fatalf("failed to seed config: %v", err)
	}

	before := ocm.GetOrLoadConfig(7)
	if before == nil {
		t.Fatalf("expected config before update")
	}
	if before.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected initial mapper gpt-4.1, got %q", before.ModelMapper["gpt-4o"])
	}

	if err := ocm.UpdateConfig(7, "MODEL_MAPPER", "gpt-4o=gpt-4.1-mini"); err != nil {
		t.Fatalf("failed to update config: %v", err)
	}

	after := ocm.GetOrLoadConfig(7)
	if after == nil {
		t.Fatalf("expected config after update")
	}
	if before == after {
		t.Fatalf("expected update to replace config pointer")
	}
	if before.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected previous config to remain unchanged, got %q", before.ModelMapper["gpt-4o"])
	}
	if after.ModelMapper["gpt-4o"] != "gpt-4.1-mini" {
		t.Fatalf("expected updated config to use new mapper, got %q", after.ModelMapper["gpt-4o"])
	}
}

func TestSetRuntimeLevelMapperValueUsesCopyOnWrite(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	ocm.configs[9] = &OwnerConfig{
		OID:             9,
		LevelMapper:     models.LevelMapper{"gpt-4o": 2},
		loadedFromRedis: true,
	}

	before := ocm.GetOrLoadConfig(9)
	ocm.SetRuntimeLevelMapperValue(9, "gpt-4o", 3)
	after := ocm.GetOrLoadConfig(9)

	if before == after {
		t.Fatalf("expected runtime level mapper update to replace config pointer")
	}
	if before.LevelMapper["gpt-4o"] != 2 {
		t.Fatalf("expected previous level mapper to remain unchanged, got %d", before.LevelMapper["gpt-4o"])
	}
	if _, exists := before.RuntimeLevelMapper["gpt-4o"]; exists {
		t.Fatalf("previous snapshot was polluted by runtime update: %#v", before.RuntimeLevelMapper)
	}
	if after.LevelMapper["gpt-4o"] != 2 {
		t.Fatalf("runtime cache changed persisted level mapper: %#v", after.LevelMapper)
	}
	if after.RuntimeLevelMapper["gpt-4o"] != 3 {
		t.Fatalf("expected updated runtime level mapper to be 3, got %#v", after.RuntimeLevelMapper)
	}
}

func TestPersistedLevelMapperMutationsInvalidateRuntimeCache(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*OwnerConfigManager, uint) error
		want   models.LevelMapper
	}{
		{
			name: "single update",
			mutate: func(ocm *OwnerConfigManager, oid uint) error {
				return ocm.UpdateConfig(oid, "LEVEL_MAPPER", "claude-*=2")
			},
			want: models.LevelMapper{"claude-*": 2},
		},
		{
			name: "batch update",
			mutate: func(ocm *OwnerConfigManager, oid uint) error {
				return ocm.UpdateConfigs(oid, map[string]string{"LEVEL_MAPPER": "gemini-*=3"})
			},
			want: models.LevelMapper{"gemini-*": 3},
		},
		{
			name: "delete",
			mutate: func(ocm *OwnerConfigManager, oid uint) error {
				return ocm.DeleteConfig(oid, "LEVEL_MAPPER")
			},
			want: models.LevelMapper{},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mini := miniredis.RunT(t)
			redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
			ocm := InitOwnerConfigManagerWithOptions(redisClient, false)
			const oid = uint(91)

			if err := ocm.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
				t.Fatalf("seed LEVEL_MAPPER: %v", err)
			}
			ocm.SetRuntimeLevelMapperValue(oid, "101", 9)

			if err := test.mutate(ocm, oid); err != nil {
				t.Fatalf("mutate LEVEL_MAPPER: %v", err)
			}
			config := ocm.GetOrLoadConfig(oid)
			if !reflect.DeepEqual(config.LevelMapper, test.want) {
				t.Fatalf("persisted LevelMapper = %#v, want %#v", config.LevelMapper, test.want)
			}
			if len(config.RuntimeLevelMapper) != 0 {
				t.Fatalf("stale runtime cache survived persisted mutation: %#v", config.RuntimeLevelMapper)
			}

			raw, err := redisClient.HGet("conf:91", "LEVEL_MAPPER")
			if err != nil && test.name != "delete" {
				t.Fatalf("read persisted LEVEL_MAPPER: %v", err)
			}
			if strings.Contains(raw, "101=") {
				t.Fatalf("runtime exact entry leaked to Redis: %q", raw)
			}
		})
	}
}

func TestOwnerConfigFullReloadPreservesRuntimeLevelMapperWhenConfigIsUnchanged(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)
	const oid = uint(92)

	if err := ocm.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed LEVEL_MAPPER: %v", err)
	}
	ocm.SetRuntimeLevelMapperValue(oid, "101", 2)
	before := ocm.GetOrLoadConfig(oid)
	if before.RuntimeLevelMapper["101"] != 2 {
		t.Fatalf("runtime cache was not installed: %#v", before.RuntimeLevelMapper)
	}

	after := ocm.LoadConfig(oid)
	if after.LevelMapper["gpt-*"] != 1 {
		t.Fatalf("full reload lost persisted mapping: %#v", after.LevelMapper)
	}
	if after.RuntimeLevelMapper["101"] != 2 {
		t.Fatalf("unrelated full reload discarded instance-local cache: %#v", after.RuntimeLevelMapper)
	}
}

func TestOwnerConfigFullReloadDropsRuntimeLevelMapperAfterMapperChange(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	loader := InitOwnerConfigManagerWithOptions(redisClient, false)
	updater := InitOwnerConfigManagerWithOptions(redisClient, false)
	const oid = uint(99)

	if err := loader.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed LEVEL_MAPPER: %v", err)
	}
	loader.SetRuntimeLevelMapperValue(oid, "gpt-4o", 1)
	if err := updater.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=2"); err != nil {
		t.Fatalf("replace LEVEL_MAPPER from another manager: %v", err)
	}

	after := loader.LoadConfig(oid)
	if after.LevelMapper["gpt-*"] != 2 {
		t.Fatalf("full reload mapper = %#v, want gpt-*=2", after.LevelMapper)
	}
	if len(after.RuntimeLevelMapper) != 0 {
		t.Fatalf("full reload retained cache resolved against old mapper: %#v", after.RuntimeLevelMapper)
	}
}

func TestStaleOwnerConfigSnapshotCannotRepopulateRuntimeLevelMapper(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)
	const oid = uint(93)

	if err := ocm.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed LEVEL_MAPPER: %v", err)
	}
	stale := ocm.GetOrLoadConfig(oid)
	if err := ocm.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=2"); err != nil {
		t.Fatalf("replace LEVEL_MAPPER: %v", err)
	}

	if ocm.SetRuntimeLevelMapperValueForConfig(oid, stale, "gpt-4o", 1) {
		t.Fatal("runtime write based on stale owner config unexpectedly succeeded")
	}
	if ocm.SwitchRuntimeLevelMapperValueForConfig(oid, stale, "gpt-4o", 1, 3) {
		t.Fatal("switch based on stale owner config unexpectedly succeeded")
	}
	current := ocm.GetOrLoadConfig(oid)
	if len(current.RuntimeLevelMapper) != 0 {
		t.Fatalf("stale runtime mapping shadowed new config: %#v", current.RuntimeLevelMapper)
	}
	if !ocm.SetRuntimeLevelMapperValueForConfig(oid, current, "gpt-4o", 2) {
		t.Fatal("runtime write based on current owner config was rejected")
	}
	if got := ocm.GetOrLoadConfig(oid).RuntimeLevelMapper["gpt-4o"]; got != 2 {
		t.Fatalf("current runtime mapping = %d, want 2", got)
	}
}

func TestRuntimeLevelCacheCannotOverwriteSwitchOverride(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	const oid = uint(94)
	ocm.configs[oid] = &OwnerConfig{
		OID:                   oid,
		LevelMapper:           models.LevelMapper{"gpt-*": 1},
		RuntimeLevelMapper:    make(models.LevelMapper),
		runtimeLevelOverrides: make(models.AllowSet),
		loadedFromRedis:       true,
	}

	staleRequest := ocm.GetOrLoadConfig(oid)
	if !ocm.SetRuntimeLevelMapperValueForConfig(oid, staleRequest, "gpt-4o", 1) {
		t.Fatal("initial runtime cache fill was rejected")
	}
	switchSnapshot := ocm.GetOrLoadConfig(oid)
	if !ocm.SwitchRuntimeLevelMapperValueForConfig(oid, switchSnapshot, "gpt-4o", 1, 2) {
		t.Fatal("temporary level switch was rejected")
	}
	if ocm.SetRuntimeLevelMapperValueForConfig(oid, staleRequest, "gpt-4o", 1) {
		t.Fatal("stale cache fill overwrote a temporary switch")
	}

	switched := ocm.GetOrLoadConfig(oid)
	if got := switched.RuntimeLevelMapper["gpt-4o"]; got != 2 || !switched.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("runtime switch state = %#v override=%t, want level 2 override", switched.RuntimeLevelMapper, switched.RuntimeLevelIsOverride("gpt-4o"))
	}
	if !ocm.RestoreRuntimeLevelMapperValueForConfig(oid, switchSnapshot, "gpt-4o", 2, 1) {
		t.Fatal("temporary level switch restore was rejected")
	}
	restored := ocm.GetOrLoadConfig(oid)
	if restored.RuntimeLevelMapper["gpt-4o"] != 1 || restored.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("restored switch state = %#v override=%t, want ordinary level 1 cache", restored.RuntimeLevelMapper, restored.RuntimeLevelIsOverride("gpt-4o"))
	}
}

func TestRuntimeLevelSwitchRestoreIgnoresUnrelatedConfigVersion(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)
	updater := InitOwnerConfigManagerWithOptions(redisClient, false)
	const oid = uint(95)
	if err := ocm.UpdateConfig(oid, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed LEVEL_MAPPER: %v", err)
	}
	ocm.SetRuntimeLevelMapperValue(oid, "gpt-4o", 1)
	expected := ocm.GetOrLoadConfig(oid)
	if !ocm.SwitchRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 1, 2) {
		t.Fatal("temporary level switch was rejected")
	}

	if err := updater.UpdateConfig(oid, "PRICING", `{"chat":{"gpt-4o":{"input":1}}}`); err != nil {
		t.Fatalf("write unrelated owner config: %v", err)
	}
	reloaded := ocm.LoadConfig(oid)
	if reloaded.RuntimeLevelMapper["gpt-4o"] != 2 || !reloaded.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("unrelated full reload lost active switch: %#v override=%t", reloaded.RuntimeLevelMapper, reloaded.RuntimeLevelIsOverride("gpt-4o"))
	}

	if !ocm.RestoreRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 2, 1) {
		t.Fatal("unrelated config version prevented switch restore")
	}
	restored := ocm.GetOrLoadConfig(oid)
	if restored.RuntimeLevelMapper["gpt-4o"] != 1 || restored.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("restored switch state = %#v override=%t, want ordinary level 1 cache", restored.RuntimeLevelMapper, restored.RuntimeLevelIsOverride("gpt-4o"))
	}
}

func TestRuntimeLevelSwitchRestoresRetryResolvedBase(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	const oid = uint(97)
	expected := &OwnerConfig{
		OID:                   oid,
		LevelMapper:           models.LevelMapper{"gpt-*": 1},
		RuntimeLevelMapper:    models.LevelMapper{"gpt-4o": 2},
		runtimeLevelOverrides: make(models.AllowSet),
		loadedFromRedis:       true,
	}
	ocm.configs[oid] = expected

	if !ocm.SwitchRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 2, 3) {
		t.Fatal("temporary level switch from retry-resolved base was rejected")
	}
	if !ocm.RestoreRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 3, 2) {
		t.Fatal("temporary level switch did not restore retry-resolved base")
	}
	restored := ocm.GetOrLoadConfig(oid)
	if restored.RuntimeLevelMapper["gpt-4o"] != 2 || restored.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("restored runtime state = %#v override=%t, want ordinary level 2 cache", restored.RuntimeLevelMapper, restored.RuntimeLevelIsOverride("gpt-4o"))
	}
}

func TestRetryRuntimeLevelReplacementIsConditional(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	const oid = uint(98)
	expected := &OwnerConfig{
		OID:                   oid,
		LevelMapper:           models.LevelMapper{"gpt-*": 1},
		RuntimeLevelMapper:    models.LevelMapper{"gpt-4o": 1},
		runtimeLevelOverrides: make(models.AllowSet),
		loadedFromRedis:       true,
	}
	ocm.configs[oid] = expected

	if !ocm.ReplaceRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 1, 2) {
		t.Fatal("retry resolution did not replace the observed base level")
	}
	if ocm.ReplaceRuntimeLevelMapperValueForConfig(oid, expected, "gpt-4o", 1, 3) {
		t.Fatal("stale retry resolution overwrote a newer exact level")
	}
	if got := ocm.GetOrLoadConfig(oid).RuntimeLevelMapper["gpt-4o"]; got != 2 {
		t.Fatalf("runtime retry level = %d, want 2", got)
	}
}

func TestRuntimeLevelMapperCompactionRejectsStaleSnapshot(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	const oid = uint(96)
	ocm.configs[oid] = &OwnerConfig{
		OID:                   oid,
		LevelMapper:           models.LevelMapper{"gpt-*": 1},
		RuntimeLevelMapper:    models.LevelMapper{"gpt-4o": 1},
		runtimeLevelOverrides: make(models.AllowSet),
		loadedFromRedis:       true,
	}

	stale := ocm.GetOrLoadConfig(oid)
	ocm.SetRuntimeLevelMapperValue(oid, "gpt-4.1", 1)
	if ocm.ReplaceRuntimeLevelMapperForConfig(oid, stale, models.LevelMapper{}) {
		t.Fatal("compaction based on stale runtime snapshot unexpectedly succeeded")
	}
	current := ocm.GetOrLoadConfig(oid)
	if current.RuntimeLevelMapper["gpt-4o"] != 1 || current.RuntimeLevelMapper["gpt-4.1"] != 1 {
		t.Fatalf("stale compaction discarded concurrent cache entries: %#v", current.RuntimeLevelMapper)
	}
}

func TestRuntimeLevelMapperCompactionAlwaysPreservesActiveOverride(t *testing.T) {
	ocm := &OwnerConfigManager{
		configs:  make(map[uint]*OwnerConfig),
		versions: make(map[uint]int64),
	}
	const oid = uint(100)
	expected := &OwnerConfig{
		OID:                   oid,
		LevelMapper:           models.LevelMapper{"gpt-*": 1},
		RuntimeLevelMapper:    models.LevelMapper{"gpt-4o": 2, "gpt-4.1": 1},
		runtimeLevelOverrides: models.AllowSet{"gpt-4o": {}},
		loadedFromRedis:       true,
	}
	ocm.configs[oid] = expected

	if !ocm.ReplaceRuntimeLevelMapperForConfig(oid, expected, models.LevelMapper{}) {
		t.Fatal("runtime compaction was unexpectedly rejected")
	}
	compacted := ocm.GetOrLoadConfig(oid)
	if compacted.RuntimeLevelMapper["gpt-4o"] != 2 || !compacted.RuntimeLevelIsOverride("gpt-4o") {
		t.Fatalf("compaction discarded active override: %#v override=%t", compacted.RuntimeLevelMapper, compacted.RuntimeLevelIsOverride("gpt-4o"))
	}
	if _, exists := compacted.RuntimeLevelMapper["gpt-4.1"]; exists {
		t.Fatalf("compaction retained ordinary cache entry omitted by caller: %#v", compacted.RuntimeLevelMapper)
	}
}

func TestMailRequiresExplicitConfiguration(t *testing.T) {
	if XAIMail != os.Getenv("XAI_MAIL") {
		t.Fatal("system alerts must not default to a built-in recipient")
	}
	for _, key := range []string{"EMAIL_SMTP", "EMAIL_AUTH", "EMAIL_PASS", "EMAIL_SENDER", "XAI_MAIL"} {
		// Setenv restores the previous value on cleanup. Unset the key to test
		// the missing-variable case, which differs from an explicit empty value.
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	mini := miniredis.RunT(t)
	ocm := InitOwnerConfigManagerWithOptions(repo.NewRedisClient(mini.Addr(), "", 0), false)
	cfg := ocm.GetOrLoadConfig(1)
	if cfg.EmailSMTP != "" || cfg.EmailAuth != "" || cfg.EmailPass != "" || cfg.EmailSender != "" || cfg.XAIMail != "" {
		t.Fatal("a new deployment must not have a built-in SMTP account, sender or notification recipient")
	}
}

func TestLoadConfigMergesRedisFieldsOntoDefaultEmailConfig(t *testing.T) {
	t.Setenv("EMAIL_SMTP", "smtp.example.com")
	t.Setenv("EMAIL_PORT", "465")
	t.Setenv("EMAIL_AUTH", "default@example.com")
	t.Setenv("EMAIL_PASS", "default-pass")

	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := redisClient.HSet("conf:1", "EMAIL_AUTH", "tenant@example.com"); err != nil {
		t.Fatalf("failed to seed EMAIL_AUTH: %v", err)
	}
	if err := redisClient.HSet("conf:1", "EMAIL_PASS", "tenant-test-pass"); err != nil {
		t.Fatalf("failed to seed EMAIL_PASS: %v", err)
	}

	cfg := ocm.GetOrLoadConfig(1)
	if cfg == nil {
		t.Fatalf("expected config")
	}
	if cfg.EmailSMTP != "smtp.example.com" {
		t.Fatalf("expected EMAIL_SMTP fallback to default, got %q", cfg.EmailSMTP)
	}
	if cfg.EmailPort != "465" {
		t.Fatalf("expected EMAIL_PORT fallback to default, got %q", cfg.EmailPort)
	}
	if cfg.EmailAuth != "tenant@example.com" {
		t.Fatalf("expected EMAIL_AUTH from redis, got %q", cfg.EmailAuth)
	}
	if cfg.EmailPass != "tenant-test-pass" {
		t.Fatal("expected EMAIL_PASS from redis")
	}
	if cfg.EmailSender != "XSI<tenant@example.com>" {
		t.Fatalf("expected EmailSender to follow EMAIL_AUTH, got %q", cfg.EmailSender)
	}
}

func TestUpdateConfigsKeepsExplicitEmailSender(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := ocm.UpdateConfigs(1, map[string]string{
		"EMAIL_AUTH":   "api_token",
		"EMAIL_PASS":   "cloudflare-token",
		"EMAIL_SENDER": "XSI <noreply@example.com>",
	}); err != nil {
		t.Fatalf("failed to update email config: %v", err)
	}

	cfg := ocm.GetOrLoadConfig(1)
	if cfg.EmailAuth != "api_token" {
		t.Fatalf("expected EMAIL_AUTH api_token, got %q", cfg.EmailAuth)
	}
	if cfg.EmailSender != "XSI <noreply@example.com>" {
		t.Fatalf("expected explicit EMAIL_SENDER to win, got %q", cfg.EmailSender)
	}
}

func TestUpdateConfigEmailAuthKeepsDerivedSenderForOldConfigs(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := ocm.UpdateConfig(1, "EMAIL_AUTH", "new@example.com"); err != nil {
		t.Fatalf("failed to update email auth: %v", err)
	}

	cfg := ocm.GetOrLoadConfig(1)
	if cfg.EmailAuth != "new@example.com" {
		t.Fatalf("expected EMAIL_AUTH new@example.com, got %q", cfg.EmailAuth)
	}
	if cfg.EmailSender != "XSI<new@example.com>" {
		t.Fatalf("expected sender to follow auth for old configs, got %q", cfg.EmailSender)
	}
}

func TestUpdateConfigEmailAuthDoesNotOverwriteExplicitEmailSender(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := ocm.UpdateConfigs(1, map[string]string{
		"EMAIL_AUTH":   "api_token",
		"EMAIL_PASS":   "cloudflare-token",
		"EMAIL_SENDER": "XSI <noreply@example.com>",
	}); err != nil {
		t.Fatalf("failed to update email config: %v", err)
	}
	if err := ocm.UpdateConfig(1, "EMAIL_AUTH", "api_token_v2"); err != nil {
		t.Fatalf("failed to update email auth: %v", err)
	}

	cfg := ocm.GetOrLoadConfig(1)
	if cfg.EmailAuth != "api_token_v2" {
		t.Fatalf("expected EMAIL_AUTH api_token_v2, got %q", cfg.EmailAuth)
	}
	if cfg.EmailSender != "XSI <noreply@example.com>" {
		t.Fatalf("expected explicit sender to be preserved, got %q", cfg.EmailSender)
	}
}

func TestUpdateConfigEmailAuthPreservesExplicitSenderMatchingOldDerivedValue(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	ocm := InitOwnerConfigManagerWithOptions(redisClient, false)

	if err := ocm.UpdateConfigs(1, map[string]string{
		"EMAIL_AUTH":   "old@example.com",
		"EMAIL_SENDER": "XSI<old@example.com>",
	}); err != nil {
		t.Fatalf("failed to update email config: %v", err)
	}
	if err := ocm.UpdateConfig(1, "EMAIL_AUTH", "new@example.com"); err != nil {
		t.Fatalf("failed to update email auth: %v", err)
	}

	cfg := ocm.GetOrLoadConfig(1)
	if cfg.EmailSender != "XSI<old@example.com>" {
		t.Fatalf("expected explicit sender to be preserved, got %q", cfg.EmailSender)
	}
}
