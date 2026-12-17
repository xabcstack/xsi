package handler

import (
	"bytes"
	"io"
	"net/http/httptest"
	"testing"

	"xsi/models"
	"xsi/pkg"
	"xsi/pkg/gjson"
)

func TestRewriteAzureOpenAIResponsesPathPreservesSuffix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path string
		want string
	}{
		{path: "/v1/responses", want: "/openai/v1/responses"},
		{path: "/v1/responses/compact", want: "/openai/v1/responses/compact"},
		{path: "/responses/compact/detail", want: "/openai/v1/responses/compact/detail"},
	}

	for _, tt := range tests {
		if got := rewriteAzureOpenAIPath(tt.path); got != tt.want {
			t.Fatalf("rewriteAzureOpenAIPath(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestRewriteAzureOpenAIPathUsesCurrentV1Base(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path string
		want string
	}{
		{path: "/v1/chat/completions", want: "/openai/v1/chat/completions"},
		{path: "/chat/completions", want: "/openai/v1/chat/completions"},
		{path: "/v1/models/model-1", want: "/openai/v1/models/model-1"},
		{path: "/responses/compact", want: "/openai/v1/responses/compact"},
		{path: "/responses-compact", want: "/openai/v1/responses-compact"},
	}

	for _, tt := range tests {
		if got := rewriteAzureOpenAIPath(tt.path); got != tt.want {
			t.Fatalf("rewriteAzureOpenAIPath(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestIsCompactResponsesPathMatchesCompactSubpaths(t *testing.T) {
	t.Parallel()

	if !isCompactResponsesPath("/v1/responses/compact/detail") {
		t.Fatal("expected compact subpath to be detected")
	}
	if !isCompactResponsesPath("/openai/v1/responses/compact") {
		t.Fatal("expected provider-prefixed compact path to be detected")
	}
	if !isCompactResponsesPath("/gateway/openai/v1/responses/compact/detail") {
		t.Fatal("expected provider-prefixed compact subpath to be detected")
	}
	if isCompactResponsesPath("/responses-compact") {
		t.Fatal("did not expect lookalike path to be detected as compact")
	}
	if isCompactResponsesPath("/openai/v1/responses-compact") {
		t.Fatal("did not expect provider-prefixed lookalike path to be detected as compact")
	}
}

func TestClassifyResponsesRoute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		path             string
		kind             responsesRouteKind
		suffix           string
		providerPrefixed bool
	}{
		{path: "/v1/responses", kind: responsesRouteCreate},
		{path: "/responses", kind: responsesRouteCreate},
		{path: "/v1/responses/compact", kind: responsesRouteCompact, suffix: "/compact"},
		{path: "/responses/compact/detail", kind: responsesRouteCompact, suffix: "/compact/detail"},
		{path: "/v1/responses/foo", kind: responsesRouteOtherSubpath, suffix: "/foo"},
		{path: "/openai/v1/responses/compact", kind: responsesRouteCompact, suffix: "/compact", providerPrefixed: true},
		{path: "/openai/v1/responses/foo", kind: responsesRouteNone},
		{path: "/responses-compact", kind: responsesRouteNone},
		{path: "/openai/v1/responses-compact", kind: responsesRouteNone},
	}

	for _, tt := range tests {
		got := classifyResponsesRoute(tt.path)
		if got.kind != tt.kind || got.suffix != tt.suffix || got.providerPrefixed != tt.providerPrefixed {
			t.Fatalf("classifyResponsesRoute(%q) = {kind:%v suffix:%q providerPrefixed:%v}, want {kind:%v suffix:%q providerPrefixed:%v}",
				tt.path, got.kind, got.suffix, got.providerPrefixed, tt.kind, tt.suffix, tt.providerPrefixed)
		}
	}
}

func TestNormalizeCompactResponsesAcceptPreservesRequestBody(t *testing.T) {
	t.Parallel()

	body := []byte(`{"model":"gpt-5.6-sol","input":[]}`)
	req := httptest.NewRequest("POST", "https://api.openai.com/v1/responses/compact", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	normalizeCompactResponsesAccept(req, "")

	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Fatalf("expected JSON accept header, got %q", got)
	}
	got, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("compact normalization changed request body: got %s want %s", got, body)
	}
}

func TestNormalizeCompactResponsesAcceptUsesOriginalPath(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest("POST", "https://provider.example.com/models/chat/completions", nil)
	req.Header.Set("Accept", "text/event-stream")

	normalizeCompactResponsesAccept(req, "/v1/responses/compact")

	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Fatalf("expected JSON accept header, got %q", got)
	}
}

func TestNormalizeCompactResponsesAcceptIgnoresNonCompactRequest(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest("POST", "https://api.openai.com/v1/responses", nil)
	req.Header.Set("Accept", "text/event-stream")

	normalizeCompactResponsesAccept(req, "/v1/responses")

	if got := req.Header.Get("Accept"); got != "text/event-stream" {
		t.Fatalf("expected accept header to remain unchanged, got %q", got)
	}
}

