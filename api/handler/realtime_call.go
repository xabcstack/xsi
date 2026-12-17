package handler

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"xsi/conf"
	"xsi/models"
)

func (p *ProxyHandler) handleRealtimeCall(w http.ResponseWriter, r *http.Request, secretKey, _ string, user *models.User, requestN int64, quota *requestQuotaState) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if callID, err := realtimeCallID(r); err != nil || callID != "" {
		http.Error(w, "Realtime call creation cannot attach to an existing call", http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, realtimeCallBodyLimit+1))
	if err != nil || len(body) > realtimeCallBodyLimit {
		http.Error(w, "Invalid realtime call body", http.StatusBadRequest)
		return
	}
	payload, err := parseRealtimeCallPayload(body, r.Header.Get("Content-Type"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(user.OID)
	xModel, yModel := payload.model, payload.model
	if yModel != "" {
		yModel = p.getModelWithConfig(user, xModel, ownerConfig)
	}
	if quota == nil {
		quota = newRequestQuotaState(user)
	}
	allowed, status, limitModel, aclErr := modelAclWithConfig(user, xModel, yModel, p, quota, ownerConfig)
	if !allowed {
		http.Error(w, aclErr.Error(), status)
		return
	}
	level := p.getLevelWithConfig(user, yModel, ownerConfig)
	key, _, _ := p.getKeyByRoundRobin(user, secretKey, level, requestN, "")
	if key == nil {
		http.Error(w, "No available key", http.StatusServiceUnavailable)
		return
	}
	provider, err := getProviderURL(key)
	if err != nil || !strings.EqualFold(provider.Hostname(), "api.openai.com") {
		http.Error(w, "No available Realtime provider key", http.StatusServiceUnavailable)
		return
	}
	rewrittenBody, rewrittenType, err := payload.rewriteModel(yModel)
	if err != nil {
		http.Error(w, "Invalid realtime call body", http.StatusBadRequest)
		return
	}

	proxy := p.proxyPool.NewProxy(func(resp *http.Response) error {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil
		}
		callID := extractRealtimeCallID(resp.Header.Get("Location"))
		if callID == "" {
			return fmt.Errorf("realtime call response missing valid Location")
		}
		binding := realtimeCallBinding{
			UserID: user.ID, OwnerID: user.OID, KeyID: key.ID, Level: key.Level,
			CredentialFingerprint: realtimeBindingFingerprint(key), XModel: xModel,
			YModel: yModel, LimitModel: limitModel, UpstreamCallID: callID,
			FundingSource: string(quota.fundingSource()),
			ExpiresAt:     time.Now().Add(realtimeCallBindingTTL).Unix(),
		}
		publicID, err := saveRealtimeBinding(binding)
		if err != nil {
			return err
		}
		resp.Header.Set("Location", realtimePublicLocation(publicID))
		return nil
	})
	proxy.Rewrite = func(preq *httputil.ProxyRequest) {
		rewriteRealtimeCallRequest(preq, provider, r.URL.Path, r.URL.RawQuery, key.SecretKey, rewrittenBody, rewrittenType)
	}
	r.Body = io.NopCloser(bytes.NewReader(rewrittenBody))
	r.ContentLength = int64(len(rewrittenBody))
	r.Header.Set("Content-Type", rewrittenType)
	proxy.ServeHTTP(w, r)
}

// The outbound URL is assigned directly: ProxyRequest.SetURL would join the
// inbound path onto the target (`/v1/live/v1/live`) and merge both query
// strings, which sends the call to the provider's Responses catch-all.
func rewriteRealtimeCallRequest(preq *httputil.ProxyRequest, provider *url.URL, requestPath, rawQuery, secretKey string, body []byte, contentType string) {
	target := realtimeProviderTarget(provider, requestPath, rawQuery)
	preq.Out.URL = target
	preq.Out.Host = target.Host
	sanitizeCredentialHeaders(preq.Out)
	preq.Out.Header.Set("Authorization", "Bearer "+secretKey)
	preq.Out.Header.Set("Content-Type", contentType)
	preq.Out.Body = io.NopCloser(bytes.NewReader(body))
	preq.Out.ContentLength = int64(len(body))
	preq.Out.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
}

func realtimeProviderTarget(provider *url.URL, requestPath, rawQuery string) *url.URL {
	suffix := normalizeRealtimeIngressPath(requestPath)
	providerPath := strings.TrimSuffix(provider.Path, "/")
	if strings.HasSuffix(providerPath, "/v1") && strings.HasPrefix(suffix, "/v1/") {
		suffix = strings.TrimPrefix(suffix, "/v1")
	}
	return &url.URL{Scheme: provider.Scheme, Host: provider.Host, Path: path.Join("/", providerPath, suffix), RawQuery: rawQuery}
}

func realtimePublicLocation(callID string) string {
	return "/v1/realtime/calls/" + callID
}
