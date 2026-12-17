package handler

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/internal/xload"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/repo"
)

const videoJobTestClientKey = "sk-Xvsxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxvideo-user"

type videoJobObservedRequest struct {
	path          string
	rawPath       string
	rawQuery      string
	authorization string
}

type videoJobTestUpstream struct {
	server *httptest.Server
	mu     sync.Mutex
	seen   []videoJobObservedRequest
}

func newVideoJobTestUpstream(t *testing.T, response string) *videoJobTestUpstream {
	t.Helper()

	upstream := &videoJobTestUpstream{}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.mu.Lock()
		upstream.seen = append(upstream.seen, videoJobObservedRequest{
			path:          r.URL.Path,
			rawPath:       r.URL.RawPath,
			rawQuery:      r.URL.RawQuery,
			authorization: r.Header.Get("Authorization"),
		})
		upstream.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

func (u *videoJobTestUpstream) requests() []videoJobObservedRequest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]videoJobObservedRequest(nil), u.seen...)
}

func newVideoJobTestUser(id, ownerID uint, level int) *models.User {
	return &models.User{
		ID:           id,
		OID:          ownerID,
		Name:         "video-test-user",
		Level:        level,
		VirtualLevel: level,
		Gear:         1,
		Status:       true,
		AllowLevels:  models.LevelSet{level: {}},
		ModelMapper:  make(models.ModelMapper),
		LevelMapper:  make(models.LevelMapper),
	}
}

func newVideoJobTestProxy(t *testing.T, ownerID uint, keys ...*models.Key) *ProxyHandler {
	t.Helper()

	byLevel := make(map[int][]*models.Key)
	levels := make(models.LevelSet)
	for _, key := range keys {
		if key == nil {
			continue
		}
		byLevel[key.Level] = append(byLevel[key.Level], key)
		levels[key.Level] = struct{}{}
	}

	ownerRR := make(map[int]*xload.RoundRobin[models.Key], len(byLevel))
	for level, levelKeys := range byLevel {
		rr, err := xload.NewRoundRobin(levelKeys...)
		if err != nil {
			t.Fatalf("new round robin for level %d: %v", level, err)
		}
		ownerRR[level] = rr
	}

	transport := conf.Transport.Clone()
	t.Cleanup(transport.CloseIdleConnections)
	return &ProxyHandler{
		local:            repo.NewLocal(),
		proxyPool:        NewProxyPool(transport),
		ownerRoundRobins: map[uint]map[int]*xload.RoundRobin[models.Key]{ownerID: ownerRR},
		ownerKeyIndex:    map[uint]map[int]map[uint]roundRobinKeyRef{ownerID: buildOwnerKeyIndex(ownerRR)},
		ownerLevels:      map[uint]models.LevelSet{ownerID: levels},
		userChan:         make(chan userItem, 16),
		timers:           make(map[string]map[uint]*time.Timer),
		sleepingKeys:     make(map[uint]*models.Key),
		sleepingKeyIndex: make(map[uint]map[int]map[uint]*models.Key),
		modelFailovers:   make(map[uint]map[string]*modelFailoverState),
	}
}

func videoGenerationResponseForTest(method, requestPath string, user *models.User, key *models.Key, body []byte) *http.Response {
	req := httptest.NewRequest(method, requestPath, nil)
	req = req.WithContext(context.WithValue(req.Context(), contextDataKey, &ContextData{
		Level:        key.Level,
		Key:          key,
		User:         user,
		UserKey:      videoJobTestClientKey,
		OriginalPath: requestPath,
	}))
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	header.Set("Content-Length", strconv.Itoa(len(body)))
	header.Set("Content-MD5", "stale-md5")
	header.Set("Digest", "sha-256=stale")
	header.Set("ETag", `"stale-etag"`)
	return &http.Response{
		StatusCode:       http.StatusOK,
		Header:           header,
		Body:             io.NopCloser(bytes.NewReader(body)),
		ContentLength:    int64(len(body)),
		TransferEncoding: []string{"chunked"},
		Request:          req,
	}
}

