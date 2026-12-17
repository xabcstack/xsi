package handler

import (
	"encoding/json"
	"testing"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

func TestNormalizeModelLimitsConfigValueKeepsUnsetFieldsSparse(t *testing.T) {
	normalized, err := normalizeModelLimitsConfigValue(`{"nova-micro":{"rpd":1}}`, nil)
	if err != nil {
		t.Fatalf("unexpected normalize error: %v", err)
	}

	var payload map[string]map[string]float64
	if err := json.Unmarshal([]byte(normalized), &payload); err != nil {
		t.Fatalf("failed to parse normalized payload: %v", err)
	}

	fields, ok := payload["nova-micro"]
	if !ok {
		t.Fatalf("expected nova-micro entry in normalized payload")
	}
	if got := fields["rpd"]; got != 1 {
		t.Fatalf("expected rpd=1, got %v", got)
	}
	if _, ok := fields["rpm"]; ok {
		t.Fatalf("expected unset rpm to stay omitted, got %+v", fields)
	}
	if _, ok := fields["tpm"]; ok {
		t.Fatalf("expected unset tpm to stay omitted, got %+v", fields)
	}
}

func TestNormalizeModelLimitsConfigValueDeletesRequestedModels(t *testing.T) {
	ownerConfig := &conf.OwnerConfig{
		ModelLimits: models.ModelLimits{
			"nova-micro": {
				RPM: 1,
				RPH: 1,
				RPD: 1,
				TPM: conf.MaxInt64Limit,
				TPH: conf.MaxInt64Limit,
				TPD: conf.MaxInt64Limit,
			},
			"gpt-4o": {
				RPM: 2,
				RPH: 2,
				RPD: 2,
				TPM: conf.MaxInt64Limit,
				TPH: conf.MaxInt64Limit,
				TPD: conf.MaxInt64Limit,
			},
		},
	}

	normalized, err := normalizeModelLimitsConfigValue(`-nova-micro`, ownerConfig)
	if err != nil {
		t.Fatalf("unexpected normalize error: %v", err)
	}

	var payload models.ModelLimits
	if err := json.Unmarshal([]byte(normalized), &payload); err != nil {
		t.Fatalf("failed to parse normalized payload: %v", err)
	}
	if _, ok := payload["nova-micro"]; ok {
		t.Fatalf("expected nova-micro to be deleted, got %+v", payload)
	}
	if _, ok := payload["gpt-4o"]; !ok {
		t.Fatalf("expected remaining model limits to be preserved, got %+v", payload)
	}
}

func TestNormalizeModelLimitsConfigValueRejectsSelectiveDeleteWithoutOwnerConfig(t *testing.T) {
	if _, err := normalizeModelLimitsConfigValue(`-nova-micro`, nil); err == nil {
		t.Fatalf("expected selective delete without owner config to fail")
	}
}

func TestNormalizeModelLimitsConfigForOwnerLoadsExistingLimitsForDelete(t *testing.T) {
	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)

	oldOwnerConfigs := conf.OwnerConfigs
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(redisClient, false)
	t.Cleanup(func() {
		conf.OwnerConfigs = oldOwnerConfigs
	})

	if err := conf.OwnerConfigs.UpdateConfig(1, "MODEL_LIMITS", `{"nova-micro":{"rpd":1},"gpt-4o":{"rpd":2}}`); err != nil {
		t.Fatalf("failed to seed owner model limits: %v", err)
	}

	normalized, _, err := normalizeModelLimitsConfigForOwner(1, `-gpt-4o`, nil)
	if err != nil {
		t.Fatalf("unexpected normalize error: %v", err)
	}

	var payload models.ModelLimits
	if err := json.Unmarshal([]byte(normalized), &payload); err != nil {
		t.Fatalf("failed to parse normalized payload: %v", err)
	}
	if _, ok := payload["gpt-4o"]; ok {
		t.Fatalf("expected gpt-4o to be deleted, got %+v", payload)
	}
	if _, ok := payload["nova-micro"]; !ok {
		t.Fatalf("expected nova-micro to be preserved, got %+v", payload)
	}
}
