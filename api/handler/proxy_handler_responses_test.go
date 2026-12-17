package handler

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"

	"github.com/klauspost/compress/zstd"
)

type partialWriteErrorResponseWriter struct {
	header      http.Header
	statusCodes []int
	body        bytes.Buffer
}

func (w *partialWriteErrorResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *partialWriteErrorResponseWriter) WriteHeader(statusCode int) {
	w.statusCodes = append(w.statusCodes, statusCode)
}

func (w *partialWriteErrorResponseWriter) Write(b []byte) (int, error) {
	if len(w.statusCodes) == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if len(b) == 0 {
		return 0, io.ErrClosedPipe
	}

	_, _ = w.body.Write(b[:1])
	return 1, io.ErrClosedPipe
}

func TestMappedPathForProviderPreservesResponsesSuffix(t *testing.T) {
	t.Parallel()

	got, ok := mappedPathForProvider(10, "/v1/responses/compact")
	if !ok {
		t.Fatal("expected responses subpath to map")
	}

	want := conf.PathMappers[10]["/v1/responses"] + "/compact"
	if got != want {
		t.Fatalf("mapped path mismatch: got %q want %q", got, want)
	}
}

func TestMappedPathForProviderPreservesCompatResponsesSuffix(t *testing.T) {
	t.Parallel()

	got, ok := mappedPathForProvider(16, "/responses/compact")
	if !ok {
		t.Fatal("expected compat responses subpath to map")
	}

	want := conf.PathMappers[16]["/responses"] + "/compact"
	if got != want {
		t.Fatalf("mapped path mismatch: got %q want %q", got, want)
	}
}

func TestMappedPathForProviderIgnoresLookalikeResponsesPath(t *testing.T) {
	t.Parallel()

	if got, ok := mappedPathForProvider(0, "/responses-compact"); ok {
		t.Fatalf("unexpected mapping for lookalike path: %q", got)
	}
}

func TestMappedPathForProviderUsesOfficialGeminiOpenAIChatEndpoint(t *testing.T) {
	t.Parallel()

	got, ok := mappedPathForProvider(3, "/v1/chat/completions")
	if !ok {
		t.Fatal("expected Gemini chat completions path to map")
	}

	want := "/v1beta/openai/chat/completions"
	if got != want {
		t.Fatalf("mapped Gemini chat path mismatch: got %q want %q", got, want)
	}
}

func TestMappedPathForProviderUsesOfficialGeminiOpenAIEmbeddingsEndpoint(t *testing.T) {
	t.Parallel()

	got, ok := mappedPathForProvider(3, "/v1/embeddings")
	if !ok {
		t.Fatal("expected Gemini embeddings path to map")
	}

	want := "/v1beta/openai/embeddings"
	if got != want {
		t.Fatalf("mapped Gemini embeddings path mismatch: got %q want %q", got, want)
	}
}

func TestCommandCodePathMapper(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "openai path", in: "/v1/chat/completions", want: "/provider/v1/chat/completions"},
		{name: "openai path without version", in: "/chat/completions", want: "/provider/v1/chat/completions"},
		{name: "anthropic path", in: "/v1/messages", want: "/provider/v1/messages"},
		{name: "anthropic path without version", in: "/messages", want: "/provider/v1/messages"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := mappedPathForProvider(commandCodePathMapperID, tt.in)
			if !ok {
				t.Fatalf("expected Command Code path %q to map", tt.in)
			}
			if got != tt.want {
				t.Fatalf("mapped Command Code path = %q, want %q", got, tt.want)
			}
		})
	}

	if _, ok := mappedPathForProvider(commandCodePathMapperID, "/v1/models"); ok {
		t.Fatal("/v1/models must not be handled by the Command Code mapper")
	}
}

func TestNewDecodedBodyReaderSupportsZstd(t *testing.T) {
	t.Parallel()

	original := []byte(`{"ok":true}`)
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatalf("create encoder: %v", err)
	}
	if _, err := encoder.Write(original); err != nil {
		t.Fatalf("compress payload: %v", err)
	}
	encoder.Close()

	reader, decoded, err := newDecodedBodyReader(bytes.NewReader(compressed.Bytes()), "zstd")
	if err != nil {
		t.Fatalf("create decoder: %v", err)
	}
	if !decoded {
		t.Fatal("expected zstd payload to be decoded")
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read decoded payload: %v", err)
	}

	if !bytes.Equal(body, original) {
		t.Fatalf("decoded payload mismatch: got %q want %q", body, original)
	}
}

func TestDashboardLogsRequireManagerAccess(t *testing.T) {
	oldUserAPIBalance := conf.UserApiBalance
	conf.UserApiBalance = 100
	t.Cleanup(func() {
		conf.UserApiBalance = oldUserAPIBalance
	})

	user := &models.User{
		ID:        2,
		OID:       2,
		DNA:       ".2.",
		Role:      1,
		TPD:       conf.TPDThreshold + 1,
		UserLimit: 10,
		UserN:     0,
		CreditBalance: models.CreditBalance{{
			Amount:    10,
			Balance:   10,
			Reference: "seed",
			ExpiresAt: time.Now().AddDate(0, 1, 0),
		}},
	}

	req := httptest.NewRequest(http.MethodGet, "/dashboard/logs", nil)
	rec := httptest.NewRecorder()

	(&ProxyHandler{}).handleProxyResponse(
		rec,
		req,
		"",
		"",
		user,
		1,
		time.Now(),
		nil,
	)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Management access") {
		t.Fatalf("expected management access denial, got %s", rec.Body.String())
	}
}

func TestHandleProxyResponseModelsWriteErrorDoesNotRewriteHeader(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/models", nil)
	rec := &partialWriteErrorResponseWriter{}

	var logBuffer bytes.Buffer
	logWriter := log.Writer()
	log.SetOutput(&logBuffer)
	t.Cleanup(func() {
		log.SetOutput(logWriter)
	})

	(&ProxyHandler{}).handleProxyResponse(
		rec,
		req,
		"",
		"",
		nil,
		1,
		time.Now(),
		nil,
	)

	if len(rec.statusCodes) != 1 {
		t.Fatalf("expected exactly one WriteHeader call, got %d (%v)", len(rec.statusCodes), rec.statusCodes)
	}
	if rec.statusCodes[0] != http.StatusOK {
		t.Fatalf("expected initial status 200, got %d", rec.statusCodes[0])
	}
	if !strings.Contains(logBuffer.String(), "Failed to write JSON response") {
		t.Fatalf("expected write failure to be logged, got %q", logBuffer.String())
	}
}