func TestAzureConfigApplyPreservesResponsesCompactSuffix(t *testing.T) {
	t.Parallel()

	cfg := &AzureConfig{isOpenAI: true}
	key := &models.Key{
		Provider:  "https://demo.openai.azure.com",
		SecretKey: "azure-key",
	}
	body := []byte(`{"model":"gpt-5"}`)
	req := httptest.NewRequest("POST", "https://gateway.example.com/v1/responses/compact?trace=1", bytes.NewReader(body))

	if err := cfg.Apply(req, key); err != nil {
		t.Fatalf("AzureConfig.Apply() error = %v", err)
	}

	if got := req.URL.Path; got != "/openai/v1/responses/compact" {
		t.Fatalf("AzureConfig.Apply() path = %q", got)
	}
	if got := req.URL.Query().Get("api-version"); got != "" {
		t.Fatalf("AzureConfig.Apply() api-version = %q, want empty default for Azure v1", got)
	}
	if got := req.URL.Query().Get("trace"); got != "1" {
		t.Fatalf("AzureConfig.Apply() trace = %q", got)
	}
}

func TestAzureConfigApplyUsesAzureOpenAIV1PathAndDeploymentModel(t *testing.T) {
	t.Parallel()

	cfg := &AzureConfig{
		isOpenAI: true,
		modelMapper: func() *pkg.ModelMapper {
			mapper := pkg.NewModelMapper(map[string]string{"gpt-5": "gpt-5-prod"})
			return mapper
		}(),
	}
	key := &models.Key{
		Provider:  "https://demo.openai.azure.com",
		SecretKey: "azure-key",
	}
	body := []byte(`{"model":"gpt-5","input":"hello"}`)
	req := httptest.NewRequest("POST", "https://gateway.example.com/v1/chat/completions?trace=1", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	if err := cfg.Apply(req, key); err != nil {
		t.Fatalf("AzureConfig.Apply() error = %v", err)
	}

	if got := req.URL.Path; got != "/openai/v1/chat/completions" {
		t.Fatalf("AzureConfig.Apply() path = %q", got)
	}
	if got := req.URL.Query().Get("api-version"); got != "" {
		t.Fatalf("AzureConfig.Apply() api-version = %q, want empty default for Azure v1", got)
	}
	if got := req.URL.Query().Get("trace"); got != "1" {
		t.Fatalf("AzureConfig.Apply() trace = %q", got)
	}
	rewrittenBody, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("ReadAll(req.Body) error = %v", err)
	}
	if got := gjson.GetBytes(rewrittenBody, "model").String(); got != "gpt-5-prod" {
		t.Fatalf("AzureConfig.Apply() model = %q", got)
	}
}

func TestAzureConfigApplyRealtimeUsesModelQueryForAzureV1(t *testing.T) {
	t.Parallel()

	cfg := &AzureConfig{
		isOpenAI: true,
		modelMapper: func() *pkg.ModelMapper {
			mapper := pkg.NewModelMapper(map[string]string{"gpt-4o-realtime-preview": "rt-deployment"})
			return mapper
		}(),
	}
	key := &models.Key{
		Provider:  "https://demo.openai.azure.com",
		SecretKey: "azure-key",
	}
	body := []byte(`{"model":"gpt-4o-realtime-preview"}`)
	req := httptest.NewRequest("GET", "https://gateway.example.com/v1/realtime?trace=1", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	if err := cfg.Apply(req, key); err != nil {
		t.Fatalf("AzureConfig.Apply() error = %v", err)
	}

	if got := req.URL.Path; got != "/openai/v1/realtime" {
		t.Fatalf("AzureConfig.Apply() path = %q", got)
	}
	if got := req.URL.Query().Get("model"); got != "rt-deployment" {
		t.Fatalf("AzureConfig.Apply() model = %q", got)
	}
	if got := req.URL.Query().Get("deployment"); got != "" {
		t.Fatalf("AzureConfig.Apply() deployment = %q, want empty for Azure v1 GA", got)
	}
}

func TestAzureConfigApplyRealtimeClientSecretsRewritesSessionModelForAzureV1(t *testing.T) {
	t.Parallel()

	cfg := &AzureConfig{
		isOpenAI: true,
		modelMapper: func() *pkg.ModelMapper {
			mapper := pkg.NewModelMapper(map[string]string{"gpt-realtime": "rt-deployment"})
			return mapper
		}(),
	}
	key := &models.Key{
		Provider:  "https://demo.openai.azure.com",
		SecretKey: "azure-key",
	}
	body := []byte(`{"session":{"type":"realtime","model":"gpt-realtime","instructions":"hi"}}`)
	req := httptest.NewRequest("POST", "https://gateway.example.com/v1/realtime/client_secrets?trace=1&model=should-drop", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	if err := cfg.Apply(req, key); err != nil {
		t.Fatalf("AzureConfig.Apply() error = %v", err)
	}

	if got := req.URL.Path; got != "/openai/v1/realtime/client_secrets" {
		t.Fatalf("AzureConfig.Apply() path = %q", got)
	}
	rewrittenBody, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("ReadAll(req.Body) error = %v", err)
	}
	if got := gjson.GetBytes(rewrittenBody, "session.model").String(); got != "rt-deployment" {
		t.Fatalf("AzureConfig.Apply() session.model = %q", got)
	}
	if got := req.URL.Query().Get("model"); got != "" {
		t.Fatalf("AzureConfig.Apply() model query = %q, want empty for client_secrets", got)
	}
	if got := req.URL.Query().Get("deployment"); got != "" {
		t.Fatalf("AzureConfig.Apply() deployment query = %q, want empty for Azure v1 GA", got)
	}
}
