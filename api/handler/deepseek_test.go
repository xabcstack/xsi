package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

func TestDeepSeekPaths(t *testing.T) {
	for path, want := range map[string]string{
		"/v1/tools/search": "search", "/tools/tts": "tts", "/v1/chat/completions": "", "/v1beta/tools/x": "",
	} {
		if got := deepSeekTool(path); got != want {
			t.Errorf("deepSeekTool(%q) = %q, want %q", path, got, want)
		}
	}
	for path, want := range map[string]string{
		"/v1/files": "", "/files": "", "/v1/files/file-api-1": "file-api-1", "/anthropic/v1/files/file-api-1": "file-api-1",
	} {
		if got, ok := filePathID(path); !ok || got != want {
			t.Errorf("filePathID(%q) = %q, %v, want %q", path, got, ok, want)
		}
	}
	for _, path := range []string{"/v1/filesystem", "/v1/chat/completions", "/v1/tools/files"} {
		if _, ok := filePathID(path); ok {
			t.Errorf("filePathID(%q) matched", path)
		}
	}
	for path, want := range map[string]string{
		"/v1/tools/ocr": "deepseek-ocr", "/tools/asr": "deepseek-asr",
		// A tool is priced by its own model, whatever the caller names.
		"/v1/tools/tts?model=deepseek-search": "deepseek-tts",
		"/files":                              "files", "/v1/files": "files", "/anthropic/v1/files": "files", "/v1/files/file-api-1": "",
	} {
		if got := getModelFromUrl(httptest.NewRequest(http.MethodPost, path, nil)); got != want {
			t.Errorf("getModelFromUrl(%q) = %q, want %q", path, got, want)
		}
	}

	// A path the forwarder would have to tidy up is the client's error.
	for requestPath, want := range map[string]bool{
		"/v1/chat/completions": false, "/v1/files/file-api-1": false, "/v1beta/models/gemini-3:generateContent": false,
		"/v1/tools/tts/": true, "/v1//files": true, "/v1/files//file-api-1": true, "/v1/x/../files/file-api-1": true,
	} {
		if misspelled(requestPath) != want {
			t.Errorf("misspelled(%q) = %v, want %v", requestPath, !want, want)
		}
	}
}

func TestDeepSeekFileReferences(t *testing.T) {
	for body, want := range map[string]string{
		`{"messages":[{"content":[{"type":"file","file_id":"file-api-1"}]}]}`:                                "file-api-1",
		`{"input":[{"content":[{"type":"input_file", "file_id" : "file-api-1"},{"file_id":"file-api-2"}]}]}`: "file-api-1,file-api-2",
		// Escaped spellings are the same reference to the upstream.
		`{"messages":[{"content":[{"type":"file","file\u005fid":"file-api-1"}]}]}`: "file-api-1",
		`{"messages":[{"content":[{"type":"file","file_id":"\u0066ile-api-1"}]}]}`: "file-api-1",
		`{"messages":[{"content":[{"type":"file","file_id":"file\u002Dapi-1"}]}]}`: "file-api-1",
		// So is every one of a duplicated key.
		`{"x":"\u0061","source":{"file_id":"file-api-1","file_id":"file-api-2"}}`: "file-api-1,file-api-2",
		// The escapes encoders write by themselves need no second reading.
		`{"x":"a \u003c b \u0026 caf\u00e9","source":{"file_id":"file-api-1"}}`: "file-api-1",
		// Text that quotes a reference is not one.
		`{"messages":[{"content":"see \"file_id\":\"file-api-1\""}]}`:       "",
		`{"messages":[{"content":"caf\u00e9 \"file_id\":\"file-api-1\""}]}`: "",
		`{"messages":[{"content":"\u0066 \"file_id\":\"file-api-1\""}]}`:    "",
		`{"messages":[{"content":"file-api-1"}]}`:                           "",
	} {
		if got := strings.Join(bodyFileIDs([]byte(body)), ","); got != want {
			t.Errorf("bodyFileIDs(%s) = %q, want %q", body, got, want)
		}
	}

	// What cannot be read is refused, not waved through.
	if got := bodyFileIDs([]byte("\xef\xbb\xbf" + `{"x":"\u0061","file_id":"file-api-1"}`)); len(got) != 1 || got[0] != deepSeekFileIDPrefix {
		t.Errorf("unreadable body = %q, want a file nobody owns", got)
	}
	// Reading stays linear however deep the document nests: about 1 MiB,
	// 5000 levels deep.
	nested := strings.Repeat(`["`+strings.Repeat("x", 200)+`",`, 5000) + `"\u0061"` + strings.Repeat("]", 5000)
	if start := time.Now(); len(bodyFileIDs([]byte(nested))) != 0 || time.Since(start) > time.Second {
		t.Errorf("a deeply nested body: ids %v in %v", bodyFileIDs([]byte(nested)), time.Since(start))
	}

	body := []byte(`{"file_id":"file-api-1"}`)
	for _, tt := range []struct {
		path     string
		deepSeek bool
		want     string
	}{
		{"/v1/chat/completions", true, "file-api-1"},
		{"/v1/chat/completions", false, ""},
		{"/v1/files/file-api-9", false, "file-api-9"},
		{"/v1/files/file-other", true, ""},
		// An upload's body is a document, not a request naming files.
		{"/v1/files", true, ""},
		{"/v1/tools/ocr", true, ""},
	} {
		if got := strings.Join(requestFileIDs(tt.path, body, tt.deepSeek), ","); got != tt.want {
			t.Errorf("requestFileIDs(%s, DeepSeek %v) = %q, want %q", tt.path, tt.deepSeek, got, tt.want)
		}
	}

	// A retry never takes file references, or a misspelled path, to a DeepSeek key.
	deepSeek := &models.Key{ID: 1, Provider: "https://api.deepseek.com"}
	failed := newRetryLifecycleFailedResponse(context.Background())
	if _, err := (&ProxyHandler{}).sendHTTPRequest(failed, deepSeek, body, "deepseek-flash"); err != errFileUnavailable {
		t.Fatalf("retry with file references onto DeepSeek: err = %v", err)
	}
	requestContextData(failed.Request).OriginalPath = "/v1/tools/tts/"
	if _, err := (&ProxyHandler{}).sendHTTPRequest(failed, deepSeek, nil, "deepseek-tts"); err != errFileUnavailable {
		t.Fatalf("retry of a misspelled path onto DeepSeek: err = %v", err)
	}
}

