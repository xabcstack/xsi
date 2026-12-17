package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"xsi/conf"
)

func seedRootConfigActor(t *testing.T, env *handlerTestEnv, seed string) string {
	t.Helper()

	root := env.mustGetUser(t, 1)
	root.SecretKey = testSecretKey(seed)
	root.PartialKey = root.SecretKey[len(root.SecretKey)-20:]
	env.cacheUser(root)
	env.mustUpdateRedisUser(t, root)
	return root.SecretKey
}

func TestConfigHandlerAcceptsContextTiersPricing(t *testing.T) {
	env := newHandlerTestEnv(t)
	rootKey := seedRootConfigActor(t, env, "root-context-tiers")

	rec := performConfigRequest(t, env.p, http.MethodPost, rootKey, `{
		"PRICING": "{\"ChatPricing\":{\"gpt-5.4\":{\"InputText\":2.5,\"OutputText\":15,\"Rates\":1,\"ContextTiers\":[{\"InputThreshold\":272000,\"InputText\":5,\"OutputText\":22.5},{\"InputThreshold\":512000,\"InputText\":7.5,\"OutputText\":30}]}}}"
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected pricing update to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	cfg := conf.OwnerConfigs.GetOrLoadConfig(1)
	var pricing AllPricing
	if err := json.Unmarshal([]byte(cfg.Pricing), &pricing); err != nil {
		t.Fatalf("failed to decode stored pricing: %v", err)
	}

	got, ok := pricing.ChatPricing["gpt-5.4"]
	if !ok {
		t.Fatal("expected stored pricing entry for gpt-5.4")
	}
	if len(got.ContextTiers) != 2 {
		t.Fatalf("expected two stored context tiers, got %d", len(got.ContextTiers))
	}
	requireFloatEqual(t, "tier0_threshold", got.ContextTiers[0].InputThreshold, 272000)
	requireFloatEqual(t, "tier1_threshold", got.ContextTiers[1].InputThreshold, 512000)
}

func TestConfigHandlerRejectsDuplicateContextTierThresholds(t *testing.T) {
	env := newHandlerTestEnv(t)
	rootKey := seedRootConfigActor(t, env, "root-context-dup")

	rec := performConfigRequest(t, env.p, http.MethodPost, rootKey, `{
		"PRICING": "{\"ChatPricing\":{\"gpt-5.4\":{\"InputText\":2.5,\"OutputText\":15,\"Rates\":1,\"ContextTiers\":[{\"InputThreshold\":272000,\"InputText\":5,\"OutputText\":22.5},{\"InputThreshold\":272000,\"InputText\":6,\"OutputText\":24}]}}}"
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected duplicate threshold validation to fail with 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "duplicates") {
		t.Fatalf("expected duplicate threshold error, got %s", rec.Body.String())
	}
}
