package handler

import (
	"strings"
	"testing"

	"xsi/conf"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

func TestGetEffectivePricingClearsRetainedRawOverlay(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	manager := conf.InitOwnerConfigManagerWithOptions(redisClient, false)

	oldManager := conf.OwnerConfigs
	conf.OwnerConfigs = manager
	t.Cleanup(func() { conf.OwnerConfigs = oldManager })

	const oid = uint(99073)
	ownerPricingCache.Delete(oid)
	t.Cleanup(func() { ownerPricingCache.Delete(oid) })

	raw := `{"ChatPricing":{}}` + strings.Repeat(" ", 1<<20)
	if err := manager.UpdateConfig(oid, "PRICING", raw); err != nil {
		t.Fatalf("seed pricing: %v", err)
	}
	_ = getEffectivePricing(oid)
	entryValue, ok := ownerPricingCache.Load(oid)
	if !ok {
		t.Fatal("expected populated owner pricing cache")
	}
	if entry := entryValue.(*ownerPricingEntry); len(entry.raw) != len(raw) {
		t.Fatalf("cached raw length = %d, want %d", len(entry.raw), len(raw))
	}

	if err := manager.UpdateConfig(oid, "PRICING", ""); err != nil {
		t.Fatalf("clear pricing: %v", err)
	}
	if got := getEffectivePricing(oid); got != defaultEffective {
		t.Fatal("cleared owner pricing did not fall back to defaults")
	}
	if _, ok := ownerPricingCache.Load(oid); ok {
		t.Fatal("cleared owner pricing retained its raw cache entry")
	}
}

func TestFindOptimalForMatchesOwnerCustomModels(t *testing.T) {
	loadTestPricing(t)

	mini := miniredis.RunT(t)
	manager := conf.InitOwnerConfigManagerWithOptions(repo.NewRedisClient(mini.Addr(), "", 0), false)
	oldManager := conf.OwnerConfigs
	conf.OwnerConfigs = manager
	t.Cleanup(func() { conf.OwnerConfigs = oldManager })

	const oid = uint(99074)
	ownerPricingCache.Delete(oid)
	t.Cleanup(func() { ownerPricingCache.Delete(oid) })

	raw := `{"ChatPricing":{"zeta-image-2":{"Rates":1},"zeta-image-2.6-flare":{"Rates":1}}}`
	if err := manager.UpdateConfig(oid, "PRICING", raw); err != nil {
		t.Fatalf("seed owner pricing: %v", err)
	}

	for input, want := range map[string]string{
		"zeta-image-2.5-flare": "zeta-image-2.6-flare",
		"zeta-image-2.5":       "zeta-image-2",
		"vendor/zeta-image-2":  "zeta-image-2",
	} {
		if got, ok := findOptimalFor(oid, input); !ok || got != want {
			t.Errorf("findOptimalFor(%d, %q) = %q, %v, want %q", oid, input, got, ok, want)
		}
	}
	if got, ok := findOptimalFor(0, "zeta-image-2.5-flare"); ok {
		t.Errorf("owner custom model leaked into the system catalog: %q", got)
	}

	// Both indexes cover the whole system catalog.
	for _, owner := range []uint{0, oid} {
		for _, model := range modelList {
			if got, ok := findOptimalFor(owner, strings.ToUpper(model)); !ok || !strings.EqualFold(got, model) {
				t.Errorf("findOptimalFor(%d, %q) = %q, %v, want %q", owner, strings.ToUpper(model), got, ok, model)
			}
		}
	}
}