func TestDeepSeekRoute(t *testing.T) {
	key := &models.Key{ID: 1, Provider: "https://api.deepseek.com", SecretKey: "upstream"}
	tests := []struct {
		path, auth, beta string
		wantPath         string
	}{
		{"/v1/chat/completions", "Authorization", "", "/chat/completions"},
		{"/chat/completions", "Authorization", "", "/chat/completions"},
		{"/v1/responses", "Authorization", "", "/responses"},
		{"/v1/messages", "x-api-key", "", "/anthropic/v1/messages"},
		{"/messages", "Authorization", "", "/anthropic/v1/messages"},
		{"/messages/count_tokens", "x-api-key", "", "/anthropic/v1/messages/count_tokens"},
		{"/v1/messages/count_tokens", "x-api-key", "", "/anthropic/v1/messages/count_tokens"},
		{"/anthropic/v1/messages", "x-api-key", "", "/anthropic/v1/messages"},
		{"/v1/files", "Authorization", "", "/v1/files"},
		{"/v1/files/file-api-1", "x-api-key", "files-api-2025-04-14", "/anthropic/v1/files/file-api-1"},
		{"/files", "x-api-key", "files-api-2025-04-14", "/anthropic/files"},
		{"/anthropic/v1/files", "x-api-key", "files-api-2025-04-14", "/anthropic/v1/files"},
		{"/v1/tools/search", "Authorization", "", "/v1/tools/search"},
		{"/tools/ocr", "x-api-key", "", "/v1/tools/ocr"},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(http.MethodPost, "https://api.deepseek.com"+tt.path, nil)
		if tt.beta != "" {
			req.Header.Set("anthropic-beta", tt.beta)
		}
		applyProviderRoute(req, key, tt.auth, "deepseek-flash", tt.path)
		if req.URL.Path != tt.wantPath {
			t.Errorf("%s: upstream path = %q, want %q", tt.path, req.URL.Path, tt.wantPath)
		}
		// One credential, never the Bearer form inside x-api-key.
		got := req.Header.Get("Authorization") + "|" + req.Header.Get("x-api-key")
		if got != "Bearer upstream|" && got != "|upstream" {
			t.Errorf("%s via %s: credentials = %q", tt.path, tt.auth, got)
		}
	}
}

