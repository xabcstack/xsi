package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
)

func TestGetModelFromUrlReturnsEmptyForUnknownNonModelPath(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/users", nil)

	if got := getModelFromUrl(req); got != "" {
		t.Fatalf("getModelFromUrl(/users) = %q, want empty", got)
	}
}

func TestGetModelFromUrlReturnsEmptyForLegacyGeminiCliInternalPath(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1internal:generateContent", nil)

	if got := getModelFromUrl(req); got != "" {
		t.Fatalf("getModelFromUrl(/v1internal:generateContent) = %q, want empty", got)
	}
}

func TestCliSuffixedModelsAreNotImplicitlyAllowed(t *testing.T) {
	if modelExists("gemini-cli") {
		t.Fatal("gemini-cli should not be treated as an implicit model")
	}
	if modelExistsFor(0, "gemini-cli") {
		t.Fatal("gemini-cli should not be treated as an implicit owner model")
	}
}

func TestProcessBodyMapsLegacyGeminiCliModelLikeNormalModel(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"gemini-cli","messages":[{"role":"user","content":"hi"}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{
		ModelMapper: models.ModelMapper{
			"gemini-cli": "gpt-5.4",
		},
	}

	bodyBytes, xModel, yModel, _, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-cli" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-cli")
	}
	if yModel != "gpt-5.4" {
		t.Fatalf("yModel = %q, want %q", yModel, "gpt-5.4")
	}
	if model := gjson.GetBytes(bodyBytes, "model").String(); model != "gpt-5.4" {
		t.Fatalf("body model = %q, want %q", model, "gpt-5.4")
	}
}

func TestResolveTrackedBillingModelFallsBackToXAPIWhenNoModelInfo(t *testing.T) {
	if got := resolveTrackedBillingModel(0, "", "", ""); got != "XAPI" {
		t.Fatalf("resolveTrackedBillingModel(empty) = %q, want %q", got, "XAPI")
	}
}

func TestModelAclWithConfigSkipsModelChecksWhenNoModelResolved(t *testing.T) {
	user := &models.User{
		ID:          1,
		OID:         1,
		AllowModels: models.AllowSet{"gpt-5.4": struct{}{}},
	}

	authorized, status, limitModel, err := modelAclWithConfig(user, "", "", &ProxyHandler{}, nil, nil)
	if !authorized {
		t.Fatalf("expected empty-model request to bypass model ACL, got status=%d err=%v", status, err)
	}
	if status != http.StatusOK {
		t.Fatalf("expected status 200, got %d", status)
	}
	if limitModel != "" {
		t.Fatalf("expected empty limitModel, got %q", limitModel)
	}
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}
