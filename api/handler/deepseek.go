package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
)

// DeepSeek (https://api-docs.deepseek.com) is passed through as it is. What
// lives here is the part a shared upstream account cannot give by itself:
// the pseudo models and billing units of its per-request endpoints, and the
// Files API, whose files belong to the whole account and are fenced per user.

const (
	deepSeekHost         = "api.deepseek.com"
	deepSeekPathMapper   = 22 // conf.PathMappers
	deepSeekFileIDPrefix = "file-api-"
	deepSeekFilesModel   = "deepseek-files"
	// The upload response carries no page count; a parsed document is billed
	// as one page per 10 KiB, within the upstream limit of 1000 pages.
	deepSeekBytesPerPage = 10 << 10
	deepSeekMaxPages     = 1000
	// fileHomeField is the registry field naming the account of the latest upload.
	fileHomeField = "home"
	// deepSeekParseTimeout bounds an upload or a recognition that outlives its
	// client. DeepSeek's own limits are three minutes for a recognition, four
	// for a parsed upload and ten for any other file.
	deepSeekParseTimeout = 10 * time.Minute
)

var (
	// fileRegistryTTL is how long a user's file registry outlives the last upload.
	fileRegistryTTL = conf.GetEnvDuration("FILE_REGISTRY_TTL", 3*365*24*time.Hour, time.Hour)
	fileRefPattern  = regexp.MustCompile(`"file_id"\s*:\s*"(file-api-[^"]+)"`)

	errFileNotFound    = errors.New("file_id does not exist or is not created under your account")
	errFileUnavailable = errors.New("file account unavailable")
)

// trimV1 drops the optional /v1 prefix: every route is served with and without it.
func trimV1(p string) string {
	if strings.HasPrefix(p, "/v1/") {
		return p[3:]
	}
	return p
}

// deepSeekTool names the tool of a /tools/<name> request: search, fetch, ocr,
// tts or asr.
func deepSeekTool(p string) string {
	if tool, ok := strings.CutPrefix(trimV1(p), "/tools/"); ok {
		return tool
	}
	return ""
}

// filePathID splits a Files API path: "/v1/files/<id>" yields the id and
// "/files" an empty one.
func filePathID(p string) (id string, ok bool) {
	rest, ok := strings.CutPrefix(trimV1(strings.TrimPrefix(p, "/anthropic")), "/files")
	if !ok || (rest != "" && rest[0] != '/') {
		return "", false
	}
	return strings.TrimPrefix(rest, "/"), true
}

// misspelled reports a path the forwarder would tidy up before sending it: a
// trailing slash, or an encoded "//" or ".." that the router let through. It
// is not the route its spelling was checked as, and correcting it is the
// client's business, so a DeepSeek key never gets one.
func misspelled(requestPath string) bool {
	return path.Clean(requestPath) != requestPath
}

// deepSeekEndpointModel is the pseudo model that prices a per-request
// endpoint: "deepseek-<tool>" for a tool, deepSeekFilesModel for a parsed upload.
func deepSeekEndpointModel(p string) string {
	if tool := deepSeekTool(p); tool != "" {
		return "deepseek-" + tool
	}
	if _, ok := filePathID(p); ok {
		return deepSeekFilesModel
	}
	return ""
}

// isDeepSeekEndpointModel reports a pseudo model. The upstream never sees its
// name: it only selects the tariff, so it must price its own endpoint and
// nothing else, and no model mapping may stand in for it.
func isDeepSeekEndpointModel(model string) bool {
	switch model {
	case "deepseek-search", "deepseek-fetch", "deepseek-ocr", "deepseek-tts", "deepseek-asr", deepSeekFilesModel:
		return true
	}
	return false
}

func isDeepSeekParsePurpose(purpose string) bool {
	return purpose == "text_recognition" || purpose == "rich_layout_recognition"
}

// isAnthropicFiles reports the Anthropic flavour of the Files API, which is
// the same path told apart by its beta header.
func isAnthropicFiles(h http.Header) bool {
	return strings.Contains(h.Get("anthropic-beta"), "files-api")
}

func isDeepSeekKey(key *models.Key) bool {
	u, _ := getProviderURL(key)
	return u != nil && strings.EqualFold(u.Hostname(), deepSeekHost)
}