// The numbers are from a real deep-search stream: message_start carries the
// first inference step only, message_delta the cumulative usage.
func TestDeepSeekStreamUsage(t *testing.T) {
	track := func(chunks ...string) (Usage, chatBillingQuantities) {
		tracker := newSSEUsageTracker()
		for _, chunk := range chunks {
			tracker.WriteChunk([]byte(chunk + "\n\n"))
		}
		usage := Usage{CachedDetails: map[string]float64{}, PromptDetails: map[string]float64{}, CompletionDetails: map[string]float64{}}
		tracker.Apply(&usage)
		return usage, resolveChatBillingQuantities(&usage)
	}
	const start = `event: message_start` + "\n" + `data: {"type":"message_start","message":{"usage":{"input_tokens":47,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":0}}}`

	usage, billed := track(start, ": keep-alive",
		`event: message_delta`+"\n"+`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":5622,"cache_creation_input_tokens":0,"cache_read_input_tokens":12544,"output_tokens":711,"server_tool_use":{"web_search_requests":3,"web_fetch_requests":1,"tool_search":2,"tool_fetch":0,"tool_image_search":0},"output_tokens_details":{"thinking_tokens":474}}}`,
		`event: message_stop`+"\n"+`data: {"type":"message_stop"}`)
	requireFloatEqual(t, "messages input", billed.InputText, 5622)
	requireFloatEqual(t, "messages cached", billed.CachedText, 12544)
	requireFloatEqual(t, "messages output", billed.OutputText, 711)
	requireFloatEqual(t, "messages queries", usage.QueryN, 2)

	// A stream that fails midway ends with an error event that still bills.
	usage, billed = track(start,
		`event: error`+"\n"+`data: {"type":"error","error":{"type":"api_error","message":"failed"},"usage":{"input_tokens":6000,"cache_read_input_tokens":1000,"output_tokens":800,"server_tool_use":{"web_search_requests":1,"tool_search":2,"tool_fetch":1,"tool_image_search":0}}}`)
	requireFloatEqual(t, "failed stream input", billed.InputText, 6000)
	requireFloatEqual(t, "failed stream output", billed.OutputText, 800)
	requireFloatEqual(t, "failed stream queries", usage.QueryN, 3)

	usage, billed = track(
		`data: {"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9000,"completion_tokens":500,"total_tokens":9500,"prompt_tokens_details":{"cached_tokens":4096},"prompt_cache_hit_tokens":4096,"prompt_cache_miss_tokens":4904,"completion_tokens_details":{"reasoning_tokens":100,"safety_tokens":20},"server_tool_use":{"tool_search":3,"tool_fetch":2,"tool_image_search":1}}}`,
		`data: [DONE]`)
	requireFloatEqual(t, "chat input", billed.InputText, 4904)
	requireFloatEqual(t, "chat cached", billed.CachedText, 4096)
	requireFloatEqual(t, "chat queries", usage.QueryN, 6)

	// DeepSeek's own calls carry kind and are billed by server_tool_use alone:
	// four calls here, of which one search with a result is billable.
	usage, _ = track(
		`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"web_search_call","kind":"deep_search","action":{"type":"search"}},{"type":"web_search_call","kind":"deep_search","action":{"type":"find_in_page"}},{"type":"web_search_call","kind":"deep_search","action":{"type":"find_in_page"}},{"type":"web_search_call","kind":"deep_search","action":{"type":"find_in_page"}}],"usage":{"input_tokens":3475,"input_tokens_details":{"cached_tokens":512},"output_tokens":54,"total_tokens":3529,"server_tool_use":{"tool_search":1,"tool_fetch":0,"tool_image_search":0}}}}`)
	requireFloatEqual(t, "responses queries", usage.QueryN, 1)

	// Billable counts stand without tool_search, and a call that merely has a
	// null kind is not DeepSeek's.
	usage, _ = track(
		`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"web_search_call","kind":null}],"usage":{"input_tokens":10,"output_tokens":5,"server_tool_use":{"tool_fetch":2}}}}`)
	requireFloatEqual(t, "fetch-only queries", usage.QueryN, 2)
	usage, _ = track(
		`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"web_search_call","kind":null},{"type":"web_search_call"}],"usage":{"input_tokens":10,"output_tokens":5}}}`)
	requireFloatEqual(t, "openai search calls", usage.QueryN, 2)

	// Usage that was settled is not lowered by a later error event.
	usage, _ = track(
		`event: response.completed`+"\n"+`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":100,"output_tokens":20}}}`,
		`event: error`+"\n"+`data: {"type":"error","usage":{"input_tokens":3,"output_tokens":2}}`)
	requireFloatEqual(t, "settled input", usage.Prompt, 100)
	requireFloatEqual(t, "settled output", usage.Completion, 20)

	// Anthropic itself reports web_search_requests alone.
	usage, _ = track(start,
		`event: message_delta`+"\n"+`data: {"type":"message_delta","usage":{"output_tokens":10,"server_tool_use":{"web_search_requests":2}}}`)
	requireFloatEqual(t, "anthropic queries", usage.QueryN, 2)
	requireFloatEqual(t, "anthropic input", usage.Prompt, 47)

	// A relay that zeroes input_tokens in message_delta keeps the message_start count.
	usage, _ = track(start,
		`event: message_delta`+"\n"+`data: {"type":"message_delta","usage":{"input_tokens":0,"output_tokens":10}}`)
	requireFloatEqual(t, "zeroed delta input", usage.Prompt, 47)
	requireFloatEqual(t, "zeroed delta output", usage.Completion, 10)
}