func rewriteVideoJobIDForTest(t *testing.T, p *ProxyHandler, user *models.User, key *models.Key, upstreamID string) (string, *http.Response, []byte) {
	t.Helper()

	body := []byte(`{"request_id":"` + upstreamID + `","status":"pending","meta":{"request_id":"nested-id"}}`)
	response := videoGenerationResponseForTest(http.MethodPost, "/v1/videos/generations", user, key, body)
	if err := p.rewriteVideoGenerationResponse(response); err != nil {
		t.Fatalf("rewriteVideoGenerationResponse() error = %v", err)
	}
	rewritten, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read rewritten video response: %v", err)
	}
	publicID := gjson.GetBytes(rewritten, "request_id").String()
	if !strings.HasPrefix(publicID, videoJobIDPrefix) {
		t.Fatalf("public request_id = %q, want %q prefix; body=%s", publicID, videoJobIDPrefix, rewritten)
	}
	return publicID, response, rewritten
}

func tamperVideoJobSignature(token string) string {
	separator := strings.LastIndexByte(token, '.')
	if separator < 0 || separator+1 >= len(token) {
		return token + "x"
	}
	mutated := []byte(token)
	if mutated[separator+1] == 'A' {
		mutated[separator+1] = 'B'
	} else {
		mutated[separator+1] = 'A'
	}
	return string(mutated)
}

func TestVideoJobIDCodecAuthenticatesRoutingClaims(t *testing.T) {
	key := &models.Key{
		ID:        71,
		OID:       9,
		Level:     7,
		Provider:  "https://provider-a.example/v1",
		SecretKey: "r0-secret-a",
		Status:    true,
		Config: models.ConfigMap{
			"provider_type": "custom",
			"headers":       map[string]interface{}{"z": "last", "a": "first"},
		},
	}
	publicID, err := encodeVideoJobID("upstream-job_A-123", 42, key.Level, key)
	if err != nil {
		t.Fatalf("encodeVideoJobID() error = %v", err)
	}
	if !strings.HasPrefix(publicID, videoJobIDPrefix) || strings.Contains(publicID, "upstream-job_A-123") {
		t.Fatalf("encoded request_id is not opaque: %q", publicID)
	}

	claims, err := parseVideoJobID(publicID)
	if err != nil {
		t.Fatalf("parseVideoJobID() error = %v", err)
	}
	if claims.requestID != "upstream-job_A-123" || claims.userID != 42 || claims.level != 7 || claims.keyID != 71 {
		t.Fatalf("parsed claims = %+v", claims)
	}
	if !verifyVideoJobID(claims, key) {
		t.Fatal("valid video job signature was rejected")
	}
	wrongSecret := *key
	wrongSecret.SecretKey = "r0-secret-b"
	if verifyVideoJobID(claims, &wrongSecret) {
		t.Fatal("video job signature verified with a different account secret")
	}
	wrongProvider := *key
	wrongProvider.Provider = "https://provider-b.example/v1"
	if verifyVideoJobID(claims, &wrongProvider) {
		t.Fatal("video job signature verified after its provider route changed")
	}
	sameConfig := *key
	sameConfig.Config = models.ConfigMap{
		"headers":       map[string]interface{}{"a": "first", "z": "last"},
		"provider_type": "custom",
	}
	if !verifyVideoJobID(claims, &sameConfig) {
		t.Fatal("equivalent provider config with different map insertion order changed the signature")
	}
	wrongConfig := *key
	wrongConfig.Config = models.ConfigMap{"provider_type": "azure"}
	if verifyVideoJobID(claims, &wrongConfig) {
		t.Fatal("video job signature verified after its provider config changed")
	}

	tamperedClaims, err := parseVideoJobID(tamperVideoJobSignature(publicID))
	if err != nil {
		t.Fatalf("tampered but well-formed token did not parse: %v", err)
	}
	if verifyVideoJobID(tamperedClaims, key) {
		t.Fatal("tampered video job signature was accepted")
	}
	for _, unsafeID := range []string{".", ".."} {
		if _, err := encodeVideoJobID(unsafeID, 42, key.Level, key); !errors.Is(err, errInvalidVideoJobID) {
			t.Fatalf("unsafe upstream ID %q returned %v, want invalid ID", unsafeID, err)
		}
	}
}

