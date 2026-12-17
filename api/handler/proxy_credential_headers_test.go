package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"

	"xsi/conf"
	"xsi/models"
)

var credentialHeadersForTest = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"X-Api-Key",
	"X-Goog-Api-Key",
	"Api-Key",
	"Cf-Aig-Authorization",
	"ChatGPT-Account-ID",
	"X-OpenAI-Fedramp",
}

func addClientCredentialHeaders(h http.Header) {
	for _, name := range credentialHeadersForTest {
		h.Set(name, "client-secret")
	}
}

func assertOnlyCredentialHeader(t *testing.T, h http.Header, wantName, wantValue string) {
	t.Helper()

	found := false
	for _, credentialName := range credentialHeadersForTest {
		for actual, values := range h {
			if !nameEqualFold(actual, credentialName) {
				continue
			}
			if !nameEqualFold(actual, wantName) {
				t.Fatalf("unexpected credential %s = %q", actual, values)
			}
			if len(values) != 1 || values[0] != wantValue {
				t.Fatalf("%s = %q, want [%q]", actual, values, wantValue)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("credential %s was not set", wantName)
	}
}

func nameEqualFold(left, right string) bool {
	return http.CanonicalHeaderKey(left) == http.CanonicalHeaderKey(right)
}

func TestSetRequestHeaderDynamicModelDoesNotCacheIngressAuthMode(t *testing.T) {
	yModel := fmt.Sprintf("z-unit-auth-cache-%s", t.Name())
	headerCache.Delete(yModel)
	t.Cleanup(func() { headerCache.Delete(yModel) })
	key := &models.Key{SecretKey: "provider-secret"}

	first := httptest.NewRequest(http.MethodPost, "http://example.com/custom", nil)
	addClientCredentialHeaders(first.Header)
	first.Header.Set("X-Request-ID", "first")
	setRequestHeader(first, yModel, key, "x-api-key")
	assertOnlyCredentialHeader(t, first.Header, "x-api-key", "provider-secret")
	if got := first.Header.Get("X-Request-ID"); got != "first" {
		t.Fatalf("first X-Request-ID = %q", got)
	}
	if _, cached := headerCache.Load(yModel); cached {
		t.Fatal("dynamic model auth mode was stored in the global header cache")
	}

	second := httptest.NewRequest(http.MethodPost, "http://example.com/custom", nil)
	addClientCredentialHeaders(second.Header)
	setRequestHeader(second, yModel, key, "Authorization")
	assertOnlyCredentialHeader(t, second.Header, "Authorization", "Bearer provider-secret")
}

func TestSanitizeCredentialHeadersHandlesNonCanonicalKeys(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "http://example.com", nil)
	addClientCredentialHeaders(req.Header)
	req.Header["x-aPi-kEy"] = []string{"client-secret-noncanonical"}
	req.Header.Set("session_id", "sess-123")

	sanitizeCredentialHeaders(req)

	for name, values := range req.Header {
		if isCredentialHeader(name) {
			t.Fatalf("credential %s leaked as %q", name, values)
		}
	}
	if got := req.Header.Get("session_id"); got != "sess-123" {
		t.Fatalf("session_id = %q", got)
	}
}

func TestRetryAuthHeaderPrefersRewrittenUpstreamMode(t *testing.T) {
	tests := []struct {
		name       string
		outHeader  string
		ingress    string
		wantHeader string
	}{
		{name: "google native", outHeader: "x-goog-api-key", ingress: "Authorization", wantHeader: "x-goog-api-key"},
		{name: "anthropic", outHeader: "x-api-key", ingress: "Authorization", wantHeader: "x-api-key"},
		{name: "openai", outHeader: "Authorization", ingress: "x-api-key", wantHeader: "Authorization"},
		{name: "ingress fallback", ingress: "x-goog-api-key", wantHeader: "x-goog-api-key"},
		{name: "default", wantHeader: "Authorization"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com", nil)
			if tt.outHeader != "" {
				req.Header.Set(tt.outHeader, "provider-secret")
			}
			got := retryAuthHeader(req, &ContextData{AuthHeader: tt.ingress})
			if got != tt.wantHeader {
				t.Fatalf("retryAuthHeader() = %q, want %q", got, tt.wantHeader)
			}
		})
	}
}

