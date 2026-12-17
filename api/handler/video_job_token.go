package handler

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/pkg/sjson"
)

const (
	videoJobIDPrefix           = "vjob_"
	videoJobMACDomain          = "xsi/video-job/v2\x00"
	maxVideoJobIDLength        = 4 * 1024
	maxUpstreamVideoIDLength   = 1024
	maxVideoGenerationResponse = 64 * 1024
	videoJobKeyReloadCooldown  = 2 * time.Second
)

var (
	errInvalidVideoJobID   = errors.New("invalid video request_id")
	errUnavailableVideoJob = errors.New("video generation account unavailable")
)

type videoRouteKind uint8

const (
	videoRouteNone videoRouteKind = iota
	videoRouteCreate
	videoRoutePoll
)

type videoRoute struct {
	kind      videoRouteKind
	basePath  string
	requestID string
}

func classifyVideoRoute(method, requestPath string) videoRoute {
	requestPath = strings.TrimRight(requestPath, "/")
	if method == http.MethodPost {
		switch requestPath {
		case "/v1/videos/generations":
			return videoRoute{kind: videoRouteCreate, basePath: "/v1/videos/"}
		case "/videos/generations":
			return videoRoute{kind: videoRouteCreate, basePath: "/videos/"}
		}
		return videoRoute{}
	}
	if method != http.MethodGet {
		return videoRoute{}
	}

	for _, basePath := range []string{"/v1/videos/", "/videos/"} {
		requestID, ok := strings.CutPrefix(requestPath, basePath)
		if !ok || requestID == "" || strings.Contains(requestID, "/") || requestID == "generations" {
			continue
		}
		return videoRoute{kind: videoRoutePoll, basePath: basePath, requestID: requestID}
	}
	return videoRoute{}
}

type videoJobClaims struct {
	requestID string
	userID    uint
	level     int
	keyID     uint
	unsigned  string
	signature []byte
}

type resolvedVideoJob struct {
	videoJobClaims
	key    *models.Key
	index  uint32
	length uint32
}