func TestVideoJobAffinitySupportsAnyConfiguredKeyLevel(t *testing.T) {
	for _, level := range []int{0, -3} {
		t.Run(strconv.Itoa(level), func(t *testing.T) {
			const ownerID = uint(9)
			user := newVideoJobTestUser(42, ownerID, level)
			key := &models.Key{ID: 71, OID: ownerID, Level: level, SecretKey: "r0-secret-a", Status: true}
			p := newVideoJobTestProxy(t, ownerID, key)

			publicID, response, _ := rewriteVideoJobIDForTest(t, p, user, key, "upstream-job-a")
			if response.StatusCode != http.StatusOK {
				t.Fatalf("response status = %d", response.StatusCode)
			}
			claims, err := parseVideoJobID(publicID)
			if err != nil || claims.level != level || !verifyVideoJobID(claims, key) {
				t.Fatalf("level %d claims=%+v err=%v", level, claims, err)
			}
			resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID)
			if err != nil || resolved == nil || resolved.key != key || resolved.level != level {
				t.Fatalf("level %d resolved=%+v err=%v", level, resolved, err)
			}
		})
	}
}

func TestClassifyVideoRouteIsExact(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		wantKind  videoRouteKind
		wantBase  string
		wantJobID string
	}{
		{name: "v1 create", method: http.MethodPost, path: "/v1/videos/generations", wantKind: videoRouteCreate, wantBase: "/v1/videos/"},
		{name: "compat create", method: http.MethodPost, path: "/videos/generations", wantKind: videoRouteCreate, wantBase: "/videos/"},
		{name: "trailing slash create", method: http.MethodPost, path: "/v1/videos/generations/", wantKind: videoRouteCreate, wantBase: "/v1/videos/"},
		{name: "v1 poll", method: http.MethodGet, path: "/v1/videos/vjob_token", wantKind: videoRoutePoll, wantBase: "/v1/videos/", wantJobID: "vjob_token"},
		{name: "compat poll", method: http.MethodGet, path: "/videos/vjob_token", wantKind: videoRoutePoll, wantBase: "/videos/", wantJobID: "vjob_token"},
		{name: "reserved generations is not poll", method: http.MethodGet, path: "/v1/videos/generations", wantKind: videoRouteNone},
		{name: "poll with post", method: http.MethodPost, path: "/v1/videos/vjob_token", wantKind: videoRouteNone},
		{name: "nested poll", method: http.MethodGet, path: "/v1/videos/vjob_token/extra", wantKind: videoRouteNone},
		{name: "prefixed create lookalike", method: http.MethodPost, path: "/proxy/v1/videos/generations", wantKind: videoRouteNone},
		{name: "prefixed poll lookalike", method: http.MethodGet, path: "/proxy/v1/videos/vjob_token", wantKind: videoRouteNone},
		{name: "image route", method: http.MethodPost, path: "/v1/images/generations", wantKind: videoRouteNone},
		{name: "wrong method", method: http.MethodDelete, path: "/v1/videos/vjob_token", wantKind: videoRouteNone},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := classifyVideoRoute(test.method, test.path)
			if route.kind != test.wantKind || route.basePath != test.wantBase || route.requestID != test.wantJobID {
				t.Fatalf("classifyVideoRoute(%q, %q) = %+v, want kind=%v base=%q requestID=%q", test.method, test.path, route, test.wantKind, test.wantBase, test.wantJobID)
			}
		})
	}
}