func TestProxyRewriteEmitsOnlyProviderCredential(t *testing.T) {
	tests := []struct {
		name       string
		provider   string
		path       string
		model      string // the upstream model; a name no provider rule knows when empty
		authHeader string
		wantHeader string
		wantValue  string
	}{
		{
			name:       "openai",
			provider:   "https://api.openai.com",
			path:       "/v1/chat/completions",
			authHeader: "Authorization",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "anthropic messages",
			provider:   "https://api.anthropic.com",
			path:       "/v1/messages",
			authHeader: "Authorization",
			wantHeader: "x-api-key",
			wantValue:  "provider-secret",
		},
		{
			name:       "cloudflare gateway",
			provider:   "https://gateway.ai.cloudflare.com",
			path:       "/v1/chat/completions",
			authHeader: "x-api-key",
			wantHeader: "cf-aig-authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "custom x-api-key",
			provider:   "https://relay.example.com",
			path:       "/custom",
			authHeader: "x-api-key",
			wantHeader: "x-api-key",
			wantValue:  "provider-secret",
		},
		// A Claude model behind a relay, off the Messages endpoint itself. The header
		// follows the caller's, which a relay may tell its modes apart by; under
		// Authorization the key is a Bearer token, never bare.
		{
			name:       "relay claude count tokens",
			provider:   "https://relay.example.com",
			path:       "/v1/messages/count_tokens",
			model:      "claude-unit-model",
			authHeader: "Authorization",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "relay claude count tokens x-api-key",
			provider:   "https://relay.example.com",
			path:       "/v1/messages/count_tokens",
			model:      "claude-unit-model",
			authHeader: "x-api-key",
			wantHeader: "x-api-key",
			wantValue:  "provider-secret",
		},
		// The same relay mounted under a path, as api-cloud mounts each official API.
		{
			name:       "relay under a path claude count tokens",
			provider:   "http://relay.example.com:7795/anthropic",
			path:       "/v1/messages/count_tokens",
			model:      "claude-unit-model",
			authHeader: "Authorization",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "relay under a path claude messages",
			provider:   "http://relay.example.com:7795/anthropic",
			path:       "/v1/messages",
			model:      "claude-unit-model",
			authHeader: "Authorization",
			wantHeader: "x-api-key",
			wantValue:  "provider-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providerURL, err := url.Parse(tt.provider)
			if err != nil {
				t.Fatal(err)
			}
			key := &models.Key{
				SecretKey: "provider-secret",
				Provider:  tt.provider,
				ParsedURL: providerURL,
			}
			model := tt.model
			if model == "" {
				model = "z-unit-custom-model"
			}
			in := httptest.NewRequest(http.MethodPost, "http://proxy.example.com"+tt.path, nil)
			addClientCredentialHeaders(in.Header)
			in.Header.Set("X-Request-ID", "request-123")
			out := in.Clone(context.Background())
			out.Header = in.Header.Clone()

			handler := &ProxyHandler{proxyPool: NewProxyPool(conf.Transport)}
			proxy, _ := handler.setProxyRewrite(in, tt.authHeader, "client-secret", 0, nil, key, 0, 1, nil, requestBodyFields{}, "input-model", model, "", 1)
			proxy.Rewrite(&httputil.ProxyRequest{In: in, Out: out})

			assertOnlyCredentialHeader(t, out.Header, tt.wantHeader, tt.wantValue)
			if got := out.Header.Get("X-Request-ID"); got != "request-123" {
				t.Fatalf("X-Request-ID = %q", got)
			}
		})
	}
}

