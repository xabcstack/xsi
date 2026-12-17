package handler

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"testing"

	"xsi/conf"
	"xsi/models"
)

// A failover must reach the same provider route as the first attempt: the
// retry builds its request with the same applyProviderRoute as setProxyRewrite.
func TestRetryUsesFirstAttemptProviderRoute(t *testing.T) {
	tests := []struct {
		name       string
		provider   string
		path       string
		authHeader string
		model      string
	}{
		{"gemini openai-compatible chat", "https://generativelanguage.googleapis.com", "/v1/chat/completions", "Authorization", "gemini-3-pro"},
		{"gemini native", "https://generativelanguage.googleapis.com", "/v1beta/models/gemini-3-pro:generateContent", "x-goog-api-key", "gemini-3-pro"},
		{"deepseek anthropic messages", "https://api.deepseek.com", "/v1/messages", "x-api-key", "deepseek-chat"},
		{"deepseek bearer messages", "https://api.deepseek.com", "/v1/messages", "Authorization", "deepseek-chat"},
		{"kimi anthropic messages", "https://api.moonshot.cn", "/v1/messages", "x-api-key", "kimi-k2"},
		{"perplexity chat", "https://api.perplexity.ai", "/v1/chat/completions", "Authorization", "sonar-pro"},
		{"dashscope responses", "https://dashscope.aliyuncs.com", "/v1/responses", "Authorization", "qwen-max"},
		{"command code messages", "https://api.commandcode.ai", "/v1/messages", "x-api-key", "claude-sonnet"},
		{"anthropic messages", "https://api.anthropic.com", "/v1/messages", "Authorization", "claude-sonnet"},
		{"anthropic messages alias", "https://api.anthropic.com", "/messages", "Authorization", "claude-sonnet"},
		{"provider path prefix", "https://api.kimi.com/coding/", "/v1/messages", "x-api-key", "kimi-for-coding"},
		{"openai-compatible default", "https://llm.example", "/chat/completions", "Authorization", "local-model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"model":"` + tt.model + `"}`)
			p := &ProxyHandler{proxyPool: NewProxyPool(conf.Transport)}

			in := httptest.NewRequest(http.MethodPost, tt.path, bytes.NewReader(body))
			in.Header.Set("Content-Type", "application/json")
			in.Header.Set(tt.authHeader, "client-secret")
			firstKey := &models.Key{ID: 7, Provider: tt.provider, SecretKey: "provider-secret"}
			proxy, req := p.setProxyRewrite(in, tt.authHeader, "client-secret", 1, nil, firstKey, 0, 2, body, scanRequestBodyFields(body), tt.model, tt.model, "", 1)
			first := req.Clone(req.Context())
			proxy.Rewrite(&httputil.ProxyRequest{In: req, Out: first})

			var retried *http.Request
			installRetryLifecycleClient(t, retryLifecycleRoundTripper(func(r *http.Request) (*http.Response, error) {
				retried = r
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(nil)), Request: r}, nil
			}))
			// As in ReverseProxy, the failed response carries the outbound request.
			retryKey := &models.Key{ID: 8, Provider: tt.provider, SecretKey: "provider-secret"}
			resp, err := p.sendHTTPRequest(&http.Response{Request: first}, retryKey, body, tt.model)
			if err != nil {
				t.Fatalf("sendHTTPRequest() error = %v", err)
			}
			_ = resp.Body.Close()

			if got, want := retried.URL.String(), first.URL.String(); got != want {
				t.Fatalf("retry URL = %q, first attempt URL = %q", got, want)
			}
			for _, header := range []string{"Authorization", "x-api-key", "x-goog-api-key", "cf-aig-authorization"} {
				if got, want := retried.Header.Get(header), first.Header.Get(header); got != want {
					t.Fatalf("retry %s = %q, first attempt %s = %q", header, got, header, want)
				}
			}
		})
	}
}