func TestRewriteVideoGenerationResponseUpdatesBodyAndEntityHeaders(t *testing.T) {
	user := newVideoJobTestUser(42, 9, 7)
	key := &models.Key{ID: 71, OID: user.OID, Level: 7, SecretKey: "r0-secret-a", Status: true}
	p := &ProxyHandler{}
	publicID, response, rewritten := rewriteVideoJobIDForTest(t, p, user, key, "upstream-job-a")

	claims, err := parseVideoJobID(publicID)
	if err != nil {
		t.Fatalf("parse rewritten request_id: %v", err)
	}
	if claims.requestID != "upstream-job-a" || claims.userID != user.ID || claims.level != key.Level || claims.keyID != key.ID || !verifyVideoJobID(claims, key) {
		t.Fatalf("rewritten request_id has wrong or unverifiable claims: %+v", claims)
	}
	if got := gjson.GetBytes(rewritten, "status").String(); got != "pending" {
		t.Fatalf("status changed during response rewrite: %q", got)
	}
	if got := gjson.GetBytes(rewritten, "meta.request_id").String(); got != "nested-id" {
		t.Fatalf("nested request_id changed during response rewrite: %q", got)
	}
	if response.ContentLength != int64(len(rewritten)) {
		t.Fatalf("ContentLength = %d, want %d", response.ContentLength, len(rewritten))
	}
	if got := response.Header.Get("Content-Length"); got != strconv.Itoa(len(rewritten)) {
		t.Fatalf("Content-Length = %q, want %d", got, len(rewritten))
	}
	if len(response.TransferEncoding) != 0 {
		t.Fatalf("Transfer-Encoding retained after fixed-length rewrite: %v", response.TransferEncoding)
	}
	for _, header := range []string{"Content-Encoding", "Content-MD5", "Digest", "ETag"} {
		if got := response.Header.Get(header); got != "" {
			t.Fatalf("stale entity header %s was retained as %q", header, got)
		}
	}
	if got := response.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func TestRewriteVideoGenerationResponseLeavesNonVideoResponseUntouched(t *testing.T) {
	user := newVideoJobTestUser(42, 9, 7)
	key := &models.Key{ID: 71, OID: user.OID, Level: 7, SecretKey: "r0-secret-a", Status: true}
	original := []byte(`{"request_id":"ordinary-id","status":"ok"}`)
	response := videoGenerationResponseForTest(http.MethodPost, "/v1/chat/completions", user, key, original)

	if err := (&ProxyHandler{}).rewriteVideoGenerationResponse(response); err != nil {
		t.Fatalf("non-video response rewrite error = %v", err)
	}
	got, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read non-video response: %v", err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("non-video response changed: got %s want %s", got, original)
	}
	if response.ContentLength != int64(len(original)) || response.Header.Get("Content-Length") != strconv.Itoa(len(original)) {
		t.Fatalf("non-video response length changed: ContentLength=%d header=%q", response.ContentLength, response.Header.Get("Content-Length"))
	}
	if got := response.Header.Get("ETag"); got != `"stale-etag"` {
		t.Fatalf("non-video ETag changed: %q", got)
	}
	if len(response.TransferEncoding) != 1 || response.TransferEncoding[0] != "chunked" {
		t.Fatalf("non-video Transfer-Encoding changed: %v", response.TransferEncoding)
	}
}

func TestResolveVideoJobIDRejectsTamperCrossUserAndMissingKeyWithoutFallback(t *testing.T) {
	const ownerID = uint(9)
	user := newVideoJobTestUser(42, ownerID, 7)
	keyA := &models.Key{ID: 71, OID: ownerID, Level: 7, SecretKey: "r0-secret-a", Status: true}
	keyB := &models.Key{ID: 72, OID: ownerID, Level: 7, SecretKey: "r0-secret-b", Status: true}
	publicID, err := encodeVideoJobID("upstream-job-a", user.ID, keyA.Level, keyA)
	if err != nil {
		t.Fatalf("encodeVideoJobID() error = %v", err)
	}

	t.Run("valid token selects exact key", func(t *testing.T) {
		p := newVideoJobTestProxy(t, ownerID, keyB, keyA)
		resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID)
		if err != nil {
			t.Fatalf("resolveVideoJobID() error = %v", err)
		}
		if resolved.key != keyA || resolved.key.ID != keyA.ID {
			t.Fatalf("resolved key = %v, want exact creating key %d", resolved.key, keyA.ID)
		}
	})

	t.Run("tampered signature", func(t *testing.T) {
		p := newVideoJobTestProxy(t, ownerID, keyB, keyA)
		resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, tamperVideoJobSignature(publicID))
		if resolved != nil || !errors.Is(err, errInvalidVideoJobID) {
			t.Fatalf("tampered token resolved=%v err=%v, want invalid token", resolved, err)
		}
	})

	t.Run("different user", func(t *testing.T) {
		p := newVideoJobTestProxy(t, ownerID, keyB, keyA)
		otherUser := newVideoJobTestUser(43, ownerID, 7)
		resolved, err := p.resolveVideoJobID(otherUser, videoJobTestClientKey, publicID)
		if resolved != nil || !errors.Is(err, errInvalidVideoJobID) {
			t.Fatalf("cross-user token resolved=%v err=%v, want invalid token", resolved, err)
		}
	})

	t.Run("creating key missing", func(t *testing.T) {
		p := newVideoJobTestProxy(t, ownerID, keyB)
		resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID)
		if resolved != nil || !errors.Is(err, errUnavailableVideoJob) {
			t.Fatalf("missing-key token resolved=%v err=%v, want unavailable without fallback", resolved, err)
		}
	})

	t.Run("creating key disabled", func(t *testing.T) {
		disabledA := *keyA
		disabledA.Status = false
		p := newVideoJobTestProxy(t, ownerID, keyB, &disabledA)
		resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID)
		if resolved != nil || !errors.Is(err, errUnavailableVideoJob) {
			t.Fatalf("disabled-key token resolved=%v err=%v, want unavailable without fallback", resolved, err)
		}
	})
}

