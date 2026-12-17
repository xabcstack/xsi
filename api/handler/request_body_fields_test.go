package handler

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/repo"

	"github.com/alicebob/miniredis/v2"
)

// One pass must give what the per-field lookups gave before it.
func TestScanRequestBodyFieldsMatchesFieldLookups(t *testing.T) {
	for _, body := range []string{
		``,
		`{"messages":[{"role":"user","model":"inner"}],"model":"outer","stream":true}`,
		`{"model":"first","model":"second","stream":true,"stream":false}`,
		`{"stream":"true","prompt_cache_key":"  pc_1  ","speed":" FAST "}`,
		`{"stream":1,"service_tier":"priority"}`,
		`{"speed":"turbo","service_tier":"flex"}`,
		`{"speed":"standard","service_tier":"priority"}`,
		`{"model":"escaped-key","prompt_cache_key":42}`,
		`{""A"""model"0000`,
	} {
		b := []byte(body)
		want := requestBodyFields{
			scanned:        true,
			model:          gjson.GetBytes(b, "model").String(),
			stream:         gjson.GetBytes(b, "stream").Bool(),
			promptCacheKey: strings.TrimSpace(gjson.GetBytes(b, "prompt_cache_key").String()),
			speed:          requestedSpeedFromBody(b),
		}
		got := scanRequestBodyFields(b)
		got.ambiguous = false // repeated fields are refused by processBody, tested below
		if got != want {
			t.Fatalf("scanRequestBodyFields(%q) = %+v, want %+v", body, got, want)
		}
	}
}

func TestScanRequestBodyFieldsDoesNotAliasBody(t *testing.T) {
	body := []byte(`{"model":"gpt-x","prompt_cache_key":"pc"}`)
	fields := scanRequestBodyFields(body)
	for i := range body {
		body[i] = 'z'
	}
	if fields.model != "gpt-x" || fields.promptCacheKey != "pc" {
		t.Fatalf("fields changed with the body: %+v", fields)
	}
}

func TestRequestedSpeedReusesScan(t *testing.T) {
	body := []byte(`{"service_tier":"priority"}`)
	if got := scanRequestBodyFields(body).requestedSpeed(nil); got != billingSpeedFast {
		t.Fatalf("scanned requestedSpeed = %q, want %q", got, billingSpeedFast)
	}
	if got := (requestBodyFields{}).requestedSpeed(body); got != billingSpeedFast {
		t.Fatalf("unscanned requestedSpeed = %q, want %q", got, billingSpeedFast)
	}
}

