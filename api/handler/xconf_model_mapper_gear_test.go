package handler

import (
	"encoding/json"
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

func performXConfRequest(t *testing.T, env *handlerTestEnv, actorKey string, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/x-conf", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+actorKey)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	confHandler(rec, req, env.p)
	return rec
}

func createCachedGearUser(t *testing.T, env *handlerTestEnv, root *models.User, name string, gear int) *models.User {
	t.Helper()

	user := env.createUser(t, testUserSeed{
		name:      name,
		email:     name + "@example.com",
		pid:       root.ID,
		oid:       root.ID,
		dna:       ".1.",
		rates:     1,
		level:     1,
		gear:      max(gear, 1),
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	if gear == 0 {
		if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("gear", 0).Error; err != nil {
			t.Fatalf("failed to set gear 0 for user %d: %v", user.ID, err)
		}
		user.Gear = 0
	}
	return env.cacheUser(user)
}

func createCachedLevelUser(t *testing.T, env *handlerTestEnv, root *models.User, name string, level int, gear int) *models.User {
	t.Helper()

	user := env.createUser(t, testUserSeed{
		name:      name,
		email:     name + "@example.com",
		pid:       root.ID,
		oid:       root.ID,
		dna:       ".1.",
		rates:     1,
		level:     level,
		gear:      max(gear, 1),
		factor:    1,
		tpd:       1000,
		userLimit: 1,
	})
	if gear == 0 {
		if err := env.db.Model(&models.User{}).Where("id = ?", user.ID).Update("gear", 0).Error; err != nil {
			t.Fatalf("failed to set gear 0 for user %d: %v", user.ID, err)
		}
		user.Gear = 0
	}
	return env.cacheUser(user)
}

func TestXConfModelMapperCanTargetSpecificGear(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	gear0 := createCachedGearUser(t, env, root, "xconf-mm-gear0", 0)
	gear1 := createCachedGearUser(t, env, root, "xconf-mm-gear1", 1)
	gear2 := createCachedGearUser(t, env, root, "xconf-mm-gear2", 2)
	cachedGear0 := createCachedGearUser(t, env, root, "xconf-mm-cache-gear0", 1)
	cachedGear0.Gear = 0

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"ModelMapper":"gpt-5.5*=101"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["ModelMapperUpdated"]; got != float64(2) {
		t.Fatalf("expected two Gear 0 users to be updated, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Gear"]; got != float64(0) {
		t.Fatalf("expected response Gear 0, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).ModelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Gear update must not change owner mapper, got %#v", ownerMapper)
	}
	if got := env.mustGetCachedUser(t, gear0.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected Gear 0 mapper to be set, got %q", got)
	}
	if got := env.mustGetCachedUser(t, cachedGear0.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected cached Gear 0 mapper to be set, got %q", got)
	}
	if _, ok := env.mustGetCachedUser(t, gear1.ID).ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("expected Gear 1 mapper to remain unchanged")
	}
	if _, ok := env.mustGetCachedUser(t, gear2.ID).ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("expected Gear 2 mapper to remain unchanged")
	}

	rec = performXConfRequest(t, env, root.SecretKey, `{"Gear":2,"ModelMapper":"gpt-5.5*=102"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := env.mustGetCachedUser(t, gear2.ID).ModelMapper["gpt-5.5*"]; got != "102" {
		t.Fatalf("expected Gear 2 mapper to be set, got %q", got)
	}
	if got := env.mustGetCachedUser(t, gear0.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected Gear 0 mapper to remain unchanged, got %q", got)
	}
}

func TestXConfModelMapperCanTargetSpecificLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level1 := createCachedLevelUser(t, env, root, "xconf-mm-level1", 1, 1)
	level2 := createCachedLevelUser(t, env, root, "xconf-mm-level2", 2, 1)
	cachedLevel2 := createCachedLevelUser(t, env, root, "xconf-mm-cache-level2", 1, 1)
	cachedLevel2.Level = 2

	rec := performXConfRequest(t, env, root.SecretKey, `{"Level":2,"ModelMapper":"gpt-5.5*=102"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["ModelMapperUpdated"]; got != float64(2) {
		t.Fatalf("expected two Level 2 users to be updated, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Level"]; got != float64(2) {
		t.Fatalf("expected response Level 2, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).ModelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Level update must not change owner mapper, got %#v", ownerMapper)
	}
	if got := env.mustGetCachedUser(t, level2.ID).ModelMapper["gpt-5.5*"]; got != "102" {
		t.Fatalf("expected Level 2 mapper to be set, got %q", got)
	}
	if got := env.mustGetCachedUser(t, cachedLevel2.ID).ModelMapper["gpt-5.5*"]; got != "102" {
		t.Fatalf("expected cached Level 2 mapper to be set, got %q", got)
	}
	if _, ok := env.mustGetCachedUser(t, level1.ID).ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("expected Level 1 mapper to remain unchanged")
	}
}

func TestXConfLevelMapperCanTargetSpecificUserLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level1 := createCachedLevelUser(t, env, root, "xconf-lm-level1", 1, 0)
	level2 := createCachedLevelUser(t, env, root, "xconf-lm-level2", 2, 0)
	level2Gear1 := createCachedLevelUser(t, env, root, "xconf-lm-level2-gear1", 2, 1)
	cachedLevel2Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-level2-cache", 2, 1)
	cachedLevel2Gear0.Gear = 0

	rec := performXConfRequest(t, env, root.SecretKey, `{"Level":2,"LevelMapper":"gpt-*=1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["LevelMapperUpdated"]; got != float64(2) {
		t.Fatalf("expected two Level 2 users to be updated, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).LevelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Level update must not change owner level mapper, got %#v", ownerMapper)
	}
	if got := env.mustGetCachedUser(t, level2.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected Level 2 level mapper to be set, got %d", got)
	}
	if got := env.mustGetCachedUser(t, cachedLevel2Gear0.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected cached Gear 0 level mapper to be set, got %d", got)
	}
	if _, ok := env.mustGetCachedUser(t, level1.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Level 1 level mapper to remain unchanged")
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear1.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Gear 1 level mapper to remain unchanged")
	}
}

func TestXConfLevelMapperGearOnlyKeepsGlobalBehavior(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level1Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-gear-level1", 1, 0)
	level2Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-gear-level2", 2, 0)
	level2Gear1 := createCachedLevelUser(t, env, root, "xconf-lm-gear-level2-gear1", 2, 1)

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"LevelMapper":"gpt-*=1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if _, ok := response["LevelMapperUpdated"]; ok {
		t.Fatalf("did not expect targeted update count for Gear-only LevelMapper response=%s", rec.Body.String())
	}
	if _, ok := response["Gear"]; ok {
		t.Fatalf("did not expect Gear in Gear-only LevelMapper response: %#v", response["Gear"])
	}
	if _, ok := response["Level"]; ok {
		t.Fatalf("did not expect Level in Gear-only response: %#v", response["Level"])
	}

	if got := conf.OwnerConfigs.GetOrLoadConfig(root.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected Gear-only LevelMapper to update owner mapper, got %d", got)
	}
	if got := env.mustGetCachedUser(t, level1Gear0.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected Level 1 Gear 0 level mapper to be set, got %d", got)
	}
	if got := env.mustGetCachedUser(t, level2Gear0.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected Level 2 Gear 0 level mapper to be set, got %d", got)
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear1.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Gear 1 level mapper to remain unchanged")
	}
}

func TestXConfLevelMapperUpdateDoesNotPersistRuntimeExactCache(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	if err := conf.OwnerConfigs.UpdateConfig(root.ID, "LEVEL_MAPPER", "gpt-*=1"); err != nil {
		t.Fatalf("seed owner level mapper: %v", err)
	}
	conf.OwnerConfigs.SetRuntimeLevelMapperValue(root.ID, "101", 1)

	rec := performXConfRequest(t, env, root.SecretKey, `{"LevelMapper":"claude-*=1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	raw, err := env.redis.HGet("conf:1", "LEVEL_MAPPER")
	if err != nil {
		t.Fatalf("read persisted LEVEL_MAPPER: %v", err)
	}
	mapper, _ := conf.NormalizeLevelMapper(raw)
	if mapper["gpt-*"] != 1 || mapper["claude-*"] != 1 {
		t.Fatalf("configured mappings were not preserved: %#v raw=%q", mapper, raw)
	}
	if _, leaked := mapper["101"]; leaked {
		t.Fatalf("runtime exact cache leaked into Redis: %#v raw=%q", mapper, raw)
	}
	config := conf.OwnerConfigs.GetOrLoadConfig(root.ID)
	if len(config.RuntimeLevelMapper) != 0 {
		t.Fatalf("stale runtime cache survived LEVEL_MAPPER update: %#v", config.RuntimeLevelMapper)
	}
}

func TestXConfModelMapperCanTargetGearAndLevelUsingCachedState(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level1Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level1", 1, 0)
	level2Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level2", 2, 0)
	level2Gear1 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level2-gear1", 2, 1)
	cachedLevel2Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-combo-cache", 2, 1)
	cachedLevel2Gear0.Gear = 0

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"Level":2,"ModelMapper":"gpt-5.5*=102"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["ModelMapperUpdated"]; got != float64(2) {
		t.Fatalf("expected two Gear 0 Level 2 users to be updated, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Gear"]; got != float64(0) {
		t.Fatalf("expected response Gear 0, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Level"]; got != float64(2) {
		t.Fatalf("expected response Level 2, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).ModelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Gear+Level update must not change owner model mapper, got %#v", ownerMapper)
	}
	if got := env.mustGetCachedUser(t, level2Gear0.ID).ModelMapper["gpt-5.5*"]; got != "102" {
		t.Fatalf("expected Level 2 Gear 0 model mapper to be set, got %q", got)
	}
	if got := env.mustGetCachedUser(t, cachedLevel2Gear0.ID).ModelMapper["gpt-5.5*"]; got != "102" {
		t.Fatalf("expected cached Gear 0 model mapper to be set, got %q", got)
	}
	if _, ok := env.mustGetCachedUser(t, level1Gear0.ID).ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("expected Level 1 Gear 0 model mapper to remain unchanged")
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear1.ID).ModelMapper["gpt-5.5*"]; ok {
		t.Fatalf("expected Level 2 Gear 1 model mapper to remain unchanged")
	}
}

func TestXConfLevelMapperCanTargetGearAndLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level1Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level1", 1, 0)
	level2Gear0 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level2", 2, 0)
	level2Gear1 := createCachedLevelUser(t, env, root, "xconf-lm-combo-level2-gear1", 2, 1)

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"Level":2,"LevelMapper":"gpt-*=1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["LevelMapperUpdated"]; got != float64(1) {
		t.Fatalf("expected one Gear 0 Level 2 user to be updated, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Gear"]; got != float64(0) {
		t.Fatalf("expected response Gear 0, got %#v response=%s", got, rec.Body.String())
	}
	if got := response["Level"]; got != float64(2) {
		t.Fatalf("expected response Level 2, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).LevelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Gear+Level update must not change owner level mapper, got %#v", ownerMapper)
	}
	if got := env.mustGetCachedUser(t, level2Gear0.ID).LevelMapper["gpt-*"]; got != 1 {
		t.Fatalf("expected Level 2 Gear 0 level mapper to be set, got %d", got)
	}
	if _, ok := env.mustGetCachedUser(t, level1Gear0.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Level 1 Gear 0 level mapper to remain unchanged")
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear1.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Level 2 Gear 1 level mapper to remain unchanged")
	}
}

func TestXConfLevelMapperGearAndLevelWithPositiveGearDoesNotUpdateInheritedUsers(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	level2Gear0 := createCachedLevelUser(t, env, root, "xlm-pos-g0", 2, 0)
	level2Gear1 := createCachedLevelUser(t, env, root, "xlm-pos-g1", 2, 1)

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":1,"Level":2,"LevelMapper":"gpt-*=1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if got := response["LevelMapperUpdated"]; got != float64(0) {
		t.Fatalf("expected no inherited Gear 1 users to be updated, got %#v response=%s", got, rec.Body.String())
	}

	if ownerMapper := conf.OwnerConfigs.GetOrLoadConfig(root.ID).LevelMapper; len(ownerMapper) != 0 {
		t.Fatalf("targeted Gear+Level update must not change owner level mapper, got %#v", ownerMapper)
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear0.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Level 2 Gear 0 level mapper to remain unchanged")
	}
	if _, ok := env.mustGetCachedUser(t, level2Gear1.ID).LevelMapper["gpt-*"]; ok {
		t.Fatalf("expected Level 2 Gear 1 level mapper to remain unchanged")
	}
}

func TestXConfModelMapperBatchWithoutGearUpdatesAllGears(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	gear0 := createCachedGearUser(t, env, root, "xconf-mm-all-gear0", 0)
	gear1 := createCachedGearUser(t, env, root, "xconf-mm-all-gear1", 1)

	rec := performXConfRequest(t, env, root.SecretKey, `{"ModelMapper":"gpt-5.5*=101"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if got := conf.OwnerConfigs.GetOrLoadConfig(root.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected owner mapper to be updated, got %q", got)
	}
	if got := env.mustGetCachedUser(t, gear0.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected Gear 0 local mapper to be updated, got %q", got)
	}
	if got := env.mustGetCachedUser(t, gear1.ID).ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected Gear 1 local mapper to be updated, got %q", got)
	}
}

func TestSetUserModelMapperAllowsGearZero(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	gear0 := createCachedGearUser(t, env, root, "xconf-mm-helper-gear0", 0)

	if changed := setUserModelMapper(gear0, "gpt-5.5*=101"); !changed {
		t.Fatalf("expected helper to update Gear 0 mapper")
	}
	if got := gear0.ModelMapper["gpt-5.5*"]; got != "101" {
		t.Fatalf("expected Gear 0 mapper to be set, got %q", got)
	}
}

func TestXConfModelMapperRejectsNegativeGear(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)

	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":-1,"ModelMapper":"gpt-5.5*=101"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Invalid Gear") {
		t.Fatalf("expected invalid gear error, got %s", rec.Body.String())
	}
}

func TestXConfModelMapperRejectsInvalidLevel(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)

	rec := performXConfRequest(t, env, root.SecretKey, `{"Level":0,"ModelMapper":"gpt-5.5*=101"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Invalid Level") {
		t.Fatalf("expected invalid level error, got %s", rec.Body.String())
	}
}

func TestXConfRoutingSkipsDepartedTenantMembers(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	other := newTenantOwner(t, env, "other-tenant")
	first := createCachedGearUser(t, env, root, "first-member", 0).ID
	deleted := createCachedGearUser(t, env, root, "deleted-member", 0).ID
	moved := createCachedGearUser(t, env, root, "moved-member", 0).ID
	stale := createCachedGearUser(t, env, root, "stale-member", 0).ID
	last := createCachedGearUser(t, env, root, "last-member", 0).ID

	// Change membership after the SELECT, before the first member is edited.
	enumerated := false
	err := env.db.Callback().Query().After("gorm:query").Register("test:departed-members", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]models.User); !ok || enumerated {
			return
		}
		enumerated = true
		if rec := env.performDelete(t, root.SecretKey, deleted); rec.Code != http.StatusOK {
			t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
		}
		if err := env.db.Model(&models.User{}).Where("id IN ?", []uint{moved, stale}).Update("oid", other.ID).Error; err != nil {
			t.Fatal(err)
		}
		// One migration has reached memory, the other is only visible in SQL.
		mu := env.p.getUserLock(moved)
		mu.Lock()
		env.mustGetCachedUser(t, moved).OID = other.ID
		mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"ModelMapper":"gpt-5.5*=101"}`)
	var response struct{ ModelMapperUpdated int }
	if !enumerated || rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.ModelMapperUpdated != 2 {
		t.Fatalf("expected two remaining members updated: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := env.p.user.Get(deleted); !errors.Is(err, repo.ErrUserNotFound) {
		t.Fatalf("deleted account restored: %v", err)
	}
	if _, found := env.p.userCache.Load(deleted); found {
		t.Error("deleted account republished")
	}
	for id, want := range map[uint]string{first: "101", moved: "", stale: "", last: "101"} {
		for _, user := range []*models.User{env.mustGetUser(t, id), env.mustGetCachedUser(t, id)} {
			if got := user.ModelMapper["gpt-5.5*"]; got != want {
				t.Errorf("user %d mapper = %q, want %q", id, got, want)
			}
		}
	}
}

func TestXConfRoutingPropagatesStorageErrors(t *testing.T) {
	env := newHandlerTestEnv(t)
	root := cacheRootForAuthenticatedUpdate(t, env)
	user := createCachedGearUser(t, env, root, "storage-error", 0)
	if err := env.db.Exec("CREATE TRIGGER reject_mapper BEFORE UPDATE OF model_mapper ON users BEGIN SELECT RAISE(ABORT, 'write failed'); END").Error; err != nil {
		t.Fatal(err)
	}
	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":0,"ModelMapper":"gpt-5.5*=101"}`)
	if rec.Code != http.StatusInternalServerError || len(user.ModelMapper) != 0 {
		t.Fatalf("failed write: %d %s, mapper=%v", rec.Code, rec.Body.String(), user.ModelMapper)
	}
}

func TestXConfRevalidatesOwnerAfterReadingBody(t *testing.T) {
	for _, change := range []string{"rotate", "rotate same suffix", "demote", "remote disable"} {
		t.Run(change, func(t *testing.T) {
			env := newHandlerTestEnv(t)
			conf.SingleMode = change != "remote disable"
			owner := newTenantOwner(t, env, "config-owner")
			member := newTenantChild(t, env, "config-member", owner)
			cacheTenantUsers(t, env, owner, member)
			body := &beforeBodyRead{strings.NewReader(`{"ModelMapper":"gpt-5.5*=101"}`), func() {
				switch change {
				case "rotate", "rotate same suffix":
					key := testSecretKey("new-owner-key")
					if change == "rotate same suffix" {
						key = mutateKeyKeepingLast32(owner.SecretKey)
					}
					confirm := time.Now().Format(conf.DateFormat) + "-ROTATE-SELF"
					req := httptest.NewRequest(http.MethodPost, "/x-self", strings.NewReader(fmt.Sprintf(`{"key":%q,"confirm":%q}`, key, confirm)))
					req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
					rec := httptest.NewRecorder()
					rotateSelfKey(rec, req, env.p)
					if rec.Code != http.StatusOK {
						t.Fatalf("rotate: %d %s", rec.Code, rec.Body.String())
					}
					if change == "rotate same suffix" && env.mustGetUser(t, owner.ID).PartialKey != owner.PartialKey {
						t.Fatal("rotation failed to preserve the partial key")
					}
				case "demote":
					mu := env.p.getUserLock(owner.ID)
					mu.Lock()
					env.mustGetCachedUser(t, owner.ID).OID = 1
					mu.Unlock()
				case "remote disable":
					if err := env.db.Model(&models.User{}).Where("id = ?", owner.ID).Update("status", false).Error; err != nil {
						t.Fatal(err)
					}
				}
			}}
			req := httptest.NewRequest(http.MethodPost, "/x-conf", body)
			req.Header.Set("Authorization", "Bearer "+owner.SecretKey)
			rec := httptest.NewRecorder()
			confHandler(rec, req, env.p)
			if rec.Code != http.StatusForbidden || len(conf.OwnerConfigs.GetOrLoadConfig(owner.ID).ModelMapper) != 0 ||
				len(env.mustGetUser(t, member.ID).ModelMapper) != 0 || len(env.mustGetUser(t, owner.ID).ModelMapper) != 0 {
				t.Fatalf("stale owner request: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSharedRoutingChecksCommittedMembers(t *testing.T) {
	env := newHandlerTestEnv(t)
	conf.SingleMode = false
	root := cacheRootForAuthenticatedUpdate(t, env)
	first := createCachedGearUser(t, env, root, "stalegear", 1)
	first.Gear = 2 // This gateway still has a stale gear.
	second := createCachedGearUser(t, env, root, "movedgear", 1)
	var enumerated bool
	err := env.db.Callback().Query().After("gorm:query").Register("test:peer-update", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]models.User); !ok || enumerated {
			return
		}
		enumerated = true
		if err := env.db.Model(&models.User{}).Where("id = ?", second.ID).Update("gear", 2).Error; err != nil {
			t.Fatal(err)
		}
		if err := env.db.Model(&models.User{}).Where("id = ?", first.ID).Update("alias", "peer").Error; err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := performXConfRequest(t, env, root.SecretKey, `{"Gear":1,"ModelMapper":"gpt-5.5*=101"}`)
	if !enumerated || rec.Code != http.StatusOK {
		t.Fatalf("update: %d %s", rec.Code, rec.Body.String())
	}
	stored, err := env.redis.GetUserByID(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range []*models.User{first, stored, env.mustGetUser(t, first.ID)} {
		if user.Alias != "peer" || user.Gear != 1 || user.ModelMapper["gpt-5.5*"] != "101" {
			t.Fatalf("wrong committed configuration: alias=%s gear=%d mapper=%v", user.Alias, user.Gear, user.ModelMapper)
		}
	}
	if len(env.mustGetUser(t, second.ID).ModelMapper) != 0 {
		t.Fatal("updated an account that changed gear during enumeration")
	}
}
