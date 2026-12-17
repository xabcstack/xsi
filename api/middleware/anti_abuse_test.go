package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/repo"
)

func newAntiAbuseForTest(t *testing.T, config AntiAbuseConfig) *AntiAbuseMiddleware {
	t.Helper()

	mini := miniredis.RunT(t)
	redisClient := repo.NewRedisClient(mini.Addr(), "", 0)
	return NewAntiAbuseMiddleware(redisClient, config)
}

func withAntiAbuseTrustedProxies(t *testing.T, raw string) {
	t.Helper()

	old := conf.TrustedProxyNetworks
	conf.TrustedProxyNetworks = conf.ParseTrustedProxyNetworks(raw)
	t.Cleanup(func() {
		conf.TrustedProxyNetworks = old
	})
}

func TestProtectSignupIgnoresSpoofedForwardedHeadersFromUntrustedRemote(t *testing.T) {
	withAntiAbuseTrustedProxies(t, "127.0.0.1/32,::1/128")

	m := newAntiAbuseForTest(t, AntiAbuseConfig{
		MaxRequestsPerMinute:    3,
		MaxRequestsPerHour:      20,
		MaxRequestsPerDay:       50,
		MaxEmailsPerIPPerDay:    5,
		GlobalDailyQuota:        1000,
		ProgressiveDelayEnabled: false,
		BlockDuration:           time.Hour,
	})

	handler := m.ProtectSignup(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	for i := 1; i <= 4; i++ {
		req := httptest.NewRequest(http.MethodPost, "/x-sign", nil)
		req.RemoteAddr = "10.0.0.2:1234"
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i))

		rec := httptest.NewRecorder()
		handler(rec, req)

		if i <= 3 && rec.Code != http.StatusNoContent {
			t.Fatalf("request %d should pass, got status %d", i, rec.Code)
		}
		if i == 4 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("request %d should be rate limited, got status %d", i, rec.Code)
		}
	}
}

func TestProtectSignupSkipsRateLimitForTrustedProxyFallbackIP(t *testing.T) {
	withAntiAbuseTrustedProxies(t, "10.0.0.0/8,127.0.0.1/32,::1/128")

	m := newAntiAbuseForTest(t, AntiAbuseConfig{
		MaxRequestsPerMinute:    1,
		MaxRequestsPerHour:      1,
		MaxRequestsPerDay:       1,
		MaxEmailsPerIPPerDay:    1,
		GlobalDailyQuota:        1000,
		ProgressiveDelayEnabled: false,
		BlockDuration:           time.Hour,
	})

	handler := m.ProtectSignup(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/x-sign", nil)
		req.RemoteAddr = "10.0.0.2:1234"

		rec := httptest.NewRecorder()
		handler(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("request %d should pass when IP is only a trusted proxy fallback, got status %d", i, rec.Code)
		}
	}
}

func TestCheckEmailRegistrationSkipsTrustedProxyFallbackIP(t *testing.T) {
	withAntiAbuseTrustedProxies(t, "10.0.0.0/8,127.0.0.1/32,::1/128")

	m := newAntiAbuseForTest(t, AntiAbuseConfig{
		MaxRequestsPerMinute:    10,
		MaxRequestsPerHour:      50,
		MaxRequestsPerDay:       100,
		MaxEmailsPerIPPerDay:    1,
		GlobalDailyQuota:        1000,
		ProgressiveDelayEnabled: false,
		BlockDuration:           time.Hour,
	})

	for i := 1; i <= 3; i++ {
		allowed, reason := m.CheckEmailRegistration("10.0.0.2", fmt.Sprintf("user%d@example.com", i))
		if !allowed {
			t.Fatalf("email %d should pass when IP is only a trusted proxy fallback, got reason %q", i, reason)
		}
	}
}

func TestCheckEmailRegistrationEscalatesToBlockAfterRepeatedOverLimitAttempts(t *testing.T) {
	m := newAntiAbuseForTest(t, AntiAbuseConfig{
		MaxRequestsPerMinute:    10,
		MaxRequestsPerHour:      50,
		MaxRequestsPerDay:       100,
		MaxEmailsPerIPPerDay:    5,
		GlobalDailyQuota:        1000,
		ProgressiveDelayEnabled: false,
		BlockDuration:           time.Hour,
	})

	ip := "198.51.100.66"

	for i := 1; i <= 5; i++ {
		allowed, reason := m.CheckEmailRegistration(ip, fmt.Sprintf("user%d@example.com", i))
		if !allowed {
			t.Fatalf("email %d should pass, got reason %q", i, reason)
		}
	}

	for i := 6; i <= 8; i++ {
		allowed, reason := m.CheckEmailRegistration(ip, fmt.Sprintf("user%d@example.com", i))
		if allowed {
			t.Fatalf("email %d should be rejected", i)
		}
		if strings.Contains(reason, "IP blocked") {
			t.Fatalf("email %d should not trigger a hard block yet, got %q", i, reason)
		}
	}

	allowed, reason := m.CheckEmailRegistration(ip, "user9@example.com")
	if allowed {
		t.Fatalf("email 9 should be rejected")
	}
	if !strings.Contains(reason, "IP blocked due to suspicious activity") {
		t.Fatalf("expected hard block reason on email 9, got %q", reason)
	}

	blocked, _ := m.checkBlocked(ip)
	if !blocked {
		t.Fatalf("expected IP %s to remain blocked after suspicious escalation", ip)
	}
}