// Media types are case-insensitive. A Content-Type the proxy did not recognise
// left the model unread: access control saw no model and billing fell back to
// a flat fee, while the upstream still served the model in the body.
func TestProcessBodyReadsModelForAnyMediaTypeCase(t *testing.T) {
	useUsageRedisForTest(t, repo.NewRedisClient(miniredis.RunT(t).Addr(), "", 0))

	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	if err := writer.WriteField("model", "gpt-image-2"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	multipartType := strings.Replace(writer.FormDataContentType(), "multipart/form-data", "Multipart/Form-Data", 1)

	for _, tc := range []struct {
		path, contentType, body, model string
		stream                         bool
	}{
		{"/v1/chat/completions", "Application/JSON", `{"model":"gpt-expensive","stream":true}`, "gpt-expensive", true},
		{"/v1/chat/completions", " application/json; charset=utf-8", `{"model":"gpt-expensive"}`, "gpt-expensive", false},
		{"/v1/chat/completions", `application/json; Charset="UTF-8"`, `{"model":"gpt-expensive"}`, "gpt-expensive", false},
		{"/v1/chat/completions", `application/json; profile="https://example.test/s;charset=iso-8859-1"; charset=utf-8`, `{"model":"gpt-expensive"}`, "gpt-expensive", false},
		{"/v1/images/edits", multipartType, form.String(), "gpt-image-2", false},
		// A JSON body is read whatever Content-Type the caller declares.
		{"/v1/chat/completions", "text/plain", `{"model":"gpt-expensive","stream":true}`, "gpt-expensive", true},
		{"/v1/chat/completions", "application/octet-stream", `{"model":"gpt-expensive"}`, "gpt-expensive", false},
		{"/v1/chat/completions", "", ` {"model":"gpt-expensive"}`, "gpt-expensive", false},
		{"/v1/chat/completions", "text/plain", "{\"model\":\"gpt-expensive\"}\n{}\n", "gpt-expensive", false},
		{"/v1/chat/completions", "text/plain", "\xef\xbb\xbf{\"model\":\"gpt-expensive\"}", "gpt-expensive", false},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.contentType)
		_, xModel, yModel, stream, _, err := (&ProxyHandler{}).processBody(req, &models.User{}, 1, &conf.OwnerConfig{})
		if err != nil {
			t.Fatalf("processBody(%q): %v", tc.contentType, err)
		}
		if xModel != tc.model || stream != tc.stream {
			t.Fatalf("processBody(%q) = model %q stream %v, want %q %v", tc.contentType, xModel, stream, tc.model, tc.stream)
		}
		restricted := &models.User{AllowModels: models.AllowSet{"gpt-cheap": struct{}{}}}
		if allowed, _, _, _ := modelAclWithConfig(restricted, xModel, yModel, &ProxyHandler{}, nil, &conf.OwnerConfig{}); allowed {
			t.Fatalf("model %q passed an allow list without it (Content-Type %q)", xModel, tc.contentType)
		}
	}

	// A body naming a field twice, in any letter case, is refused: decoders
	// disagree on which occurrence wins.
	for _, body := range []string{`{"model":"","model":"gpt-expensive"}`, `{"model":"","MODEL":"gpt-expensive"}`, `{"stream":false,"Stream":true,"model":"gpt-cheap"}`} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if _, _, _, _, _, err := (&ProxyHandler{}).processBody(req, &models.User{}, 1, &conf.OwnerConfig{}); !errors.Is(err, errAmbiguousRequestBody) {
			t.Fatalf("processBody(%s) error = %v, want %v", body, err, errAmbiguousRequestBody)
		}
	}

	// A body the proxy cannot read as UTF-8 is refused: some decoders read
	// UTF-16 and UTF-32 or honour a charset parameter.
	wide := func(bom string, width int, big bool) string {
		out := []byte(bom)
		for _, c := range []byte(`{"model":"gpt-expensive"}`) {
			unit := make([]byte, width)
			if big {
				unit[width-1] = c
			} else {
				unit[0] = c
			}
			out = append(out, unit...)
		}
		return string(out)
	}
	for _, tc := range []struct{ contentType, body string }{
		{"application/json", wide("\xff\xfe", 2, false)},
		{"text/plain", wide("", 2, true)},
		{"application/json", wide("", 4, false)},
		{"application/json", wide("\x00\x00\xfe\xff", 4, true)},
		{"application/json; charset=utf-7", `{"model":"gpt-cheap"}`},
		{"application/json; charset=utf-8; charset=utf-7", `{"model":"gpt-cheap"}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.contentType)
		if _, _, _, _, _, err := (&ProxyHandler{}).processBody(req, &models.User{}, 1, &conf.OwnerConfig{}); !errors.Is(err, errUnreadableRequestBody) {
			t.Fatalf("processBody(%q, %q) error = %v, want %v", tc.contentType, tc.body, err, errUnreadableRequestBody)
		}
	}

	// Ordinary uploads are not JSON and pass unchanged.
	for _, tc := range []struct{ path, contentType, body string }{
		{"/upload/v1beta/files", "image/png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"},
		{"/upload/v1beta/files", "text/plain", "plain text {not json"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.contentType)
		if body, _, _, _, _, err := (&ProxyHandler{}).processBody(req, &models.User{}, 1, &conf.OwnerConfig{}); err != nil || string(body) != tc.body {
			t.Fatalf("processBody(%q, %q): err %v, body %q; want it forwarded unchanged", tc.path, tc.contentType, err, body)
		}
	}
}