func TestResolveVideoJobIDFindsCreatingKeyInSleepingIndex(t *testing.T) {
	const ownerID = uint(9)
	user := newVideoJobTestUser(42, ownerID, 7)
	keyA := &models.Key{ID: 71, OID: ownerID, Level: 7, SecretKey: "r0-secret-a", Status: true}
	keyB := &models.Key{ID: 72, OID: ownerID, Level: 7, SecretKey: "r0-secret-b", Status: true}
	publicID, err := encodeVideoJobID("upstream-job-a", user.ID, keyA.Level, keyA)
	if err != nil {
		t.Fatalf("encodeVideoJobID() error = %v", err)
	}

	p := newVideoJobTestProxy(t, ownerID, keyB)
	p.sleepingKeyIndex[ownerID] = map[int]map[uint]*models.Key{
		keyA.Level: {keyA.ID: keyA},
	}
	p.local.Set(keySleepModeLocalKey(keyA.ID), keySleepModeAutoLocal, time.Minute)
	resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID)
	if err != nil {
		t.Fatalf("resolve sleeping video key: %v", err)
	}
	if resolved.key != keyA || resolved.key.ID != keyA.ID {
		t.Fatalf("sleeping resolution selected %v, want key %d", resolved.key, keyA.ID)
	}

	p.local.Set(keySleepModeLocalKey(keyA.ID), keySleepModeManualLocal, time.Minute)
	if resolved, err := p.resolveVideoJobID(user, videoJobTestClientKey, publicID); resolved != nil || !errors.Is(err, errUnavailableVideoJob) {
		t.Fatalf("manual sleeping key resolved=%v err=%v, want unavailable", resolved, err)
	}
}

func TestVideoJobReloadsAfterLoadedEmptyOwnerPool(t *testing.T) {
	env := newKeyHandlerTestEnv(t)
	owner := newKeySleepTestOwner(t, env, "video-empty-owner-pool")
	key, _, _ := mustCreateProviderKey(t, env, owner)

	key.Status = false
	if err := env.p.key.Update(key); err != nil {
		t.Fatalf("disable test key: %v", err)
	}
	encryptionKey := ownerEncryptionKey(t, owner)
	env.p.LoadKeysForOwner(owner.ID, encryptionKey)
	env.p.ownerDataMu.RLock()
	ownerPool := env.p.ownerRoundRobins[owner.ID]
	env.p.ownerDataMu.RUnlock()
	if len(ownerPool) != 0 {
		t.Fatalf("expected an empty owner pool after disabling the key, got %d levels", len(ownerPool))
	}

	// Re-enable the row without sending a key-change notification. A video poll
	// must recover the newly selectable key from the empty snapshot.
	stored, err := env.p.key.Get(key.ID)
	if err != nil {
		t.Fatalf("load disabled key: %v", err)
	}
	stored.Status = true
	if err := env.p.key.Update(stored); err != nil {
		t.Fatalf("re-enable test key: %v", err)
	}

	got, _, _ := env.p.findVideoJobKey(owner, owner.SecretKey, key.Level, key.ID)
	if got == nil || got.ID != key.ID {
		t.Fatalf("video lookup after empty-pool reload = %v, want key %d", got, key.ID)
	}
}