func TestProxyRewriteProviderDomainPaths(t *testing.T) {
	tests := []struct {
		name       string
		host       string
		path       string
		wantPath   string
		wantAPIKey bool
	}{
		{
			name: "original dashscope", host: "dashscope.aliyuncs.com",
			path: "/v1/chat/completions", wantPath: "/compatible-mode/v1/chat/completions",
		},
		{
			name: "regional dashscope", host: "dashscope-intl.aliyuncs.com",
			path: "/chat/completions", wantPath: "/compatible-mode/v1/chat/completions",
		},
		{
			name: "nested subdomain", host: "api.region.aliyuncs.com",
			path: "/v1/embeddings", wantPath: "/compatible-mode/v1/embeddings",
		},
		{
			name: "mixed case and port", host: "DASHSCOPE-INTL.ALIYUNCS.COM:443",
			path: "/v1/responses/compact", wantPath: "/api/v2/apps/protocols/compatible-mode/v1/responses/compact",
		},
		{
			name: "mapped messages normalize auth", host: "dashscope-intl.aliyuncs.com",
			path: "/v1/messages", wantPath: "/apps/anthropic/v1/messages", wantAPIKey: true,
		},
		{
			name: "coding chat keeps dedicated mapping", host: "coding.dashscope.aliyuncs.com",
			path: "/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "coding messages keep dedicated mapping", host: "coding.dashscope.aliyuncs.com",
			path: "/messages", wantPath: "/apps/anthropic/v1/messages", wantAPIKey: true,
		},
		{
			name: "unmapped path", host: "dashscope-intl.aliyuncs.com",
			path: "/v1/models", wantPath: "/v1/models",
		},
		{
			name: "root domain", host: "aliyuncs.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "lookalike suffix", host: "fakealiyuncs.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "lookalike subdomain", host: "dashscope.aliyuncs.com.example.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "original qianfan", host: "qianfan.baidubce.com",
			path: "/v1/chat/completions", wantPath: "/v2/chat/completions",
		},
		{
			name: "baidu eos", host: "eos-sg.aigc.exp.bcevod.com",
			path: "/chat/completions", wantPath: "/v2/chat/completions",
		},
		{
			name: "baidu nested subdomain", host: "snic.qianfan.bj.baidubce.com",
			path: "/v1/embeddings", wantPath: "/v2/embeddings",
		},
		{
			name: "baidu arbitrary subdomain", host: "images.bcevod.com",
			path: "/v1/images/generations", wantPath: "/v2/images/generations",
		},
		{
			name: "baidu responses", host: "qianfan.baidubce.com",
			path: "/v1/responses", wantPath: "/v2/responses",
		},
		{
			name: "baidu responses alias and mixed case port", host: "EOS-SG.AIGC.EXP.BCEVOD.COM:443",
			path: "/responses", wantPath: "/v2/responses",
		},
		{
			name: "baidu responses subpath", host: "api.region.baidubce.com",
			path: "/v1/responses/resp-123", wantPath: "/v2/responses/resp-123",
		},
		{
			name: "baidu messages normalize auth", host: "eos-sg.aigc.exp.bcevod.com",
			path: "/v1/messages", wantPath: "/anthropic/v1/messages", wantAPIKey: true,
		},
		{
			name: "baidu messages alias and mixed case port", host: "QIANFAN.BAIDUBCE.COM:443",
			path: "/messages", wantPath: "/anthropic/v1/messages", wantAPIKey: true,
		},
		{
			name: "baidu rerank", host: "qianfan.baidubce.com",
			path: "/v1/rerank", wantPath: "/v2/rerank",
		},
		{
			name: "baidu rerank alias", host: "eos-sg.aigc.exp.bcevod.com",
			path: "/rerank", wantPath: "/v2/rerank",
		},
		{
			name: "baidu unmapped path", host: "eos-sg.aigc.exp.bcevod.com",
			path: "/v1/models", wantPath: "/v1/models",
		},
		{
			name: "bcevod root domain", host: "bcevod.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "baidubce root domain", host: "baidubce.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "bcevod lookalike suffix", host: "fakebcevod.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "baidubce lookalike suffix", host: "fakebaidubce.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "bcevod lookalike subdomain", host: "eos-sg.aigc.exp.bcevod.com.example.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "baidubce lookalike subdomain", host: "qianfan.baidubce.com.example.com",
			path: "/v1/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "openai chat alias", host: "api.openai.com",
			path: "/chat/completions", wantPath: "/v1/chat/completions",
		},
		{
			name: "anthropic messages", host: "api.anthropic.com",
			path: "/v1/messages", wantPath: "/v1/messages", wantAPIKey: true,
		},
		{
			name: "anthropic messages alias", host: "api.anthropic.com",
			path: "/messages", wantPath: "/v1/messages", wantAPIKey: true,
		},
		{
			name: "anthropic count tokens", host: "api.anthropic.com",
			path: "/v1/messages/count_tokens", wantPath: "/v1/messages/count_tokens", wantAPIKey: true,
		},
		{
			name: "anthropic count tokens alias", host: "api.anthropic.com",
			path: "/messages/count_tokens", wantPath: "/v1/messages/count_tokens", wantAPIKey: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providerURL, err := url.Parse("https://" + tt.host)
			if err != nil {
				t.Fatal(err)
			}
			key := &models.Key{
				SecretKey: "provider-secret",
				Provider:  providerURL.String(),
				ParsedURL: providerURL,
			}
			in := httptest.NewRequest(http.MethodPost, "http://proxy.example.com"+tt.path+"?test=value", nil)
			addClientCredentialHeaders(in.Header)
			out := in.Clone(context.Background())

			handler := &ProxyHandler{proxyPool: NewProxyPool(conf.Transport)}
			proxy, _ := handler.setProxyRewrite(in, "Authorization", "client-secret", 0, nil, key, 0, 1, nil, requestBodyFields{}, "qwen-test", "qwen-test", "", 1)
			proxy.Rewrite(&httputil.ProxyRequest{In: in, Out: out})

			if got := out.URL.Path; got != tt.wantPath {
				t.Fatalf("outgoing path = %q, want %q", got, tt.wantPath)
			}
			if out.URL.Host != tt.host || out.Host != tt.host {
				t.Fatalf("outgoing hosts = %q, %q, want %q", out.URL.Host, out.Host, tt.host)
			}
			if got := out.URL.RawQuery; got != "test=value" {
				t.Fatalf("outgoing query = %q, want test=value", got)
			}
			if tt.wantAPIKey {
				assertOnlyCredentialHeader(t, out.Header, "x-api-key", "provider-secret")
			} else {
				assertOnlyCredentialHeader(t, out.Header, "Authorization", "Bearer provider-secret")
			}
		})
	}
}

