package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"strings"
	"testing"

	"xsi/models"
)

var sensitiveForwardingHeadersForTest = []string{
	"Forwarded",
	"Forwarded-For",
	"Forwarded-Port",
	"X-Forwarded",
	"X-Forwarded-By",
	"X-Forwarded-For",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"X-Forwarded-Port",
	"X-Forwarded-Server",
	"X-Original-Forwarded-For",
	"X-Original-Forwarded-Host",
	"X-Real-IP",
	"X-Client-IP",
	"X-Cluster-Client-IP",
	"X-Originating-IP",
	"X-Remote-IP",
	"X-Remote-Addr",
	"True-Client-IP",
	"CF-Connecting-IP",
	"CF-IPCountry",
	"CF-Ray",
	"Fastly-Client-IP",
	"X-AppEngine-User-IP",
}

func addSensitiveForwardingHeaders(h http.Header) {
	for _, header := range sensitiveForwardingHeadersForTest {
		h.Set(header, "198.51.100.25")
	}
}

func assertHeadersAbsent(t *testing.T, h http.Header, names ...string) {
	t.Helper()

	for _, want := range names {
		for actual, values := range h {
			if strings.EqualFold(actual, want) {
				t.Fatalf("%s leaked as %q", actual, values)
			}
		}
	}
}

func TestApplyForwardedStrategyStripsForwardingHeaders(t *testing.T) {
	in := httptest.NewRequest(http.MethodPost, "http://api-xai.ainaibahub.com/v1/chat/completions", nil)
	in.RemoteAddr = "203.0.113.10:4321"

	out := in.Clone(context.Background())
	out.Header = make(http.Header)
	addSensitiveForwardingHeaders(out.Header)
	out.Header["x-FoRwArDeD-cUsToM"] = []string{"198.51.100.26"}
	out.Header.Set("X-Request-ID", "request-123")
	out.Header.Set("session_id", "sess_http_123")

	applyForwardedStrategy(&httputil.ProxyRequest{
		In:  in,
		Out: out,
	})

	assertHeadersAbsent(t, out.Header, sensitiveForwardingHeadersForTest...)
	assertHeadersAbsent(t, out.Header, "x-FoRwArDeD-cUsToM")
	if got := out.Header.Get("X-Request-ID"); got != "request-123" {
		t.Fatalf("X-Request-ID = %q", got)
	}
	if got := out.Header.Get("session_id"); got != "sess_http_123" {
		t.Fatalf("session_id = %q", got)
	}
}

func TestWSSessionBuildDialHeadersStripsForwardingHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	addSensitiveForwardingHeaders(req.Header)
	req.Header["x-OrIgInAl-FoRwArDeD-cUsToM"] = []string{"198.51.100.27"}
	req.Header.Set("session_id", "sess_ws_123")
	req.Header.Set("X-Request-ID", "request-ws-123")

	session := &wsSession{r: req}
	headers := session.buildDialHeaders(&models.Key{SecretKey: "key"}, "example.com")

	assertHeadersAbsent(t, headers, sensitiveForwardingHeadersForTest...)
	assertHeadersAbsent(t, headers, "x-OrIgInAl-FoRwArDeD-cUsToM")
	if got := headers.Get("session_id"); got != "sess_ws_123" {
		t.Fatalf("buildDialHeaders() session_id = %q", got)
	}
	if got := headers.Get("X-Request-ID"); got != "request-ws-123" {
		t.Fatalf("buildDialHeaders() X-Request-ID = %q", got)
	}
}
