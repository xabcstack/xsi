package handler

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

func TestRequestContentLengthExceedsLimit(t *testing.T) {
	tests := []struct {
		name   string
		method string
		length int64
		limit  int64
		want   bool
	}{
		{name: "post over limit", method: http.MethodPost, length: 11, limit: 10, want: true},
		{name: "post at limit", method: http.MethodPost, length: 10, limit: 10},
		{name: "chunked deferred to reader", method: http.MethodPost, length: -1, limit: 10},
		{name: "disabled", method: http.MethodPost, length: 11, limit: 0},
		{name: "get excluded", method: http.MethodGet, length: 11, limit: 10},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/v1/responses", http.NoBody)
			req.ContentLength = tt.length
			if got := requestContentLengthExceedsLimit(req, tt.limit); got != tt.want {
				t.Fatalf("requestContentLengthExceedsLimit() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReadRequestBodyEnforcesDecodedLimit(t *testing.T) {
	payload := strings.Repeat("decoded-body", 8)
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := zw.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	decoded, _, err := newDecodedBodyReader(bytes.NewReader(compressed.Bytes()), "gzip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readBoundedRequestBody(decoded, int64(len(payload)-1), 0); !errors.Is(err, errRequestBodyTooLarge) {
		t.Fatalf("readBoundedRequestBody() error = %v, want %v", err, errRequestBodyTooLarge)
	}

	decoded, _, err = newDecodedBodyReader(bytes.NewReader(compressed.Bytes()), "gzip")
	if err != nil {
		t.Fatal(err)
	}
	got, err := readBoundedRequestBody(decoded, int64(len(payload)), 0)
	if err != nil {
		t.Fatalf("readBoundedRequestBody() at exact limit: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("decoded body mismatch: got %d bytes, want %d", len(got), len(payload))
	}
}

func TestReadRequestBodyZeroDisablesLimit(t *testing.T) {
	const body = "unbounded"
	got, err := readBoundedRequestBody(strings.NewReader(body), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != body {
		t.Fatalf("body = %q, want %q", got, body)
	}
}

// The declared length only sizes the first buffer: whatever it claims, the
// body read is the body sent, the limit still holds, and a large claim does
// not reserve its size up front.
func TestReadRequestBodyTreatsDeclaredLengthAsAHint(t *testing.T) {
	body := strings.Repeat("x", 300<<10)
	for _, hint := range []int64{1, int64(len(body)) - 1, int64(len(body)), int64(len(body)) + 1, 1 << 40} {
		got, err := readBoundedRequestBody(strings.NewReader(body), int64(len(body)), hint)
		if err != nil || string(got) != body {
			t.Fatalf("hint %d: read %d bytes, err %v; want the %d bytes sent", hint, len(got), err, len(body))
		}
		if _, err := readBoundedRequestBody(strings.NewReader(body), int64(len(body))-1, hint); !errors.Is(err, errRequestBodyTooLarge) {
			t.Fatalf("hint %d: error = %v over the limit, want %v", hint, err, errRequestBodyTooLarge)
		}
	}

	got, err := readBoundedRequestBody(strings.NewReader("tiny"), 0, 1<<40)
	if err != nil || string(got) != "tiny" {
		t.Fatalf("read %q, err %v", got, err)
	}
	if cap(got) > requestBodyPresizeLimit+bytes.MinRead {
		t.Fatalf("a claimed length of 1 TiB reserved %d bytes", cap(got))
	}

	allocs := testing.AllocsPerRun(20, func() {
		if _, err := readBoundedRequestBody(strings.NewReader(body), 0, int64(len(body))); err != nil {
			t.Fatal(err)
		}
	})
	// The buffer, its bytes.Buffer header and the strings.Reader.
	if allocs > 3 {
		t.Fatalf("reading a body of known length took %.0f allocations, want at most 3", allocs)
	}
}

// A body that is abandoned before its end, as one over the size limit is, has
// to release its zstd decoder: the decoder runs goroutines until it is closed.
func TestAbandonedZstdRequestBodyReleasesItsDecoder(t *testing.T) {
	var compressed bytes.Buffer
	encoder, err := zstd.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := encoder.Write(bytes.Repeat([]byte("request body "), 1<<16)); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Close(); err != nil {
		t.Fatal(err)
	}

	before := runtime.NumGoroutine()
	for i := 0; i < 50; i++ {
		reader, decoded, err := newDecodedBodyReader(bytes.NewReader(compressed.Bytes()), "zstd")
		if err != nil || !decoded {
			t.Fatalf("newDecodedBodyReader: decoded %t, err %v", decoded, err)
		}
		if _, err := readBoundedRequestBody(reader, 1024, 0); !errors.Is(err, errRequestBodyTooLarge) {
			t.Fatalf("error = %v, want %v", err, errRequestBodyTooLarge)
		}
		closer, ok := reader.(io.Closer)
		if !ok {
			t.Fatal("the zstd body reader cannot be closed")
		}
		closer.Close()
	}

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before+5 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if leaked := runtime.NumGoroutine() - before; leaked > 5 {
		t.Fatalf("%d goroutines left behind by 50 abandoned zstd bodies", leaked)
	}
}

// Ten bytes of zstd can declare a window the decoder reserves up front. Only
// the 8 MB that RFC 9659 allows the zstd content coding is accepted.
func TestReadRequestBodyRejectsZstdWindowAbove8MB(t *testing.T) {
	for _, tt := range []struct {
		windowLog byte
		want      error
	}{{23, nil}, {24, zstd.ErrWindowSizeExceeded}} {
		// Frame header with only a window descriptor, then one last RLE block
		// repeating 'x' 16 times.
		frame := []byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, (tt.windowLog - 10) << 3, 0x83, 0x00, 0x00, 'x'}
		reader, _, err := newDecodedBodyReader(bytes.NewReader(frame), "zstd")
		if err != nil {
			t.Fatal(err)
		}
		got, err := readBoundedRequestBody(reader, 1024, 0)
		reader.(io.Closer).Close()
		if !errors.Is(err, tt.want) {
			t.Fatalf("window 1<<%d: error = %v, want %v", tt.windowLog, err, tt.want)
		}
		if err == nil && string(got) != strings.Repeat("x", 16) {
			t.Fatalf("window 1<<%d: decoded %q", tt.windowLog, got)
		}
	}
}
