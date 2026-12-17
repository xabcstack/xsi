package handler

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"testing"

	"xsi/pkg/gjson"
)

// A masked error body is plain JSON even when the upstream error arrived
// gzip-encoded; keeping Content-Encoding broke decoding on the client.
func TestMaskErrorResponseDropsUpstreamEncoding(t *testing.T) {
	var upstream bytes.Buffer
	gz := gzip.NewWriter(&upstream)
	_, _ = gz.Write([]byte(`{"error":{"message":"provider detail"}}`))
	_ = gz.Close()

	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Encoding": {"gzip"}, "Content-Type": {"application/json"}},
		Body:       io.NopCloser(&upstream),
	}
	(&ProxyHandler{}).maskErrorResponse(resp)

	if got := resp.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("Content-Encoding = %q, want none", got)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if msg := gjson.GetBytes(body, "error.message").String(); msg != maskedErrorMessage {
		t.Fatalf("masked body = %s", body)
	}
}
