package handler

import (
	"testing"

	"xsi/conf"
)

const (
	testMapperMiniModel    = "101" // Numeric model IDs are always valid in modelExistsFor.
	testMapperDefaultModel = "102"
)

func TestGetModelWithConfigCachesExactMappingFromUserWildcard(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-user-wildcard",
		email:     "mapper-user-wildcard@example.com",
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
	user.ModelMapper["gpt-*"] = "gpt-4.1"
	env.cacheUser(user)

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getModelWithConfig(snapshot, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != "gpt-4.1" {
		t.Fatalf("expected mapped model gpt-4.1, got %q", got)
	}

	live := env.mustGetCachedUser(t, user.ID)
	if live.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected live cache to store exact mapping, got %#v", live.ModelMapper)
	}
	if snapshot.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected snapshot to store exact mapping, got %#v", snapshot.ModelMapper)
	}
}

func TestGetModelWithConfigCachesOwnerMapperResultToUser(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-cache",
		email:     "mapper-owner-cache@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "gpt-4o=gpt-4.1"); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getModelWithConfig(snapshot, "gpt-4o", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != "gpt-4.1" {
		t.Fatalf("expected mapped model gpt-4.1, got %q", got)
	}

	live := env.mustGetCachedUser(t, user.ID)
	if live.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected live cache to store owner mapping, got %#v", live.ModelMapper)
	}
	if snapshot.ModelMapper["gpt-4o"] != "gpt-4.1" {
		t.Fatalf("expected snapshot to store owner mapping, got %#v", snapshot.ModelMapper)
	}
}

func TestGetModelWithConfigCachesIdentityForValidModel(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-identity-cache",
		email:     "mapper-identity-cache@example.com",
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

	got := env.p.getModelWithConfig(snapshot, "acme-model-1", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != "acme-model-1" {
		t.Fatalf("expected identity mapped model acme-model-1, got %q", got)
	}

	live := env.mustGetCachedUser(t, user.ID)
	if live.ModelMapper["acme-model-1"] != "acme-model-1" {
		t.Fatalf("expected live cache to store identity mapping, got %#v", live.ModelMapper)
	}
	if snapshot.ModelMapper["acme-model-1"] != "acme-model-1" {
		t.Fatalf("expected snapshot to store identity mapping, got %#v", snapshot.ModelMapper)
	}
}

func TestResetModelMapperForCompactsExactCacheAgainstOwnerMapper(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-compact",
		email:     "mapper-owner-compact@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "gpt-*=gpt-4.1"); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	mapper := map[string]string{
		"gpt-4o": "gpt-4.1",
	}
	resetModelMapperFor(user.OID, mapper)
	if len(mapper) != 0 {
		t.Fatalf("expected exact cache to be compacted against owner mapper, got %#v", mapper)
	}
}

func TestResetModelMapperForCompactsOwnerDuplicateWildcardWhenNoUserFallbackConflict(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-wildcard-compact",
		email:     "mapper-owner-wildcard-compact@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "claude-haiku*="+testMapperMiniModel); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	mapper := map[string]string{
		"claude-haiku*": testMapperMiniModel,
	}
	resetModelMapperFor(user.OID, mapper)
	if len(mapper) != 0 {
		t.Fatalf("expected owner duplicate wildcard to be compacted, got %#v", mapper)
	}
}

func TestResetModelMapperForKeepsOwnerDuplicateWildcardWhenUserFallbackWouldChangeResult(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-wildcard-override",
		email:     "mapper-owner-wildcard-override@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "claude-haiku*="+testMapperMiniModel); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	mapper := map[string]string{
		"*":             testMapperDefaultModel,
		"claude-haiku*": testMapperMiniModel,
	}
	resetModelMapperFor(user.OID, mapper)
	if got := mapper["claude-haiku*"]; got != testMapperMiniModel {
		t.Fatalf("expected claude-haiku override to be preserved, got %q in %#v", got, mapper)
	}

	got, ok := findModel(mapper, "claude-haiku-4-5")
	if !ok || got != testMapperMiniModel {
		t.Fatalf("expected claude-haiku request to resolve to mini, got %q found=%v mapper=%#v", got, ok, mapper)
	}
}

func TestResetModelMapperForKeepsOwnerDuplicateWildcardAcrossOverlappingUserPattern(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-wildcard-overlap",
		email:     "mapper-owner-wildcard-overlap@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "*-mini="+testMapperMiniModel); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	mapper := map[string]string{
		"gpt*":   testMapperDefaultModel,
		"*-mini": testMapperMiniModel,
	}
	resetModelMapperFor(user.OID, mapper)
	if got := mapper["*-mini"]; got != testMapperMiniModel {
		t.Fatalf("expected overlapping wildcard override to be preserved, got %q in %#v", got, mapper)
	}

	got, ok := findModel(mapper, "gpt-mini")
	if !ok || got != testMapperMiniModel {
		t.Fatalf("expected overlapping wildcard request to resolve to mini, got %q found=%v mapper=%#v", got, ok, mapper)
	}
}

func TestResetModelMapperForKeepsOwnerDuplicateExactWhenUserFallbackWouldChangeResult(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-owner-exact-override",
		email:     "mapper-owner-exact-override@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "claude-haiku-4-5="+testMapperMiniModel); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	mapper := map[string]string{
		"*":                testMapperDefaultModel,
		"claude-haiku-4-5": testMapperMiniModel,
	}
	resetModelMapperFor(user.OID, mapper)
	if got := mapper["claude-haiku-4-5"]; got != testMapperMiniModel {
		t.Fatalf("expected exact claude-haiku override to be preserved, got %q in %#v", got, mapper)
	}
}

func TestGetModelWithConfigPrefersHigherWeightedWildcard(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:      "mapper-weighted-wildcard",
		email:     "mapper-weighted-wildcard@example.com",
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

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_MAPPER", "*=gpt-5.4,gpt-*-spark*=gpt-5.3-codex-spark,gpt-5.3-codex*=gpt-5.3-codex,gpt-5.4=gpt-5.4"); err != nil {
		t.Fatalf("failed to seed owner model mapper: %v", err)
	}

	snapshot, found := getUserByID(user.ID, env.p)
	if !found || snapshot == nil {
		t.Fatalf("expected snapshot user %d", user.ID)
	}

	got := env.p.getModelWithConfig(snapshot, "gpt-5.3-codex-spark", conf.OwnerConfigs.GetOrLoadConfig(user.OID))
	if got != "gpt-5.3-codex-spark" {
		t.Fatalf("expected spark mapping, got %q", got)
	}

	live := env.mustGetCachedUser(t, user.ID)
	if live.ModelMapper["gpt-5.3-codex-spark"] != "gpt-5.3-codex-spark" {
		t.Fatalf("expected live cache to store weighted mapping, got %#v", live.ModelMapper)
	}
}