func encodeVideoJobID(upstreamID string, userID uint, level int, key *models.Key) (string, error) {
	if !validUpstreamVideoID(upstreamID) || userID == 0 || key == nil || key.ID == 0 || key.Level != level || key.SecretKey == "" {
		return "", errInvalidVideoJobID
	}

	unsigned := videoJobIDPrefix + base64.RawURLEncoding.EncodeToString([]byte(upstreamID)) + "." +
		strconv.FormatUint(uint64(userID), 36) + "." + strconv.FormatInt(int64(level), 36) + "." +
		strconv.FormatUint(uint64(key.ID), 36)
	signature, ok := signVideoJobClaims(unsigned, key)
	if !ok {
		return "", errInvalidVideoJobID
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

func parseVideoJobID(token string) (videoJobClaims, error) {
	if len(token) == 0 || len(token) > maxVideoJobIDLength || !strings.HasPrefix(token, videoJobIDPrefix) {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	parts := strings.Split(token, ".")
	if len(parts) != 5 || !strings.HasPrefix(parts[0], videoJobIDPrefix) {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	lastSeparator := strings.LastIndexByte(token, '.')
	if lastSeparator <= 0 {
		return videoJobClaims{}, errInvalidVideoJobID
	}

	requestID, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(parts[0], videoJobIDPrefix))
	if err != nil || !validUpstreamVideoID(string(requestID)) {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	userID, err := strconv.ParseUint(parts[1], 36, strconv.IntSize)
	if err != nil || userID == 0 {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	level, err := strconv.ParseInt(parts[2], 36, strconv.IntSize)
	if err != nil {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	keyID, err := strconv.ParseUint(parts[3], 36, strconv.IntSize)
	if err != nil || keyID == 0 {
		return videoJobClaims{}, errInvalidVideoJobID
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[4])
	if err != nil || len(signature) != sha256.Size {
		return videoJobClaims{}, errInvalidVideoJobID
	}

	return videoJobClaims{
		requestID: string(requestID),
		userID:    uint(userID),
		level:     int(level),
		keyID:     uint(keyID),
		unsigned:  token[:lastSeparator],
		signature: signature,
	}, nil
}

func validUpstreamVideoID(requestID string) bool {
	if requestID == "" || requestID == "." || requestID == ".." || len(requestID) > maxUpstreamVideoIDLength {
		return false
	}
	for i := 0; i < len(requestID); i++ {
		b := requestID[i]
		if b <= ' ' || b == 0x7f || b == '/' || b == '?' || b == '#' {
			return false
		}
	}
	return true
}

func verifyVideoJobID(claims videoJobClaims, key *models.Key) bool {
	if key == nil || key.ID != claims.keyID || key.SecretKey == "" {
		return false
	}
	expected, ok := signVideoJobClaims(claims.unsigned, key)
	return ok && hmac.Equal(claims.signature, expected)
}

func signVideoJobClaims(unsigned string, key *models.Key) ([]byte, bool) {
	if key == nil || key.SecretKey == "" {
		return nil, false
	}

	mac := hmac.New(sha256.New, []byte(key.SecretKey))
	_, _ = mac.Write([]byte(videoJobMACDomain))
	_, _ = mac.Write([]byte(unsigned))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(key.Provider))
	if len(key.Config) > 0 {
		config, err := json.Marshal(key.Config)
		if err != nil {
			return nil, false
		}
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write(config)
	}
	return mac.Sum(nil), true
}

func (p *ProxyHandler) resolveVideoJobID(user *models.User, userKey, token string) (*resolvedVideoJob, error) {
	claims, err := parseVideoJobID(token)
	if err != nil || user == nil || user.ID == 0 || claims.userID != user.ID {
		return nil, errInvalidVideoJobID
	}

	key, index, length := p.findVideoJobKey(user, userKey, claims.level, claims.keyID)
	if key == nil {
		return nil, errUnavailableVideoJob
	}
	if key.OID != user.OID || key.Level != claims.level || !verifyVideoJobID(claims, key) {
		return nil, errInvalidVideoJobID
	}
	if !key.Status || !keySelectable(key) {
		return nil, errUnavailableVideoJob
	}
	if length == 0 {
		length = 1
	}
	return &resolvedVideoJob{videoJobClaims: claims, key: key, index: index, length: length}, nil
}

func (p *ProxyHandler) findVideoJobKey(user *models.User, userKey string, level int, keyID uint) (*models.Key, uint32, uint32) {
	if p == nil || user == nil || user.OID == 0 || keyID == 0 {
		return nil, 0, 0
	}

	findLoaded := func() (*models.Key, uint32, uint32, bool) {
		key, index, length, ready := p.findCurrentVideoJobKey(user.OID, level, keyID)
		if key != nil && keySelectable(key) {
			return key, index, length, ready
		}

		p.timersMu.RLock()
		key = p.sleepingKeyIndex[user.OID][level][keyID]
		autoSleeping := key != nil && p.local != nil && p.local.Get(keySleepModeLocalKey(keyID)) == keySleepModeAutoLocal
		p.timersMu.RUnlock()
		if autoSleeping && keySelectable(key) {
			return key, 0, 1, ready
		}
		return nil, 0, 0, ready
	}

	if key, index, length, ready := findLoaded(); key != nil {
		return key, index, length
	} else if !ready {
		p.reloadVideoJobKeyPool(user, userKey, level)
		key, index, length, _ = findLoaded()
		return key, index, length
	}
	return nil, 0, 0
}

// findCurrentVideoJobKey reads the pool and its index from one immutable
// owner snapshot. This avoids a false miss if LoadKeysForOwner replaces the
// round-robin between two separate read locks.
func (p *ProxyHandler) findCurrentVideoJobKey(ownerID uint, level int, keyID uint) (*models.Key, uint32, uint32, bool) {
	if p == nil || ownerID == 0 || keyID == 0 {
		return nil, 0, 0, false
	}

	p.ownerDataMu.RLock()

	ownerRR := p.ownerRoundRobins[ownerID]
	// Normal scheduling treats a loaded empty owner map as authoritative. Video
	// polling retains a bounded cold-pool reload for an owner with no levels.
	if len(ownerRR) == 0 {
		p.ownerDataMu.RUnlock()
		return nil, 0, 0, false
	}
	rr := ownerRR[level]
	if rr == nil {
		p.ownerDataMu.RUnlock()
		return nil, 0, 0, true
	}
	length := rr.Len()
	var indexedKey *models.Key
	var indexedIndex uint32
	if levelIndex := p.ownerKeyIndex[ownerID][level]; len(levelIndex) > 0 {
		indexCurrent := false
		for _, ref := range levelIndex {
			indexCurrent = ref.RoundRobin == rr
			break
		}
		if indexCurrent {
			ref, exists := levelIndex[keyID]
			if !exists {
				p.ownerDataMu.RUnlock()
				return nil, 0, length, true
			}
			if ref.Key != nil && ref.Key.ID == keyID && ref.RoundRobin == rr {
				indexedKey = ref.Key
				indexedIndex = ref.Index
			}
		}
	}
	p.ownerDataMu.RUnlock()
	if indexedKey != nil {
		if !keySelectable(indexedKey) {
			return nil, 0, length, true
		}
		return indexedKey, indexedIndex, length, true
	}
	key, index, found := p.findRoundRobinKeyByID(rr, keyID)
	if !found {
		return nil, 0, length, true
	}
	return key, index, length, true
}

func (p *ProxyHandler) reloadVideoJobKeyPool(user *models.User, userKey string, level int) {
	if p == nil || user == nil || user.OID == 0 {
		return
	}

	ownerID := user.OID
	groupKey := strconv.FormatUint(uint64(ownerID), 10)
	_, _, _ = p.videoJobKeyLoads.Do(groupKey, func() (interface{}, error) {
		// Another cold lookup may have populated the owner while this caller was
		// waiting on singleflight.
		if p.videoJobOwnerPoolReady(ownerID) {
			return nil, nil
		}
		if p.local != nil {
			gate := fmt.Sprintf("VideoJobKeyReload:%d", ownerID)
			if _, allowed, _ := p.local.TryIncrWithCapAndExpiry(gate, 1, 1, videoJobKeyReloadCooldown); !allowed {
				return nil, nil
			}
		}
		// ensureOwnerRoundRobin deliberately keeps a loaded empty snapshot ready
		// for normal scheduling. Remove it here so this bounded video reload can
		// refresh the database without changing the normal hot-path semantics.
		if p.videoJobOwnerPoolReady(ownerID) {
			return nil, nil
		}
		p.invalidateOwnerRoundRobin(ownerID)
		_, _ = p.ensureOwnerRoundRobin(user, userKey, level)
		return nil, nil
	})
}

func (p *ProxyHandler) videoJobOwnerPoolReady(ownerID uint) bool {
	p.ownerDataMu.RLock()
	ready := len(p.ownerRoundRobins[ownerID]) > 0
	p.ownerDataMu.RUnlock()
	return ready
}

func (p *ProxyHandler) rewriteVideoGenerationResponse(response *http.Response) error {
	if response == nil || response.Request == nil || response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil
	}
	data := requestContextData(response.Request)
	if data == nil || classifyVideoRoute(response.Request.Method, data.OriginalPath).kind != videoRouteCreate {
		return nil
	}
	if data.User == nil || data.Key == nil {
		return errors.New("video generation response is missing routing context")
	}
	if encoding := strings.TrimSpace(response.Header.Get("Content-Encoding")); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return fmt.Errorf("video generation response used unsupported content encoding %q", encoding)
	}

	body, ok := readBoundedResponseBody(response, maxVideoGenerationResponse)
	if !ok {
		return errors.New("video generation response is too large")
	}
	requestID := gjson.GetBytes(body, "request_id")
	if requestID.Type != gjson.String || !validUpstreamVideoID(requestID.Str) {
		return errors.New("video generation response has no valid request_id")
	}
	publicID, err := encodeVideoJobID(requestID.Str, data.User.ID, data.Level, data.Key)
	if err != nil {
		return fmt.Errorf("encode video request_id: %w", err)
	}
	rewritten, err := sjson.SetBytes(body, "request_id", publicID)
	if err != nil {
		return fmt.Errorf("rewrite video request_id: %w", err)
	}

	response.Body = io.NopCloser(bytes.NewReader(rewritten))
	response.ContentLength = int64(len(rewritten))
	response.TransferEncoding = nil
	if response.Header == nil {
		response.Header = make(http.Header)
	}
	response.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
	response.Header.Del("Content-Encoding")
	response.Header.Del("Content-MD5")
	response.Header.Del("Digest")
	response.Header.Del("ETag")
	return nil
}
