package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"xsi/models"
)

func TestResourcesAclDoesNotMutateGlobalResources(t *testing.T) {
	resources := map[string]struct{}{
		"/v1/chat": {},
	}

	allowed := resourcesAcl(resources, "/v1/chat/completions", &ProxyHandler{}, 0)
	if !allowed {
		t.Fatalf("expected resource to be allowed by prefix match")
	}

	if _, exists := resources["/v1/chat/completions"]; exists {
		t.Fatalf("expected global resources map to remain unchanged")
	}
}

func TestStandaloneSearchRequiresExplicitResourcePermission(t *testing.T) {
	responsesOnly := models.AllowSet{"/responses": struct{}{}}
	if resourcesAcl(responsesOnly, "/alpha/search", nil, 0) {
		t.Fatal("/responses permission must not implicitly grant /alpha/search")
	}

	tests := []struct {
		path       string
		permission string
	}{
		{path: "/alpha/search", permission: "/alpha/search"},
		{path: "/v1/alpha/search", permission: "/v1/alpha/search"},
		{path: "/api/codex/alpha/search", permission: "/api/codex/alpha/search"},
		{path: "/api/codex/v1/alpha/search", permission: "/api/codex/v1/alpha/search"},
		{path: "/backend-api/codex/alpha/search", permission: "/backend-api/codex/alpha/search"},
		{path: "/backend-api/codex/v1/alpha/search", permission: "/backend-api/codex/v1/alpha/search"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			resources := models.AllowSet{tt.permission: struct{}{}}
			if !resourcesAcl(resources, tt.path, nil, 0) {
				t.Fatalf("explicit permission %q did not grant %q", tt.permission, tt.path)
			}
			if !shouldEnforceResourcesAcl(tt.path, http.MethodPost, false) {
				t.Fatalf("POST %q must enforce resources ACL", tt.path)
			}
		})
	}
}

func TestShouldEnforceResourcesAclBypassesReadOnlyDiscovery(t *testing.T) {
	tests := []struct {
		name        string
		path        string
		method      string
		isWebSocket bool
		want        bool
	}{
		{
			name:   "dashboard get",
			path:   "/dashboard/status",
			method: http.MethodGet,
			want:   false,
		},
		{
			name:   "models get",
			path:   "/models",
			method: http.MethodGet,
			want:   false,
		},
		{
			name:   "v1 models get",
			path:   "/v1/models",
			method: http.MethodGet,
			want:   false,
		},
		{
			name:   "options",
			path:   "/v1/responses",
			method: http.MethodOptions,
			want:   false,
		},
		{
			name:   "responses get",
			path:   "/v1/responses",
			method: http.MethodGet,
			want:   true,
		},
		{
			name:   "models post",
			path:   "/models",
			method: http.MethodPost,
			want:   true,
		},
		{
			name:        "websocket",
			path:        "/v1/responses",
			method:      http.MethodGet,
			isWebSocket: true,
			want:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldEnforceResourcesAcl(tt.path, tt.method, tt.isWebSocket)
			if got != tt.want {
				t.Fatalf("shouldEnforceResourcesAcl(%q, %q, %v) = %v, want %v", tt.path, tt.method, tt.isWebSocket, got, tt.want)
			}
		})
	}
}

func TestProxyAllowsModelsDiscoveryWhenResourcesRestricted(t *testing.T) {
	env := newHandlerTestEnv(t)
	user := env.createUser(t, testUserSeed{
		name:          "restricted-models",
		email:         "restricted-models@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		level:         10,
		gear:          1,
		factor:        1,
		tpd:           1000,
		creditBalance: models.CreditBalance{{Amount: 100, Balance: 100, Reference: "seed", ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now().Add(-time.Minute),
	})
	user.Resources = models.AllowSet{"/chat": struct{}{}}
	env.cacheUser(user)

	req := httptest.NewRequest(http.MethodGet, "/models?client_version=0.142.4", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)
	rec := httptest.NewRecorder()
	env.p.Proxy(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected models discovery to bypass resources ACL, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	req.Header.Set("Authorization", "Bearer "+user.SecretKey)
	rec = httptest.NewRecorder()
	env.p.Proxy(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected non-discovery GET to enforce resources ACL, got %d: %s", rec.Code, rec.Body.String())
	}
}