// applyDeepSeekRoute maps the path by conf.PathMappers and sets the one
// credential header. The Files API is the same path in both formats, told
// apart by a header, so its Anthropic flavour is sent under /anthropic here.
func applyDeepSeekRoute(req *http.Request, key *models.Key, authHeader string) {
	if newPath, exists := mappedPathForProvider(deepSeekPathMapper, req.URL.Path); exists {
		req.URL.Path = newPath
	} else if _, isFiles := filePathID(req.URL.Path); isFiles && isAnthropicFiles(req.Header) && !strings.HasPrefix(req.URL.Path, "/anthropic") {
		req.URL.Path = "/anthropic" + req.URL.Path
	}
	if authHeader == "x-api-key" {
		req.Header.Set("x-api-key", key.SecretKey)
	} else {
		req.Header.Set("Authorization", "Bearer "+key.SecretKey)
	}
}

// writeDeepSeekBalance answers GET /user/balance in DeepSeek's shape with the
// caller's own balance; the upstream account's is not theirs to see.
func writeDeepSeekBalance(w http.ResponseWriter, user *models.User) {
	balance := models.CalculateBalance(user.CreditBalance)
	writeJSONBytes(w, fmt.Appendf(nil,
		`{"is_available":%t,"balance_infos":[{"currency":"CNY","total_balance":%q,"granted_balance":"0.00","topped_up_balance":%[2]q}]}`,
		balance > 0 && !user.Suspended, strconv.FormatFloat(balance, 'f', 2, 64)))
}

// File registry. One Redis hash per user maps each uploaded file id to
// "<level>:<keyID> <file object>": the upstream key whose account holds the
// file, and the object as the upstream returned it. fileHomeField maps to the
// "<level>:<keyID>" of the latest upload.

func userFilesKey(userID uint) string {
	return "files:" + strconv.FormatUint(uint64(userID), 10)
}

// escapesFileRef reports a \u00XX escape of a character of "file_id" or
// "file-api-", the only way to spell a reference past fileRefPattern. The
// escapes encoders write by themselves (<, >, &, control and non-ASCII
// characters) are none of those.
func escapesFileRef(body []byte) bool {
	for {
		i := bytes.Index(body, []byte(`\u00`))
		if i < 0 || i+6 > len(body) {
			return false
		}
		switch string(body[i+4 : i+6]) { // the hex codes of "-_adefilp"
		case "2d", "2D", "5f", "5F", "61", "64", "65", "66", "69", "6c", "6C", "70":
			return true
		}
		body = body[i+6:]
	}
}

// bodyFileIDs lists the file_id references of a JSON body.
func bodyFileIDs(body []byte) (ids []string) {
	if !escapesFileRef(body) {
		if bytes.Contains(body, []byte(deepSeekFileIDPrefix)) {
			for _, match := range fileRefPattern.FindAllSubmatch(body, -1) {
				ids = append(ids, string(match[1]))
			}
		}
		return ids
	}
	// An escaped spelling of the key or the id hides from the pattern, so
	// read the tokens as the upstream's decoder will: a file_id string
	// followed by the id. A body that cannot be read names a file nobody owns.
	decoder := json.NewDecoder(bytes.NewReader(body))
	for key := ""; ; {
		token, err := decoder.Token()
		if err == io.EOF {
			return ids
		}
		if err != nil {
			return []string{deepSeekFileIDPrefix}
		}
		value, _ := token.(string)
		if key == "file_id" && strings.HasPrefix(value, deepSeekFileIDPrefix) {
			ids = append(ids, value)
		}
		key = value
	}
}

// requestFileIDs lists the DeepSeek files a request names: the path id of a
// retrieve or delete, or the file_id references of a body bound for DeepSeek.
// The Files API and the tools take uploads, whose bodies name none.
func requestFileIDs(requestPath string, body []byte, deepSeek bool) []string {
	id, isFiles := filePathID(requestPath)
	switch {
	case strings.HasPrefix(id, deepSeekFileIDPrefix):
		return []string{id}
	case isFiles || !deepSeek || deepSeekTool(requestPath) != "":
		return nil
	}
	return bodyFileIDs(body)
}

