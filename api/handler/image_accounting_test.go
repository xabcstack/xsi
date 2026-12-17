package handler

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xsi/models"
)

func TestDetachResponseWriterTransfersBufferWithoutCopy(t *testing.T) {
	rw := newResponseWriter(httptest.NewRecorder(), true, nil)
	oldBody := rw.body
	_, _ = oldBody.WriteString("usage payload")

	detached := detachResponseWriter(rw)
	defer releaseResponseWriter(rw)
	defer releaseResponseWriter(detached)

	if detached.body != oldBody {
		t.Fatal("detaching copied or replaced the captured response buffer")
	}
	if rw.body == oldBody {
		t.Fatal("pooled response writer retained ownership of detached buffer")
	}
	if got := detached.body.String(); got != "usage payload" {
		t.Fatalf("detached body = %q", got)
	}
}

func TestVideoGenerationRetryRemainsDisabled(t *testing.T) {
	for _, requestPath := range []string{"/v1/videos/generations", "/videos/generations", "/v1/videos/generations/"} {
		for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
			for _, idempotencyKey := range []string{"", "video-operation-123"} {
				data := &ContextData{OriginalPath: requestPath}
				req := httptest.NewRequest(http.MethodPost, requestPath, nil)
				if idempotencyKey != "" {
					req.Header.Set("Idempotency-Key", idempotencyKey)
				}
				req = req.WithContext(context.WithValue(req.Context(), contextDataKey, data))
				resp := &http.Response{StatusCode: status, Request: req}
				if shouldRetry(resp) {
					t.Fatalf("non-idempotent video request %q with status %d and idempotency key %q was eligible for replay", requestPath, status, idempotencyKey)
				}
			}
		}
	}
}

func TestParseDirectImageResponseUsageIgnoresLargeImagePayload(t *testing.T) {
	image := strings.Repeat("A", 2*1024*1024)
	body := []byte(`{"model":"gpt-image-2","data":[{"b64_json":"` + image + `"}],"usage":{"input_tokens":13,"output_tokens":196,"input_tokens_details":{"text_tokens":13},"output_tokens_details":{"image_tokens":196}}}`)
	rw := &responseWriter{header: make(http.Header)}
	usage := &Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	exact, err := parseDirectImageResponseUsage(rw, body, usage)
	if err != nil {
		t.Fatal(err)
	}
	if !exact {
		t.Fatal("usage-only image response was not recognized")
	}
	if usage.ResponseModel != "gpt-image-2" || usage.Prompt != 13 || usage.Completion != 196 {
		t.Fatalf("parsed usage = model:%q prompt:%v completion:%v", usage.ResponseModel, usage.Prompt, usage.Completion)
	}
}

func TestParseDirectImageResponseUsageRejectsEmptyUsage(t *testing.T) {
	rw := &responseWriter{header: make(http.Header)}
	usage := &Usage{
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	exact, err := parseDirectImageResponseUsage(rw, []byte(`{"data":[{"b64_json":"Zm9v"}],"usage":{}}`), usage)
	if err != nil {
		t.Fatal(err)
	}
	if exact {
		t.Fatal("empty image usage was accepted as exact accounting")
	}
	if usage.ImageN != 1 {
		t.Fatalf("returned image count = %v, want 1", usage.ImageN)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"gpt-image-2","prompt":"draw","quality":"low","size":"1024x1024","n":2}`))
	req.Header.Set("Content-Type", "application/json")
	usage.YModel = "gpt-image-2"
	if !applyDirectImageAPIUsageFallback(req, []byte(`{"model":"gpt-image-2","prompt":"draw","quality":"low","size":"1024x1024","n":2}`), usage) {
		t.Fatal("request fallback did not apply after unusable response usage")
	}
	if usage.ImageN != 1 || usage.Completion != estimateGPTImage2OutputTokens("low", "1024x1024") {
		t.Fatalf("fallback billed request n instead of returned data: ImageN=%v Completion=%v", usage.ImageN, usage.Completion)
	}
}

func TestCalculateUsageChargeUsesNormalPricingForBillableFailure(t *testing.T) {
	pricing := &EffectivePricing{
		ChatPricing: map[string]ChatModel{
			"test-model": {InputText: 2, OutputText: 10, Call: 0.01, Rates: 1},
		},
	}
	usage := &Usage{
		XModel:            "test-model",
		YModel:            "test-model",
		Prompt:            100,
		Completion:        10,
		StatusCode:        http.StatusBadGateway,
		BillableUsage:     true,
		User:              &models.User{Rates: 1, Factor: 1},
		PromptDetails:     map[string]float64{},
		CompletionDetails: map[string]float64{},
		CachedDetails:     map[string]float64{},
	}

	credit, rates, call := calculateUsageCharge(usage, "test-model", pricing)
	want := 0.01 + (100*2+10*10)/1_000_000.0
	if math.Abs(credit-want) > 1e-12 || rates != 1 || call != 0.01 {
		t.Fatalf("billable failure charge = credit:%g rates:%g call:%g, want %g/1/0.01", credit, rates, call, want)
	}
	if usage.StatusCode != http.StatusBadGateway {
		t.Fatalf("billing changed failure status to %d", usage.StatusCode)
	}
	usage.BillableUsage = false
	credit, _, _ = calculateUsageCharge(usage, "test-model", pricing)
	if credit != 0.24 {
		t.Fatalf("ordinary non-200 fallback charge = %g, want historical 0.24", credit)
	}
}
