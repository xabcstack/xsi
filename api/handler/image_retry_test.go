package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
)

// imageRetry is a direct image request whose first attempt has failed.
type imageRetry struct {
	p     *ProxyHandler
	resp  *http.Response // the failed first attempt
	data  *ContextData
	keys  []*models.Key // keys[0] made the first attempt, keys[1] is its peer
	calls atomic.Int32  // requests the peer's upstream received
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// failedImageAttempt gives an owner a level-1 key that has just answered
// requestPath with failure, and one peer key served by upstream.
func failedImageAttempt(t *testing.T, name, requestPath string, failure int, upstream http.HandlerFunc) *imageRetry {
	t.Helper()

	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, name)
	owner.Level = 1
	owner.VirtualLevel = 1
	owner.Gear = 1
	owner.AllowLevels = models.LevelSet{1: {}}
	env.cacheUser(owner)

	oldClient := conf.Client
	conf.Client = &http.Client{Timeout: time.Second}
	t.Cleanup(func() { conf.Client = oldClient })
	setAutoKeyTestPolicy(t, nil, nil, nil, nil)

	g := &imageRetry{p: env.p}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.calls.Add(1)
		upstream(w, r)
	}))
	t.Cleanup(server.Close)

	g.keys = []*models.Key{
		{ID: 3201, OID: owner.OID, Level: 1, Provider: "http://initial.invalid", SecretKey: "initial-key", CredentialFingerprint: name + "-initial", NoSleep: true, Status: true},
		{ID: 3202, OID: owner.OID, Level: 1, Provider: server.URL, SecretKey: "retry-key", CredentialFingerprint: name + "-retry", NoSleep: true, Status: true},
	}
	// Provider configuration is cached by key id for the whole process.
	t.Cleanup(func() {
		for _, key := range g.keys {
			InvalidateConfigCache(key.ID)
		}
	})
	rr, err := xload.NewRoundRobin(g.keys...)
	if err != nil {
		t.Fatalf("new round robin: %v", err)
	}
	env.p.ownerDataMu.Lock()
	env.p.ownerRoundRobins[owner.OID] = map[int]*xload.RoundRobin[models.Key]{1: rr}
	env.p.ownerLevels[owner.OID] = models.LevelSet{1: {}}
	env.p.rebuildOwnerKeyIndexLocked(owner.OID)
	env.p.ownerDataMu.Unlock()

	requestBody := []byte(`{"model":"image-retry-model","prompt":"a lighthouse"}`)
	req := httptest.NewRequest(http.MethodPost, requestPath, strings.NewReader(string(requestBody)))
	req.Header.Set("Content-Type", "application/json")
	g.data = &ContextData{
		Level: 1, Key: g.keys[0], User: owner,
		OwnerConfig: conf.OwnerConfigs.GetOrLoadConfig(owner.OID), UserKey: owner.SecretKey,
		Index: 0, Length: 2, BodyBytes: requestBody,
		XModel: "image-retry-model", YModel: "image-retry-model",
		RequestN: 1, RequestURL: requestPath, OriginalPath: requestPath,
	}
	g.resp = &http.Response{
		StatusCode: failure,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(`{"error":"upstream failed"}`)),
		Request:    req.WithContext(context.WithValue(req.Context(), contextDataKey, g.data)),
	}
	return g
}

// retried runs the retry and returns the body of the response it settled on.
func (g *imageRetry) retried(t *testing.T) string {
	t.Helper()
	if err := g.p.modifyResponse(g.resp); err != nil {
		t.Fatalf("modifyResponse: %v", err)
	}
	body, _ := io.ReadAll(g.resp.Body)
	g.resp.Body.Close()
	return string(body)
}

const generatedImage = `{"data":[{"b64_json":"aW1hZ2U="}]}`

func TestDirectImageRetryUsesAnotherKey(t *testing.T) {
	for _, requestPath := range []string{"/v1/images/generations", "/v1/images/edits"} {
		for _, failure := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway} {
			g := failedImageAttempt(t, "image-retry", requestPath, failure, answer(http.StatusOK, generatedImage))
			body := g.retried(t)
			if g.resp.StatusCode != http.StatusOK || body != generatedImage {
				t.Fatalf("%s after %d: got %d %s, want the other key's image", requestPath, failure, g.resp.StatusCode, body)
			}
			if g.calls.Load() != 1 || g.data.Key != g.keys[1] {
				t.Fatalf("%s after %d: %d retry call(s), answered by key %d", requestPath, failure, g.calls.Load(), g.data.Key.ID)
			}
		}
	}
}