func TestDeepSeekToolUsage(t *testing.T) {
	requireFloatEqual(t, "tts chars", ttsChars("你好，xsi 1。"), 11)

	tests := []struct {
		path, request, response  string
		query, page, prompt, sec float64
	}{
		{"/v1/tools/search", `{"query":"go"}`, `{"results":[{"title":"Go"}]}`, 1, 0, 0, 0},
		{"/tools/search", `{"query":"zz"}`, `{"results":[]}`, 0, 0, 0, 0},
		{"/v1/tools/fetch", `{"url":"https://example.com"}`, `{"title":"","content":"# Example"}`, 1, 0, 0, 0},
		// The OCR response carries token usage that is not what the upstream bills.
		{"/v1/tools/ocr", ``, "\n\n" + `{"page_count":2,"pages":[],"usage":{"input_tokens":792,"output_tokens":23}}`, 0, 2, 0, 0},
		{"/v1/tools/ocr", ``, `{"error":{"message":"OCR did not finish in time"}}`, 0, 0, 0, 0},
		{"/v1/files", ``, `{"id":"file-api-1","object":"file","bytes":25000,"purpose":"text_recognition"}`, 0, 3, 0, 0},
		{"/files", ``, `{"id":"file-api-1","type":"file","size_bytes":906}`, 0, 1, 0, 0},
		{"/v1/files", ``, `{"id":"file-api-1","object":"file","bytes":104857600}`, 0, 1000, 0, 0},
		{"/v1/tools/tts", `{"text":"你好 DeepSeek"}`, ``, 0, 0, 13, 0},
		{"/tools/asr", ``, `{"text":"hi","duration_ms":4160}`, 0, 0, 0, 5},
	}
	for _, tt := range tests {
		usage := Usage{YModel: deepSeekEndpointModel(tt.path), PromptDetails: map[string]float64{}}
		if !isDeepSeekEndpointModel(usage.YModel) {
			t.Fatalf("%s has no pseudo model", tt.path)
		}
		rw := newResponseWriter(httptest.NewRecorder(), true, nil)
		applyDeepSeekToolUsage(&usage, rw, []byte(tt.request), []byte(tt.response))
		name := tt.path + " " + tt.response
		requireFloatEqual(t, name+" queries", usage.QueryN, tt.query)
		requireFloatEqual(t, name+" pages", usage.PageN, tt.page)
		requireFloatEqual(t, name+" chars", usage.Prompt, tt.prompt)
		requireFloatEqual(t, name+" seconds", usage.PromptDetails["duration_seconds"], tt.sec)
		releaseResponseWriter(rw)
	}
	// Chat models are not endpoints; that a pseudo model reaches its own
	// endpoint only is checked on the request, in the test of the whole flow.
	for _, model := range []string{"deepseek-flash", "gpt-6-sol", "files", ""} {
		if isDeepSeekEndpointModel(model) {
			t.Errorf("%q was taken for an endpoint's pseudo model", model)
		}
	}

	// The default prices are the upstream list prices.
	loadTestPricing(t)
	// A name the pricing does not know still finds the chat model, never an
	// endpoint's pseudo model; the pseudo models answer to their own names.
	for name, want := range map[string]string{
		"deepseek-chat": "deepseek-flash", "deepseek-reasoner": "deepseek-flash", "deepseek-v4-pro": "deepseek-flash",
		"deepseek-tts": "deepseek-tts", "deepseek-files": "deepseek-files",
	} {
		if got, _ := findOptimalFor(0, name); got != want {
			t.Errorf("findOptimalFor(%s) = %q, want %q", name, got, want)
		}
	}
	pricing := getEffectivePricing(0)
	user := &models.User{Rates: 1, Factor: 1}
	// Each tool is charged its list price times whatever Rates its model has.
	requireCharge := func(name string, usage Usage, want float64) {
		t.Helper()
		usage.User, usage.StatusCode = user, http.StatusOK
		credit, rates, _ := calculateUsageCharge(&usage, usage.YModel, pricing)
		requireFloatEqual(t, name, credit, want*rates)
	}
	requireCharge("search price", Usage{YModel: "deepseek-search", QueryN: 1}, 0.005)
	requireCharge("ocr price", Usage{YModel: "deepseek-ocr", PageN: 1000}, 1.5)
	requireCharge("parse price", Usage{YModel: "deepseek-files", PageN: 1000}, 1.5)
	requireCharge("tts price", Usage{YModel: "deepseek-tts", Prompt: 10000}, 3)
	requireCharge("asr price", Usage{YModel: "deepseek-asr", PromptDetails: map[string]float64{"duration_seconds": 3600}}, 0.78)
	requireCharge("flash search price", Usage{YModel: "deepseek-flash", QueryN: 2}, 0.01)
}

func TestDeepSeekSubprotocolCredential(t *testing.T) {
	upgrade := func(path string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		req.Header.Set("Sec-WebSocket-Protocol", "tts, bearer.sk-Xvs-client")
		return req
	}
	if key, header := getSecretKey(upgrade("/v1/tools/tts")); key != "sk-Xvs-client" || header != "Authorization" {
		t.Fatalf("getSecretKey() = %q, %q", key, header)
	}
	// Only the speech socket strips the subprotocol before the upstream, so
	// nothing else may authenticate with it.
	plain := upgrade("/tools/tts")
	plain.Header.Del("Upgrade")
	for _, req := range []*http.Request{upgrade("/v1/realtime"), upgrade("/v1/chat/completions"), plain} {
		if key, _ := getSecretKey(req); key != "" {
			t.Fatalf("getSecretKey(%s) accepted a subprotocol credential", req.URL.Path)
		}
	}
	// The caller's key never reaches the upstream.
	if got := upstreamSubprotocols([]string{"tts", "bearer.sk-Xvs-client"}); len(got) != 1 || got[0] != "tts" {
		t.Fatalf("upstreamSubprotocols() = %v", got)
	}
}

