package conf

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func withTrustedProxies(t *testing.T, raw string) {
	t.Helper()

	old := TrustedProxyNetworks
	TrustedProxyNetworks = ParseTrustedProxyNetworks(raw)
	t.Cleanup(func() {
		TrustedProxyNetworks = old
	})
}

func TestGetClientIPIgnoresForwardedHeadersFromUntrustedRemote(t *testing.T) {
	withTrustedProxies(t, "127.0.0.1/32,::1/128")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.25")
	req.Header.Set("True-Client-IP", "203.0.113.77")

	if got := GetClientIP(req); got != "10.0.0.2" {
		t.Fatalf("expected untrusted remote addr to win, got %q", got)
	}
}

func TestGetClientIPUsesTrustedProxyForwardedChain(t *testing.T) {
	withTrustedProxies(t, "10.0.0.0/8,127.0.0.1/32,::1/128")

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.1.1.1:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.10, 10.9.8.7")

	if got := GetClientIP(req); got != "203.0.113.10" {
		t.Fatalf("expected client ip from trusted X-Forwarded-For chain, got %q", got)
	}
}

func TestShouldApplyIPSignupLimitsSkipsTrustedProxyFallback(t *testing.T) {
	withTrustedProxies(t, "10.4.0.16/32,127.0.0.1/32,::1/128")

	if ShouldApplyIPSignupLimits("10.4.0.16") {
		t.Fatal("expected trusted proxy fallback IP to skip signup IP limits")
	}

	if !ShouldApplyIPSignupLimits("10.9.8.7") {
		t.Fatal("expected non-proxy private client IP to keep signup IP limits")
	}

	if !ShouldApplyIPSignupLimits("203.0.113.10") {
		t.Fatal("expected public client IP to keep signup IP limits")
	}
}