// fileRefKey resolves a registry value to its upstream key. A group the user
// may no longer use is not reached through a file uploaded while they could.
func (p *ProxyHandler) fileRefKey(user *models.User, userKey, ref string) (*models.Key, uint32, uint32) {
	var level int
	var keyID uint
	fmt.Sscanf(ref, "%d:%d", &level, &keyID)
	if _, allowed := user.AllowLevels[level]; !allowed && len(user.AllowLevels) > 0 {
		return nil, 0, 0
	}
	return p.findVideoJobKey(user, userKey, level, keyID)
}

// fileKey resolves the upstream key for a request naming files. They must all
// be the caller's, and the request has to reach the account that holds them.
func (p *ProxyHandler) fileKey(user *models.User, userKey string, ids []string) (*models.Key, uint32, uint32, error) {
	refs, err := conf.Redis.HMGet(userFilesKey(user.ID), ids...)
	if err != nil || slices.Contains(refs, nil) {
		return nil, 0, 0, errFileNotFound
	}
	key, index, length := p.fileRefKey(user, userKey, refs[0].(string))
	if key == nil {
		return nil, 0, 0, errFileUnavailable
	}
	return key, index, length, nil
}

// fileHomeKey is the upstream key of the user's latest upload while it is
// usable. Later uploads join it: a request may name several files at once,
// and they have to be in one account.
func (p *ProxyHandler) fileHomeKey(user *models.User, userKey string) (*models.Key, uint32, uint32) {
	ref, _ := conf.Redis.HGet(userFilesKey(user.ID), fileHomeField)
	return p.fileRefKey(user, userKey, ref)
}

// trackFiles keeps the registry in step with a DeepSeek Files API response:
// an upload is recorded for its uploader before the id reaches them, and a
// deletion is forgotten.
func (p *ProxyHandler) trackFiles(r *http.Response, data *ContextData) error {
	if data == nil || r.StatusCode != http.StatusOK {
		return nil
	}
	id, ok := filePathID(data.OriginalPath)
	if !ok || !isDeepSeekKey(data.Key) {
		return nil
	}
	registry := userFilesKey(data.User.ID)
	switch r.Request.Method {
	case http.MethodPost:
		body, _ := readBoundedResponseBody(r, maxRetryErrorBodySize)
		if id = gjson.GetBytes(body, "id").String(); id == "" {
			return nil
		}
		ref := fmt.Sprintf("%d:%d", data.Key.Level, data.Key.ID)
		if err := conf.Redis.HMSet(registry, id, ref+" "+string(bytes.TrimSpace(body)), fileHomeField, ref); err != nil {
			return fmt.Errorf("register file %s of user %d: %w", id, data.User.ID, err)
		}
		_ = conf.Redis.Expire(registry, fileRegistryTTL)
	case http.MethodDelete:
		_ = conf.Redis.HDel(registry, id)
	}
	return nil
}

// serveFileList answers a file listing from the registry. The upstream
// account is shared by every user, so its own listing cannot be passed
// through; each object is the one the upstream returned at upload, and a file
// is listed in the API format it was uploaded through.
func serveFileList(w http.ResponseWriter, r *http.Request, user *models.User) {
	registry := userFilesKey(user.ID)
	values, err := conf.Redis.HGetAll(registry)
	if err != nil {
		http.Error(w, "file registry unavailable", http.StatusServiceUnavailable)
		return
	}
	query := r.URL.Query()
	anthropic := isAnthropicFiles(r.Header)
	now := time.Now().Unix()

	// order is created_at then id: both created_at forms (epoch seconds and
	// RFC 3339 UTC) sort as strings.
	type listedFile struct{ order, id, object string }
	files := make([]listedFile, 0, len(values))
	for id, value := range values {
		_, object, _ := strings.Cut(value, " ")
		file := gjson.Parse(object)
		if expires := file.Get("expires_at").Int(); expires != 0 && expires <= now {
			_ = conf.Redis.HDel(registry, id)
			continue
		}
		if purpose := query.Get("purpose"); object == "" || file.Get("type").Exists() != anthropic || (purpose != "" && purpose != file.Get("purpose").String()) {
			continue
		}
		files = append(files, listedFile{file.Get("created_at").String() + id, id, object})
	}

	// OpenAI lists oldest first unless asked otherwise, Anthropic newest first.
	newestFirst := anthropic || query.Get("order") == "desc"
	sort.Slice(files, func(i, j int) bool { return (files[i].order < files[j].order) != newestFirst })

	limit, cursor := 1000, query.Get("after")
	if anthropic {
		limit, cursor = 20, query.Get("after_id")
	}
	if n, err := strconv.Atoi(query.Get("limit")); err == nil && n > 0 {
		limit = min(n, 1000)
	}
	if at := slices.IndexFunc(files, func(file listedFile) bool { return file.id == cursor }); at >= 0 {
		files = files[at+1:]
	}
	hasMore := len(files) > limit
	if hasMore {
		files = files[:limit]
	}

	out := []byte(`{"object":"list","data":[`)
	if anthropic {
		out = []byte(`{"data":[`)
	}
	for i, file := range files {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, file.object...)
	}
	out = append(out, ']')
	if len(files) > 0 {
		out = fmt.Appendf(out, `,"first_id":%q,"last_id":%q`, files[0].id, files[len(files)-1].id)
	}
	writeJSONBytes(w, fmt.Appendf(out, `,"has_more":%t}`, hasMore))
}

