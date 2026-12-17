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

func TestGetModelFromUrlReturnsGeminiModelFromNativePath(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.6-flash:generateContent", nil)

	if got := getModelFromUrl(req); got != "gemini-3.6-flash" {
		t.Fatalf("getModelFromUrl(native Gemini path) = %q, want %q", got, "gemini-3.6-flash")
	}
}

func TestGetModelFromUrlReturnsVertexPublisherModelFromNativePath(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/projects/demo/locations/us-central1/publishers/google/models/gemini-2.5-flash:streamGenerateContent", nil)

	if got := getModelFromUrl(req); got != "gemini-2.5-flash" {
		t.Fatalf("getModelFromUrl(Vertex publisher path) = %q, want %q", got, "gemini-2.5-flash")
	}
}

func TestGetModelFromUrlDoesNotMutateRequestQuery(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", nil)

	if got := getModelFromUrl(req); got != "gemini-2.5-flash" {
		t.Fatalf("getModelFromUrl(native Gemini path) = %q, want %q", got, "gemini-2.5-flash")
	}
	if got := req.URL.RawQuery; got != "alt=sse" {
		t.Fatalf("request query mutated to %q, want %q", got, "alt=sse")
	}
}

func TestGetModelFromUrlPrefersGoogleModelPathOverQueryModel(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent?model=gpt-5", nil)

	if got := getModelFromUrl(req); got != "gemini-2.5-flash" {
		t.Fatalf("getModelFromUrl(native Gemini path with query model) = %q, want %q", got, "gemini-2.5-flash")
	}
}

func TestProcessBodyKeepsRawGeminiPathModelWithoutInjectingJSONModelField(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1beta/models/gemini-3.6-flash:generateContent",
		strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{}

	bodyBytes, xModel, yModel, stream, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-3.6-flash" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-3.6-flash")
	}
	if yModel != "gemini-3.6-flash" {
		t.Fatalf("yModel = %q, want %q", yModel, "gemini-3.6-flash")
	}
	if stream {
		t.Fatal("expected non-stream request")
	}
	if got := req.URL.Path; got != "/v1beta/models/gemini-3.6-flash:generateContent" {
		t.Fatalf("path = %q, want %q", got, "/v1beta/models/gemini-3.6-flash:generateContent")
	}
	if gjson.GetBytes(bodyBytes, "model").Exists() {
		t.Fatalf("expected raw Gemini request body to remain model-free, got %s", string(bodyBytes))
	}
}

func TestProcessBodyFallsBackToGeminiNativePathWhenJSONModelIsWhitespace(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1beta/models/gemini-3.6-flash:generateContent",
		strings.NewReader(`{"model":"   ","contents":[{"parts":[{"text":"hi"}]}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{}

	bodyBytes, xModel, yModel, _, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-3.6-flash" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-3.6-flash")
	}
	if yModel != "gemini-3.6-flash" {
		t.Fatalf("yModel = %q, want %q", yModel, "gemini-3.6-flash")
	}
	if got := req.URL.Path; got != "/v1beta/models/gemini-3.6-flash:generateContent" {
		t.Fatalf("path = %q, want %q", got, "/v1beta/models/gemini-3.6-flash:generateContent")
	}
	if model := gjson.GetBytes(bodyBytes, "model").String(); model == "gemini-3.6-flash" {
		t.Fatalf("expected whitespace model field to not be rewritten into Gemini body, got %q", model)
	}
}

func TestProcessBodyPrefersGeminiNativePathModelOverJSONModelWithoutRewritingPath(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1beta/models/gemini-3.6-flash:generateContent",
		strings.NewReader(`{"model":"gpt-5","contents":[{"parts":[{"text":"hi"}]}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{}

	bodyBytes, xModel, yModel, _, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-3.6-flash" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-3.6-flash")
	}
	if yModel != "gemini-3.6-flash" {
		t.Fatalf("yModel = %q, want %q", yModel, "gemini-3.6-flash")
	}
	if got := req.URL.Path; got != "/v1beta/models/gemini-3.6-flash:generateContent" {
		t.Fatalf("path = %q, want %q", got, "/v1beta/models/gemini-3.6-flash:generateContent")
	}
	if model := gjson.GetBytes(bodyBytes, "model").String(); model != "gpt-5" {
		t.Fatalf("expected JSON model field to remain untouched for raw Gemini path, got %q", model)
	}
}

func TestProcessBodyAppliesModelMappingToRawGeminiPathWithoutChangingBody(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1beta/models/gemini-pro-image:generateContent",
		strings.NewReader(`{"contents":[{"parts":[{"text":"hi"}]}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{
		ModelMapper: models.ModelMapper{
			"gemini-pro-image": "gemini-3.6-flash",
		},
	}

	bodyBytes, xModel, yModel, _, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-pro-image" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-pro-image")
	}
	if yModel != "gemini-3.6-flash" {
		t.Fatalf("yModel = %q, want %q", yModel, "gemini-3.6-flash")
	}
	if got := req.URL.Path; got != "/v1beta/models/gemini-3.6-flash:generateContent" {
		t.Fatalf("path = %q, want %q", got, "/v1beta/models/gemini-3.6-flash:generateContent")
	}
	if gjson.GetBytes(bodyBytes, "model").Exists() {
		t.Fatalf("expected raw Gemini request body to remain model-free, got %s", string(bodyBytes))
	}
}

func TestProcessBodyKeepsOpenAIChatCompletionsBodyFirstForGeminiModels(t *testing.T) {
	req := httptest.NewRequest(
		http.MethodPost,
		"/v1/chat/completions",
		strings.NewReader(`{"model":"gemini-3.6-flash","messages":[{"role":"user","content":"hi"}]}`),
	)
	req.Header.Set("Content-Type", "application/json")

	p := &ProxyHandler{}
	user := &models.User{
		ModelMapper: models.ModelMapper{
			"gemini-3.6-flash": "gemini-3.6-flash",
		},
	}

	bodyBytes, xModel, yModel, _, _, err := p.processBody(req, user, 1, &conf.OwnerConfig{})
	if err != nil {
		t.Fatalf("processBody returned error: %v", err)
	}
	if xModel != "gemini-3.6-flash" {
		t.Fatalf("xModel = %q, want %q", xModel, "gemini-3.6-flash")
	}
	if yModel != "gemini-3.6-flash" {
		t.Fatalf("yModel = %q, want %q", yModel, "gemini-3.6-flash")
	}
	if got := req.URL.Path; got != "/v1/chat/completions" {
		t.Fatalf("path = %q, want %q", got, "/v1/chat/completions")
	}
	if model := gjson.GetBytes(bodyBytes, "model").String(); model != "gemini-3.6-flash" {
		t.Fatalf("expected body model to remain unchanged, got %q", model)
	}
}