func TestVideoJobPollRewritesURLAndPinsCreatingKey(t *testing.T) {
	const ownerID = uint(9)
	upstreamA := newVideoJobTestUpstream(t, `{"status":"pending","account":"a"}`)
	upstreamB := newVideoJobTestUpstream(t, `{"status":"pending","account":"b"}`)
	keyA := &models.Key{ID: 71, OID: ownerID, Level: 7, Provider: upstreamA.server.URL, SecretKey: "r0-secret-a", Status: true}
	keyB := &models.Key{ID: 72, OID: ownerID, Level: 7, Provider: upstreamB.server.URL, SecretKey: "r0-secret-b", Status: true}
	user := newVideoJobTestUser(42, ownerID, keyA.Level)
	p := newVideoJobTestProxy(t, ownerID, keyB, keyA)
	p.userCache.Store(user.ID, user)

	// A normal round-robin request would use B. The signed video ID must bypass
	// that choice and select A, which created the upstream task.
	rr := p.ownerRoundRobins[ownerID][keyA.Level]
	rr.SetNextPosition(0)
	publicID, err := encodeVideoJobID("upstream-job-a", user.ID, keyA.Level, keyA)
	if err != nil {
		t.Fatalf("encodeVideoJobID() error = %v", err)
	}

	paths := []string{"/v1/videos/", "/videos/"}
	for index, basePath := range paths {
		req := httptest.NewRequest(http.MethodGet, basePath+publicID+"?trace=abc%2Fdef&mode=live", nil)
		req.URL.RawPath = strings.Replace(req.URL.Path, "vjob_", "%76job_", 1)
		req.Header.Set("Authorization", "Bearer "+videoJobTestClientKey)
		rec := httptest.NewRecorder()
		p.handleProxyResponse(rec, req, videoJobTestClientKey, "Authorization", user, int64(index+1), time.Now(), nil)

		if rec.Code != http.StatusOK {
			t.Fatalf("poll %s status = %d, want 200: %s", basePath, rec.Code, rec.Body.String())
		}
		if got := gjson.GetBytes(rec.Body.Bytes(), "account").String(); got != "a" {
			t.Fatalf("poll %s response account = %q, want a; body=%s", basePath, got, rec.Body.Bytes())
		}
	}

	seenA := upstreamA.requests()
	if len(seenA) != len(paths) {
		t.Fatalf("creating account calls = %d, want %d", len(seenA), len(paths))
	}
	if got := upstreamB.requests(); len(got) != 0 {
		t.Fatalf("alternate account received %d poll request(s): %+v", len(got), got)
	}
	for index, seen := range seenA {
		if wantPath := paths[index] + "upstream-job-a"; seen.path != wantPath || seen.rawPath != "" {
			t.Fatalf("upstream %d URL path/rawPath = %q/%q, want %q/empty", index, seen.path, seen.rawPath, wantPath)
		}
		if seen.rawQuery != "trace=abc%2Fdef&mode=live" {
			t.Fatalf("upstream %d raw query = %q", index, seen.rawQuery)
		}
		if seen.authorization != "Bearer "+keyA.SecretKey {
			t.Fatalf("upstream %d Authorization = %q, want creating account credential", index, seen.authorization)
		}
	}
}