func TestDeepSeekBalance(t *testing.T) {
	rec := httptest.NewRecorder()
	writeDeepSeekBalance(rec, &models.User{CreditBalance: models.CreditBalance{{Amount: 20, Balance: 12.345, ExpiresAt: time.Now().Add(time.Hour)}}})
	want := `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.35","granted_balance":"0.00","topped_up_balance":"12.35"}]}`
	if rec.Body.String() != want {
		t.Fatalf("balance = %s", rec.Body.String())
	}

	// A suspended user can still read it, like the dashboard.
	suspended := &models.User{Status: true, Suspended: true}
	for _, path := range []string{"/user/balance", "/v1/user/balance"} {
		if status, err := userFilter(suspended, path, http.MethodGet, false, nil, nil); err != nil || status != http.StatusOK {
			t.Fatalf("userFilter(%s) for a suspended user = %d, %v", path, status, err)
		}
	}
	if _, err := userFilter(suspended, "/v1/chat/completions", http.MethodPost, false, nil, nil); err == nil {
		t.Fatal("a suspended user passed the filter for a chat request")
	}
	rec = httptest.NewRecorder()
	writeDeepSeekBalance(rec, suspended)
	if !strings.HasPrefix(rec.Body.String(), `{"is_available":false,`) {
		t.Fatalf("suspended balance = %s", rec.Body.String())
	}
}

// deepSeekFake is one upstream host with an account per API key: a file
// exists in the account that uploaded it, as on DeepSeek.
type deepSeekFake struct {
	mu       sync.Mutex
	accounts map[string]map[string]bool
	nextID   int
	calls    []string
}

func (f *deepSeekFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	account := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.calls = append(f.calls, account+" "+r.Method+" "+r.URL.Path)
	if f.accounts[account] == nil {
		f.accounts[account] = map[string]bool{}
	}
	files := f.accounts[account]
	id, _ := filePathID(r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	missing := func() {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"file_id does not exist or is not created under your account"}}`)
	}
	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/files"):
		_ = r.ParseMultipartForm(1 << 20)
		f.nextID++
		id = deepSeekFileIDPrefix + strconv.Itoa(f.nextID)
		files[id] = true
		fmt.Fprintf(w, `{"id":%q,"object":"file","bytes":25000,"created_at":%d,"filename":"doc.pdf","purpose":%q}`+"\n", id, 1794622400+f.nextID, r.FormValue("purpose"))
	case strings.HasSuffix(r.URL.Path, "/tools/ocr"):
		// As DeepSeek answers: blank lines while it works, then the result.
		_, _ = io.WriteString(w, "\n")
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond)
		_, _ = io.WriteString(w, `{"object":"ocr.result","page_count":3,"pages":[]}`)
	case id != "" && !files[id]:
		missing()
	case r.Method == http.MethodDelete:
		delete(files, id)
		fmt.Fprintf(w, `{"id":%q,"object":"file","deleted":true}`, id)
	case id != "":
		fmt.Fprintf(w, `{"id":%q,"object":"file","bytes":25000}`, id)
	default:
		var document interface{}
		_ = json.NewDecoder(r.Body).Decode(&document)
		for _, id := range decodedFileIDs(document) {
			if !files[id] {
				missing()
				return
			}
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":7,"completion_tokens":1}}`)
	}
}

// goneWriter is a client that has disconnected: every write to it fails.
type goneWriter struct{ header http.Header }

func (w goneWriter) Header() http.Header       { return w.header }
func (w goneWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (w goneWriter) WriteHeader(int)           {}

// decodedFileIDs reads file_id references the way an upstream does, with a
// JSON decoder of its own rather than the proxy's matcher.
func decodedFileIDs(value interface{}) (ids []string) {
	switch value := value.(type) {
	case map[string]interface{}:
		for key, child := range value {
			if id, ok := child.(string); ok && key == "file_id" {
				ids = append(ids, id)
			}
			ids = append(ids, decodedFileIDs(child)...)
		}
	case []interface{}:
		for _, child := range value {
			ids = append(ids, decodedFileIDs(child)...)
		}
	}
	return ids
}

func (f *deepSeekFake) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := f.calls
	f.calls = nil
	return calls
}

