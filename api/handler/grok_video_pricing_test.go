package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

func TestGrokVideoPricingIsDiscoverable(t *testing.T) {
	loadTestPricing(t)

	tests := []struct {
		model      string
		inputImage float64
		prices     map[string]float64
	}{
		{
			model:      "grok-imagine-video",
			inputImage: 0.002,
			prices:     map[string]float64{"480p": 0.05, "720p": 0.07},
		},
		{
			model:      "grok-imagine-video-1.5",
			inputImage: 0.01,
			prices:     map[string]float64{"480p": 0.08, "720p": 0.14, "1080p": 0.25},
		},
	}

	pricing := getEffectivePricing(0)
	for _, test := range tests {
		configured, ok := pricing.VideoPricing[test.model]
		if !ok {
			t.Fatalf("expected VideoPricing entry for %s", test.model)
		}
		requireFloatEqual(t, test.model+" InputImage", configured.InputImage, test.inputImage)
		for resolution, price := range test.prices {
			requireFloatEqual(t, test.model+" "+resolution, configured.Resolutions[resolution], price)
		}
		if !modelExists(test.model) || !epContainsModel(pricing, test.model) {
			t.Fatalf("expected %s to be registered as a model", test.model)
		}
	}
	if _, ok := pricing.VideoPricing["grok-imagine-video-1.5-preview"]; ok {
		t.Fatal("preview alias must not be published in default VideoPricing")
	}

	data, err := buildModelListJSON(&models.User{})
	if err != nil {
		t.Fatalf("build model list: %v", err)
	}
	var response modelListResponse
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatalf("decode model list: %v", err)
	}
	listed := make(map[string]bool, len(response.Data))
	for _, model := range response.Data {
		listed[model.ID] = true
	}
	for _, test := range tests {
		if !listed[test.model] {
			t.Fatalf("%s is missing from /v1/models payload", test.model)
		}
	}
	if listed["grok-imagine-video-1.5-preview"] {
		t.Fatal("preview alias must not be published in /v1/models payload")
	}

	records := buildPricingCatalogRecords(pricing, pricing, 1, 1, 1)
	for _, record := range records {
		if record.ID != "grok-imagine-video-1.5" {
			continue
		}
		if record.Category != "VideoPricing" || record.Kind != "video" || record.Unit != "per_second" {
			t.Fatalf("unexpected video catalog metadata: %#v", record)
		}
		configured := pricing.VideoPricing[record.ID]
		requireFloatEqual(t, "catalog model rates", record.Rates.Model, configured.Rates)
		resolutions, ok := record.Final["Resolutions"].(map[string]interface{})
		if !ok {
			t.Fatalf("video catalog resolutions have type %T", record.Final["Resolutions"])
		}
		requireFloatEqual(t, "catalog final 1080p", resolutions["1080p"].(float64), configured.Resolutions["1080p"]*configured.Rates)
		return
	}
	t.Fatal("stable video pricing is missing from pricing catalog")
}

func TestOwnerVideoPricingOverrideIsDeepCopiedAndDiscoverable(t *testing.T) {
	loadTestPricing(t)

	mini := miniredis.RunT(t)
	manager := conf.InitOwnerConfigManagerWithOptions(repo.NewRedisClient(mini.Addr(), "", 0), false)
	oldManager := conf.OwnerConfigs
	conf.OwnerConfigs = manager
	t.Cleanup(func() { conf.OwnerConfigs = oldManager })

	const oid = uint(99151)
	ownerPricingCache.Delete(oid)
	modelListCache.Delete(oid)
	t.Cleanup(func() {
		ownerPricingCache.Delete(oid)
		modelListCache.Delete(oid)
	})

	raw := `{"VideoPricing":{"grok-imagine-video":{"InputImage":0.2,"Call":0.3,"Rates":2,"Resolutions":{"720p":0.4}},"owner-video":{"Rates":1,"Resolutions":{"360p":0.01}}}}`
	if err := manager.UpdateConfig(oid, "PRICING", raw); err != nil {
		t.Fatalf("seed owner pricing: %v", err)
	}

	effective := getEffectivePricing(oid)
	override := effective.VideoPricing["grok-imagine-video"]
	requireFloatEqual(t, "override InputImage", override.InputImage, 0.2)
	requireFloatEqual(t, "override Call", override.Call, 0.3)
	requireFloatEqual(t, "override Rates", override.Rates, 2)
	requireFloatEqual(t, "override 720p", override.Resolutions["720p"], 0.4)
	if _, ok := effective.VideoPricing["owner-video"]; !ok {
		t.Fatal("owner custom video model is missing from effective pricing")
	}
	if !epContainsModel(effective, "owner-video") {
		t.Fatal("owner custom video model is not discoverable")
	}

	override.Resolutions["720p"] = 9
	if got := getEffectivePricing(0).VideoPricing["grok-imagine-video"].Resolutions["720p"]; got != 0.07 {
		t.Fatalf("owner resolution mutation leaked into defaults: %v", got)
	}

	data, err := buildModelListJSON(&models.User{OID: oid})
	if err != nil {
		t.Fatalf("build owner model list: %v", err)
	}
	if !json.Valid(data) || !containsModelListItem(t, data, "owner-video") {
		t.Fatal("owner custom video model is missing from /v1/models payload")
	}
}

func TestOwnerVideoPricingRejectsUnknownFieldsAndMissingOutputRates(t *testing.T) {
	env := newHandlerTestEnv(t)
	rootKey := seedRootConfigActor(t, env, "root-video-pricing-validation")

	tests := []struct {
		name        string
		pricing     string
		wantMessage string
	}{
		{
			name:        "unknown resolution field",
			pricing:     `{"VideoPricing":{"owner-video":{"Rates":1,"Resolution":{"480p":0.05}}}}`,
			wantMessage: `unknown field \"Resolution\"`,
		},
		{
			name:        "empty resolutions",
			pricing:     `{"VideoPricing":{"owner-video":{"Rates":1,"Resolutions":{}}}}`,
			wantMessage: "Resolutions must contain at least one output price",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			payload, err := json.Marshal(map[string]string{"PRICING": test.pricing})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			recorder := performConfigRequest(t, env.p, http.MethodPost, rootKey, string(payload))
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), test.wantMessage) {
				t.Fatalf("response %q does not contain %q", recorder.Body.String(), test.wantMessage)
			}
		})
	}
}

func containsModelListItem(t *testing.T, data []byte, expected string) bool {
	t.Helper()
	var response modelListResponse
	if err := json.Unmarshal(data, &response); err != nil {
		t.Fatalf("decode model list: %v", err)
	}
	for _, item := range response.Data {
		if item.ID == expected {
			return true
		}
	}
	return false
}