// purgeUserFiles forgets a deleted user's files and removes them upstream,
// where they would otherwise fill the account's quota for good.
func (p *ProxyHandler) purgeUserFiles(user *models.User) {
	redis, client := conf.Redis, conf.Client
	registry, ownerID := userFilesKey(user.ID), user.OID
	go func() {
		values, _ := redis.HGetAll(registry)
		_ = redis.Delete(registry)
		for id, ref := range values {
			if id == fileHomeField {
				continue
			}
			var level int
			var keyID uint
			fmt.Sscanf(ref, "%d:%d", &level, &keyID)
			// Loaded keys only, asleep or not: reloading the owner's pool
			// takes the user's own key, which is gone with the user.
			key, _, _, _ := p.findCurrentVideoJobKey(ownerID, level, keyID)
			if key == nil {
				p.timersMu.RLock()
				key = p.sleepingKeyIndex[ownerID][level][keyID]
				p.timersMu.RUnlock()
			}
			provider, _ := getProviderURL(key)
			if provider == nil {
				continue
			}
			req, err := http.NewRequest(http.MethodDelete, provider.Scheme+"://"+provider.Host+"/files/"+id, nil)
			if err != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+key.SecretKey)
			if resp, err := client.Do(req); err == nil {
				_ = resp.Body.Close()
			}
		}
	}()
}

// ttsChars counts characters the way DeepSeek bills speech: a Han character is two.
func ttsChars(text string) float64 {
	n := 0
	for _, r := range text {
		n++
		if unicode.Is(unicode.Han, r) {
			n++
		}
	}
	return float64(n)
}

// applyDeepSeekToolUsage fills the billing unit of a per-request DeepSeek
// endpoint, which its pseudo model names. Only what the upstream bills is
// counted: a search or fetch that returned something, recognised pages,
// spoken characters, audio seconds.
func applyDeepSeekToolUsage(usage *Usage, rw *responseWriter, requestBody, responseBody []byte) {
	tool := strings.TrimPrefix(usage.YModel, "deepseek-")
	if tool == "tts" {
		usage.Prompt = ttsChars(gjson.GetBytes(requestBody, "text").String())
		return
	}
	if rw.Header().Get("Content-Encoding") != "" {
		if reader, err := decodeBodyBytes(rw, responseBody); err == nil {
			responseBody, _ = io.ReadAll(reader)
			if closer, ok := reader.(io.Closer); ok {
				_ = closer.Close()
			}
		}
	}
	switch tool {
	case "search":
		if gjson.GetBytes(responseBody, "results.0").Exists() {
			usage.QueryN = 1
		}
	case "fetch":
		if gjson.GetBytes(responseBody, "content").String() != "" {
			usage.QueryN = 1
		}
	case "ocr":
		usage.PageN = gjson.GetBytes(responseBody, "page_count").Float()
	case "files":
		size := gjson.GetManyBytes(responseBody, "bytes", "size_bytes")
		usage.PageN = min(max(math.Ceil((size[0].Float()+size[1].Float())/deepSeekBytesPerPage), 1), deepSeekMaxPages)
	case "asr":
		usage.PromptDetails["duration_seconds"] = math.Ceil(gjson.GetBytes(responseBody, "duration_ms").Float() / 1000)
	}
}