func TestDeepSeekFilesAreFencedPerUser(t *testing.T) {
	loadTestPricing(t)
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	oldOwnerConfigs := conf.OwnerConfigs
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(conf.Redis, false)
	t.Cleanup(func() { conf.Redis, conf.OwnerConfigs = oldRedis, oldOwnerConfigs })

	fake := &deepSeekFake{accounts: map[string]map[string]bool{}}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	const ownerID = uint(9)
	keyA := &models.Key{ID: 71, OID: ownerID, Level: 7, Provider: "http://api.deepseek.com", SecretKey: "account-a", Status: true}
	keyB := &models.Key{ID: 72, OID: ownerID, Level: 7, Provider: "http://api.deepseek.com", SecretKey: "account-b", Status: true}
	p := newVideoJobTestProxy(t, ownerID, keyA, keyB)
	p.usageChan = make(chan Usage, 8)
	p.userChan = make(chan userItem, 64) // nothing drains it here
	// Every dial lands on the fake, whatever the host.
	transport := conf.Transport.Clone()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	t.Cleanup(transport.CloseIdleConnections)
	p.proxyPool = NewProxyPool(transport)
	installRetryLifecycleClient(t, transport)

	alice, bob := newVideoJobTestUser(42, ownerID, 7), newVideoJobTestUser(43, ownerID, 7)
	p.userCache.Store(uint(42), alice)
	p.userCache.Store(uint(43), bob)
	requestN := int64(0)
	do := func(user *models.User, method, path, contentType, body string, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		requestN++
		p.handleProxyResponse(rec, req, videoJobTestClientKey, "Authorization", user, requestN, time.Now(), nil)
		return rec
	}
	upload := func(user *models.User) string {
		t.Helper()
		var form bytes.Buffer
		writer := multipart.NewWriter(&form)
		_ = writer.WriteField("purpose", "text_recognition")
		part, _ := writer.CreateFormFile("file", "doc.pdf")
		_, _ = part.Write([]byte("%PDF-1.4"))
		_ = writer.Close()
		rec := do(user, http.MethodPost, "/v1/files", writer.FormDataContentType(), form.String())
		id := gjson.GetBytes(rec.Body.Bytes(), "id").String()
		if rec.Code != http.StatusOK || !strings.HasPrefix(id, deepSeekFileIDPrefix) {
			t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
		}
		return id
	}
	chatWith := func(user *models.User, blocks string) *httptest.ResponseRecorder {
		t.Helper()
		return do(user, http.MethodPost, "/v1/chat/completions", "application/json", `{"model":"deepseek-flash","messages":[{"role":"user","content":[{"type":"text","text":"summarise"}`+blocks+`]}]}`)
	}
	chat := func(user *models.User, ids ...string) *httptest.ResponseRecorder {
		t.Helper()
		blocks := ""
		for _, id := range ids {
			blocks += `,{"type":"file","file_id":"` + id + `"}`
		}
		return chatWith(user, blocks)
	}
	drainUsage := func() (usages []Usage) {
		t.Helper()
		p.asyncUsageWG.Wait()
		for {
			select {
			case usage := <-p.usageChan:
				usages = append(usages, usage)
			default:
				return usages
			}
		}
	}
	account := func(call string) string { return strings.Fields(call)[0] }

	// Both uploads of one user land in one account, and are billed by size:
	// 25000 bytes at 10 KiB a page is three pages.
	first, second := upload(alice), upload(alice)
	calls := fake.seen()
	if len(calls) != 2 || account(calls[0]) != account(calls[1]) {
		t.Fatalf("uploads went to %v", calls)
	}
	home := account(calls[0])
	usages := drainUsage()
	if len(usages) != 2 {
		t.Fatalf("upload usages = %d, want 2", len(usages))
	}
	for _, usage := range usages {
		if usage.YModel != deepSeekFilesModel || usage.PageN != 3 {
			t.Fatalf("upload usage = %s pages %v", usage.YModel, usage.PageN)
		}
	}

	// The upstream stores and bills an upload even when the client has gone,
	// so the proxy stays to record and settle it.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	var abandoned bytes.Buffer
	abandonedForm := multipart.NewWriter(&abandoned)
	_ = abandonedForm.WriteField("purpose", "text_recognition")
	abandonedPart, _ := abandonedForm.CreateFormFile("file", "doc.pdf")
	_, _ = abandonedPart.Write([]byte("%PDF-1.4"))
	_ = abandonedForm.Close()
	abandonedReq := httptest.NewRequest(http.MethodPost, "/v1/files", &abandoned).WithContext(gone)
	abandonedReq.Header.Set("Content-Type", abandonedForm.FormDataContentType())
	abandonedRec := httptest.NewRecorder()
	requestN++
	p.handleProxyResponse(abandonedRec, abandonedReq, videoJobTestClientKey, "Authorization", alice, requestN, time.Now(), nil)
	third := gjson.GetBytes(abandonedRec.Body.Bytes(), "id").String()
	if registered, _ := conf.Redis.HGet(userFilesKey(alice.ID), third); abandonedRec.Code != http.StatusOK || registered == "" {
		t.Fatalf("upload of a client that left = %d %s, registered %q", abandonedRec.Code, abandonedRec.Body.String(), registered)
	}
	if usages := drainUsage(); len(usages) != 1 || usages[0].PageN != 3 {
		t.Fatalf("usage of an abandoned upload = %+v", usages)
	}
	if rec := do(alice, http.MethodDelete, "/v1/files/"+third, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("delete of the abandoned upload = %d", rec.Code)
	}
	// So is a recognition: its client stops reading during the blank lines the
	// upstream sends while it works, and the pages it then reports are billed.
	var scan bytes.Buffer
	scanForm := multipart.NewWriter(&scan)
	_ = scanForm.WriteField("purpose", "text_recognition")
	scanPart, _ := scanForm.CreateFormFile("file", "scan.pdf")
	_, _ = scanPart.Write([]byte("%PDF-1.4"))
	_ = scanForm.Close()
	scanReq := httptest.NewRequest(http.MethodPost, "/v1/tools/ocr", &scan).WithContext(gone)
	scanReq.Header.Set("Content-Type", scanForm.FormDataContentType())
	requestN++
	p.handleProxyResponse(goneWriter{http.Header{}}, scanReq, videoJobTestClientKey, "Authorization", alice, requestN, time.Now(), nil)
	if usages := drainUsage(); len(usages) != 1 || usages[0].YModel != "deepseek-ocr" || usages[0].PageN != 3 {
		t.Fatalf("usage of an abandoned recognition = %+v", usages)
	}
	fake.seen()

	// A chat naming the files reaches that account wherever round-robin points.
	for range 4 {
		if rec := chat(alice, first, second); rec.Code != http.StatusOK {
			t.Fatalf("chat with own files = %d %s", rec.Code, rec.Body.String())
		}
	}
	for _, call := range fake.seen() {
		if account(call) != home {
			t.Fatalf("chat with files reached %s, want %s", call, home)
		}
	}

	// An escaped spelling of the owner's own reference is pinned all the same.
	if rec := chatWith(alice, `,{"type":"file","file\u005fid":"`+first+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("chat with an escaped own reference = %d %s", rec.Code, rec.Body.String())
	}
	for _, call := range fake.seen() {
		if account(call) != home {
			t.Fatalf("escaped reference reached %s, want %s", call, home)
		}
	}

	// Another user can neither name nor fetch nor delete them, however the
	// reference is spelled, and the upstream is not asked.
	for _, rec := range []*httptest.ResponseRecorder{
		chat(bob, first),
		chat(bob, first, "file-api-unknown"),
		chatWith(bob, `,{"type":"file","file\u005fid":"`+first+`"}`),
		chatWith(bob, `,{"type":"file","file_id":"\u0066ile-api-`+strings.TrimPrefix(first, deepSeekFileIDPrefix)+`"}`),
		chatWith(bob, `,{"type":"file","file_id":"file-api-none","file_id":"`+first+`"}`),
		do(bob, http.MethodGet, "/v1/files/"+first, "", ""),
		do(bob, http.MethodDelete, "/files/"+first, "", ""),
	} {
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), errFileNotFound.Error()) {
			t.Fatalf("foreign file request = %d %s", rec.Code, rec.Body.String())
		}
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("foreign file requests reached the upstream: %v", calls)
	}

	// A path the forwarder would tidy into one of these routes is answered
	// 404 on a DeepSeek key instead of being corrected and sent on.
	for _, rec := range []*httptest.ResponseRecorder{
		do(bob, http.MethodGet, "/v1//files", "", ""),
		do(bob, http.MethodGet, "/v1/files//"+first, "", ""),
		do(bob, http.MethodDelete, "/v1/x/../files/"+first, "", ""),
		do(bob, http.MethodGet, "/user/balance/", "", ""),
		do(alice, http.MethodPost, "/v1/tools/tts/", "application/json", `{"text":"hi"}`),
		do(alice, http.MethodPost, "/v1/chat/completions/", "application/json", `{"model":"deepseek-flash","messages":[]}`),
	} {
		if rec.Code != http.StatusNotFound {
			t.Fatalf("misspelled path = %d %s", rec.Code, rec.Body.String())
		}
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("misspelled paths reached the upstream: %v", calls)
	}

	// Each user lists their own files only, from the registry.
	list := do(alice, http.MethodGet, "/v1/files", "", "")
	if got := gjson.GetBytes(list.Body.Bytes(), "data.#.id").String(); got != `["`+first+`","`+second+`"]` {
		t.Fatalf("own listing = %s", list.Body.String())
	}
	if gjson.GetBytes(list.Body.Bytes(), "data.0.purpose").String() != "text_recognition" || gjson.GetBytes(list.Body.Bytes(), "last_id").String() != second {
		t.Fatalf("own listing = %s", list.Body.String())
	}
	page := do(alice, http.MethodGet, "/files?order=desc&limit=1", "", "")
	if got := page.Body.String(); got != `{"object":"list","data":[`+strings.TrimSpace(gjson.GetBytes(list.Body.Bytes(), "data.1").Raw)+`],"first_id":"`+second+`","last_id":"`+second+`","has_more":true}` {
		t.Fatalf("paged listing = %s", got)
	}
	if got := do(alice, http.MethodGet, "/files?order=desc&after="+second, "", "").Body.String(); gjson.Get(got, "data.#.id").String() != `["`+first+`"]` || gjson.Get(got, "has_more").Bool() {
		t.Fatalf("second page = %s", got)
	}
	if got := do(bob, http.MethodGet, "/v1/files", "", "").Body.String(); got != `{"object":"list","data":[],"has_more":false}` {
		t.Fatalf("foreign listing = %s", got)
	}
	// A file is listed in the API format it was uploaded through.
	if got := do(alice, http.MethodGet, "/v1/files", "", "", "anthropic-beta", "files-api-2025-04-14").Body.String(); got != `{"data":[],"has_more":false}` {
		t.Fatalf("anthropic listing = %s", got)
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("listings reached the upstream: %v", calls)
	}

	// The owner's own retrieve and delete pass through to the holding account.
	if rec := do(alice, http.MethodGet, "/v1/files/"+first, "", ""); rec.Code != http.StatusOK || gjson.GetBytes(rec.Body.Bytes(), "id").String() != first {
		t.Fatalf("own retrieve = %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(alice, http.MethodDelete, "/v1/files/"+first, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("own delete = %d %s", rec.Code, rec.Body.String())
	}
	for _, call := range fake.seen() {
		if account(call) != home {
			t.Fatalf("own file request reached %s, want %s", call, home)
		}
	}
	if rec := chat(alice, first); rec.Code != http.StatusBadRequest {
		t.Fatalf("chat with a deleted file = %d", rec.Code)
	}

	// A pseudo model prices its own endpoint and nothing else: the tool path
	// keeps its tariff whatever model the caller names, a parsed upload is
	// billed in every spelling of the route, and no other route takes one.
	_ = drainUsage()
	fake.seen()
	if rec := do(alice, http.MethodPost, "/v1/tools/tts?model=deepseek-search", "application/json", `{"model":"deepseek-flash","text":"你好 xsi"}`); rec.Code != http.StatusOK {
		t.Fatalf("tts = %d %s", rec.Code, rec.Body.String())
	}
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	_ = writer.WriteField("purpose", "rich_layout_recognition")
	part, _ := writer.CreateFormFile("file", "doc.pdf")
	_, _ = part.Write([]byte("%PDF-1.4"))
	_ = writer.Close()
	if rec := do(alice, http.MethodPost, "/anthropic/v1/files?model=deepseek-flash", writer.FormDataContentType(), form.String(), "anthropic-beta", "files-api-2025-04-14"); rec.Code != http.StatusOK {
		t.Fatalf("anthropic-path upload = %d %s", rec.Code, rec.Body.String())
	}
	if calls := fake.seen(); len(calls) != 2 || account(calls[1]) != home || !strings.HasSuffix(calls[1], " /anthropic/v1/files") {
		t.Fatalf("tool and upload calls = %v, want the upload on %s", calls, home)
	}
	usages = drainUsage()
	if len(usages) != 2 || usages[0].YModel != "deepseek-tts" || usages[0].Prompt != 8 || usages[1].YModel != deepSeekFilesModel || usages[1].PageN != 3 {
		t.Fatalf("endpoint usages = %+v", usages)
	}
	// Nor may a model mapping put another tariff on an endpoint.
	alice.ModelMapper = models.ModelMapper{"deepseek-tts": "deepseek-flash", "cheap": "deepseek-ocr"}
	for _, rec := range []*httptest.ResponseRecorder{
		do(alice, http.MethodPost, "/v1/chat/completions", "application/json", `{"model":"deepseek-search","messages":[]}`),
		do(alice, http.MethodPost, "/v1/chat/completions", "application/json", `{"model":"deepseek-files","messages":[]}`),
		do(alice, http.MethodGet, "/v1/files?model=deepseek-ocr", "", ""),
		do(alice, http.MethodPost, "/v1/tools/tts", "application/json", `{"text":"hi"}`),
		do(alice, http.MethodPost, "/v1/chat/completions", "application/json", `{"model":"cheap","messages":[]}`),
	} {
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "is not available on this endpoint") {
			t.Fatalf("pseudo model on a foreign route = %d %s", rec.Code, rec.Body.String())
		}
	}
	if calls := fake.seen(); len(calls) != 0 {
		t.Fatalf("misused pseudo models reached the upstream: %v", calls)
	}

	// A group the user may no longer use is not reached through an old file,
	// neither by naming it nor by uploading next to it.
	alice.AllowLevels = models.LevelSet{4: {}}
	if rec := chat(alice, second); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("chat with a file in a revoked group = %d %s", rec.Code, rec.Body.String())
	}
	if key, _, _ := p.fileHomeKey(alice, videoJobTestClientKey); key != nil {
		t.Fatalf("home key in a revoked group = %d", key.ID)
	}
	alice.AllowLevels = models.LevelSet{7: {}}
	fake.seen()

	// Deleting the user forgets the registry and removes what is left upstream.
	p.purgeUserFiles(alice)
	deadline := time.Now().Add(5 * time.Second)
	for {
		fake.mu.Lock()
		left := len(fake.accounts[home])
		fake.mu.Unlock()
		if left == 0 && !mini.Exists("XAI:"+userFilesKey(alice.ID)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after the user was deleted: %d file(s) left upstream, registry present = %v", left, mini.Exists("XAI:"+userFilesKey(alice.ID)))
		}
		time.Sleep(10 * time.Millisecond)
	}
}
