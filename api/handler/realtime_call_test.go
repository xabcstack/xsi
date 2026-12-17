package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/repo"
)

func TestRealtimeCallPathAndIDValidation(t *testing.T) {
	for _, requestPath := range []string{"/realtime/calls", "/v1/realtime/calls"} {
		if !isRealtimeCallPath(requestPath) {
			t.Errorf("isRealtimeCallPath(%q) = false", requestPath)
		}
	}
	if !isRealtimeCallPath("/v1/v1/realtime/calls") {
		t.Error("duplicate v1 realtime calls path should be accepted")
	}
	for _, requestPath := range []string{"/realtime/calls/foo", "/live", "/v1/live", "/live/rtc_1", "/models"} {
		if isRealtimeCallPath(requestPath) {
			t.Errorf("isRealtimeCallPath(%q) = true", requestPath)
		}
	}
	for _, id := range []string{"rtc_123", "uuid-123"} {
		if !validRealtimeCallID(id) {
			t.Errorf("validRealtimeCallID(%q) = false", id)
		}
	}
	for _, id := range []string{"", "../x", "a/b", "a?b", "."} {
		if validRealtimeCallID(id) {
			t.Errorf("validRealtimeCallID(%q) = true", id)
		}
	}
}

func TestRealtimeCallIDFromSidebandURL(t *testing.T) {
	for requestPath, want := range map[string]string{
		"/v1/realtime?call_id=rtc_query": "rtc_query",
	} {
		r := httptest.NewRequest("GET", requestPath, nil)
		got, err := realtimeCallID(r)
		if err != nil || got != want {
			t.Fatalf("realtimeCallID(%s) = %q, %v; want %q", requestPath, got, err, want)
		}
	}
	for _, requestPath := range []string{
		"/v1/realtime?call_id=",
		"/v1/realtime?call_id=a/b",
		"/v1/realtime?call_id=one&call_id=two",
		"/v1/live/rtc_path?call_id=other",
		"/v1/realtime/calls?call_id=rtc_query",
	} {
		r := httptest.NewRequest("GET", requestPath, nil)
		if _, err := realtimeCallID(r); err == nil {
			t.Fatalf("realtimeCallID(%s) accepted an invalid sideband URL", requestPath)
		}
	}
}

func TestRealtimeBindingIsFirstWriterWins(t *testing.T) {
	mini := miniredis.RunT(t)
	oldRedis := conf.Redis
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	t.Cleanup(func() { conf.Redis = oldRedis })

	binding := realtimeCallBinding{
		UserID: 1, OwnerID: 1, KeyID: 2, Level: 1,
		CredentialFingerprint: "fingerprint", XModel: "gpt-realtime",
		YModel: "gpt-realtime", LimitModel: "gpt-realtime", UpstreamCallID: "call_upstream",
		FundingSource: "subscription",
		ExpiresAt:     time.Now().Add(time.Hour).Unix(),
	}
	if err := saveRealtimeBindingWithID(binding, "rtc_yai_test"); err != nil {
		t.Fatal(err)
	}
	binding.KeyID = 3
	if err := saveRealtimeBindingWithID(binding, "rtc_yai_test"); err == nil {
		t.Fatal("expected duplicate binding to be rejected")
	}
	loaded, err := loadRealtimeBinding("rtc_yai_test")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.KeyID != 2 || loaded.UpstreamCallID != "call_upstream" || loaded.LimitModel != "gpt-realtime" || loaded.FundingSource != "subscription" {
		t.Fatalf("binding was overwritten: %+v", loaded)
	}
}

func TestPrepareRealtimeCallPayloadRewritesNestedModel(t *testing.T) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	_ = writer.WriteField("sdp", "v=0")
	_ = writer.WriteField("session", `{"type":"realtime","model":"gpt-realtime-mini","audio":{"output":{"voice":"alloy"}}}`)
	_ = writer.Close()
	payload, err := parseRealtimeCallPayload(body.Bytes(), writer.FormDataContentType())
	if err != nil {
		t.Fatal(err)
	}
	encoded, contentType, err := payload.rewriteModel("gpt-realtime")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(contentType, "multipart/form-data;") {
		t.Fatalf("content type = %q", contentType)
	}
	if !bytes.Contains(encoded, []byte(`"model":"gpt-realtime"`)) {
		t.Fatalf("unexpected transformed payload: %s", encoded)
	}
}

func TestParseRealtimeJSONCallPayload(t *testing.T) {
	body := []byte(`{"sdp":"v=0","session":{"type":"realtime","model":"gpt-realtime"}}`)
	payload, err := parseRealtimeCallPayload(body, "application/json")
	if err != nil {
		t.Fatal(err)
	}
	if payload.model != "gpt-realtime" || payload.multipart {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	rewritten, _, err := payload.rewriteModel("gpt-realtime-mini")
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(rewritten, &decoded); err != nil {
		t.Fatal(err)
	}
	var session map[string]string
	if err := json.Unmarshal(decoded["session"], &session); err != nil {
		t.Fatal(err)
	}
	if session["model"] != "gpt-realtime-mini" {
		t.Fatalf("model was not rewritten: %s", rewritten)
	}
}

func TestRealtimePublicLocation(t *testing.T) {
	if got, want := realtimePublicLocation("rtc_yai_test"), "/v1/realtime/calls/rtc_yai_test"; got != want {
		t.Errorf("realtimePublicLocation() = %q, want %q", got, want)
	}
}

func TestRewriteRealtimeCallRequestReplacesInboundPathAndQuery(t *testing.T) {
	for _, tc := range []struct {
		provider string
		inbound  string
		want     string
	}{
		{"https://api.example/v1", "/v1/realtime/calls?model=gpt-realtime-1.5", "https://api.example/v1/realtime/calls?model=gpt-realtime-1.5"},
		{"https://api.example", "/realtime/calls?intent=quicksilver", "https://api.example/v1/realtime/calls?intent=quicksilver"},
		{"https://api.example/", "/v1/realtime/calls", "https://api.example/v1/realtime/calls"},
	} {
		provider, err := url.Parse(tc.provider)
		if err != nil {
			t.Fatal(err)
		}
		in := httptest.NewRequest("POST", tc.inbound, strings.NewReader("original"))
		in.Header.Set("Authorization", "Bearer sk-user")
		in.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		preq := &httputil.ProxyRequest{In: in, Out: in.Clone(in.Context())}

		rewriteRealtimeCallRequest(preq, provider, in.URL.Path, in.URL.RawQuery, "provider-secret", []byte(`{"sdp":"v=0"}`), "application/json")

		if got := preq.Out.URL.String(); got != tc.want {
			t.Errorf("provider %q inbound %q: outbound URL = %q, want %q", tc.provider, tc.inbound, got, tc.want)
		}
		if preq.Out.Host != provider.Host {
			t.Errorf("outbound Host = %q, want %q", preq.Out.Host, provider.Host)
		}
		if got := preq.Out.Header.Get("Authorization"); got != "Bearer provider-secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := preq.Out.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		body, _ := io.ReadAll(preq.Out.Body)
		if string(body) != `{"sdp":"v=0"}` || preq.Out.ContentLength != int64(len(body)) {
			t.Errorf("body = %q, ContentLength = %d", body, preq.Out.ContentLength)
		}
	}
}
