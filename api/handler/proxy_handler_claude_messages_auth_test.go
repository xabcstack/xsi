package handler

import (
	"net/http/httptest"
	"testing"
)

func TestNormalizeAuthHeadersKeepsOnlyXAPIKey(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/messages", nil)
	req.Header.Set("Authorization", "Bearer client-token")
	req.Header.Set("x-api-key", "client-token")

	normalizeAuthHeaders(req, "proxy-token")

	if got := req.Header.Get("x-api-key"); got != "proxy-token" {
		t.Fatalf("x-api-key = %q, want %q", got, "proxy-token")
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("authorization should be removed, got %q", got)
	}
}

func TestNormalizeAuthHeadersSupportsMappedPaths(t *testing.T) {
	req := httptest.NewRequest("POST", "/apps/anthropic/v1/messages", nil)
	req.Header.Set("Authorization", "Bearer client-token")

	normalizeAuthHeaders(req, "proxy-token")

	if got := req.Header.Get("x-api-key"); got != "proxy-token" {
		t.Fatalf("x-api-key = %q, want %q", got, "proxy-token")
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("authorization should be removed, got %q", got)
	}
}

func TestNormalizeAuthHeadersSkipsCountTokens(t *testing.T) {
	req := httptest.NewRequest("POST", "/v1/messages/count_tokens", nil)
	req.Header.Set("Authorization", "Bearer client-token")
	req.Header.Set("x-api-key", "client-token")

	normalizeAuthHeaders(req, "proxy-token")

	if got := req.Header.Get("Authorization"); got != "Bearer client-token" {
		t.Fatalf("authorization = %q, want original value", got)
	}
	if got := req.Header.Get("x-api-key"); got != "client-token" {
		t.Fatalf("x-api-key = %q, want original value", got)
	}
}