func TestCommandCodeRewriteUsesCanonicalProviderPath(t *testing.T) {
	tests := []struct {
		name       string
		provider   string
		path       string
		wantPath   string
		wantHeader string
		wantValue  string
	}{
		{
			name:       "host only chat endpoint",
			provider:   "https://api.commandcode.ai",
			path:       "/v1/chat/completions",
			wantPath:   "/provider/v1/chat/completions",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "official base messages endpoint",
			provider:   "https://api.commandcode.ai/provider/v1",
			path:       "/v1/messages",
			wantPath:   "/provider/v1/messages",
			wantHeader: "x-api-key",
			wantValue:  "provider-secret",
		},
		{
			name:       "host with explicit port",
			provider:   "https://api.commandcode.ai:443",
			path:       "/chat/completions",
			wantPath:   "/provider/v1/chat/completions",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
		{
			name:       "models path is left untouched",
			provider:   "https://api.commandcode.ai",
			path:       "/v1/models",
			wantPath:   "/v1/models",
			wantHeader: "Authorization",
			wantValue:  "Bearer provider-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			providerURL, err := url.Parse(tt.provider)
			if err != nil {
				t.Fatal(err)
			}
			key := &models.Key{
				SecretKey: "provider-secret",
				Provider:  tt.provider,
				ParsedURL: providerURL,
			}
			in := httptest.NewRequest(http.MethodPost, "http://proxy.example.com"+tt.path, nil)
			addClientCredentialHeaders(in.Header)
			out := in.Clone(context.Background())
			out.Header = in.Header.Clone()

			handler := &ProxyHandler{proxyPool: NewProxyPool(conf.Transport)}
			proxy, _ := handler.setProxyRewrite(in, "Authorization", "client-secret", 0, nil, key, 0, 1, nil, requestBodyFields{}, "input-model", "command-model", "", 1)
			proxy.Rewrite(&httputil.ProxyRequest{In: in, Out: out})

			if got := out.URL.Path; got != tt.wantPath {
				t.Fatalf("outgoing path = %q, want %q", got, tt.wantPath)
			}
			assertOnlyCredentialHeader(t, out.Header, tt.wantHeader, tt.wantValue)
		})
	}
}

func TestWSSessionBuildDialHeadersStripsClientCredentials(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil)
	addClientCredentialHeaders(req.Header)
	req.Header["x-aPi-kEy"] = []string{"client-secret-noncanonical"}
	req.Header.Set("session_id", "sess-ws-123")

	session := &wsSession{r: req}
	headers := session.buildDialHeaders(&models.Key{SecretKey: "provider-secret"}, "example.com")

	assertOnlyCredentialHeader(t, headers, "Authorization", "Bearer provider-secret")
	if got := headers.Get("session_id"); got != "sess-ws-123" {
		t.Fatalf("session_id = %q", got)
	}
}