func TestVideoJobLifecycleMatchesGrokBuildURLContract(t *testing.T) {
	loadTestPricing(t)

	for _, paths := range []struct {
		name       string
		createPath string
		pollBase   string
	}{
		{name: "v1 base", createPath: "/v1/videos/generations", pollBase: "/v1/videos/"},
		{name: "root base", createPath: "/videos/generations", pollBase: "/videos/"},
	} {
		t.Run(paths.name, func(t *testing.T) {
			const (
				ownerID    = uint(9)
				upstreamID = "upstream-lifecycle-a"
			)

			var (
				seenMu sync.Mutex
				seen   []videoJobObservedRequest
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seenMu.Lock()
				seen = append(seen, videoJobObservedRequest{
					path:          r.URL.Path,
					rawPath:       r.URL.RawPath,
					rawQuery:      r.URL.RawQuery,
					authorization: r.Header.Get("Authorization"),
				})
				seenMu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == paths.createPath:
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, `{"request_id":"`+upstreamID+`","status":"pending"}`)
				case r.Method == http.MethodGet && r.URL.Path == paths.pollBase+upstreamID:
					_, _ = io.WriteString(w, `{"status":"done","video":{"url":"https://example.com/video.mp4"}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)

			key := &models.Key{ID: 71, OID: ownerID, Level: 7, Provider: upstream.URL, SecretKey: "r0-secret-a", Status: true}
			user := newVideoJobTestUser(42, ownerID, key.Level)
			p := newVideoJobTestProxy(t, ownerID, key)
			p.usageChan = make(chan Usage, 1)
			p.userCache.Store(user.ID, user)

			createBody := `{"model":"grok-imagine-video","prompt":"animate","duration":6,"resolution":"480p"}`
			createReq := httptest.NewRequest(http.MethodPost, paths.createPath, strings.NewReader(createBody))
			createReq.Header.Set("Content-Type", "application/json")
			createReq.Header.Set("Authorization", "Bearer "+videoJobTestClientKey)
			createRec := httptest.NewRecorder()
			p.handleProxyResponse(createRec, createReq, videoJobTestClientKey, "Authorization", user, 1, time.Now(), nil)
			if createRec.Code != http.StatusAccepted {
				t.Fatalf("create status = %d, want 202: %s", createRec.Code, createRec.Body.String())
			}

			publicID := gjson.GetBytes(createRec.Body.Bytes(), "request_id").String()
			if !strings.HasPrefix(publicID, videoJobIDPrefix) || strings.ContainsAny(publicID, "/?#") {
				t.Fatalf("public request_id is not safe for Grok Build URL concatenation: %q", publicID)
			}
			claims, err := parseVideoJobID(publicID)
			if err != nil || claims.requestID != upstreamID || !verifyVideoJobID(claims, key) {
				t.Fatalf("public request_id claims=%+v err=%v", claims, err)
			}

			p.asyncUsageWG.Wait()
			select {
			case usage := <-p.usageChan:
				requireFloatEqual(t, "lifecycle video cost", usage.VideoCost, 0.30)
			default:
				t.Fatal("successful create did not enqueue video usage")
			}

			// This is exactly how VideoGenClient builds its poll URL:
			// trim_end_matches('/') + "/videos/" + request_id.
			pollReq := httptest.NewRequest(http.MethodGet, paths.pollBase+publicID, nil)
			pollReq.Header.Set("Authorization", "Bearer "+videoJobTestClientKey)
			pollRec := httptest.NewRecorder()
			p.handleProxyResponse(pollRec, pollReq, videoJobTestClientKey, "Authorization", user, 2, time.Now(), nil)
			if pollRec.Code != http.StatusOK {
				t.Fatalf("poll status = %d, want 200: %s", pollRec.Code, pollRec.Body.String())
			}
			if status := gjson.GetBytes(pollRec.Body.Bytes(), "status").String(); status != "done" {
				t.Fatalf("poll status body = %q: %s", status, pollRec.Body.String())
			}
			if videoURL := gjson.GetBytes(pollRec.Body.Bytes(), "video.url").String(); videoURL != "https://example.com/video.mp4" {
				t.Fatalf("poll video URL = %q", videoURL)
			}

			seenMu.Lock()
			requests := append([]videoJobObservedRequest(nil), seen...)
			seenMu.Unlock()
			if len(requests) != 2 {
				t.Fatalf("upstream request count = %d, want 2: %+v", len(requests), requests)
			}
			if requests[0].path != paths.createPath || requests[1].path != paths.pollBase+upstreamID {
				t.Fatalf("upstream paths = %q, %q", requests[0].path, requests[1].path)
			}
			for i, request := range requests {
				if request.authorization != "Bearer "+key.SecretKey {
					t.Fatalf("upstream request %d authorization = %q", i, request.authorization)
				}
			}
		})
	}
}
