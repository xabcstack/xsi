package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"
)

const retryLifecycleTestTimeout = 2 * time.Second

type retryLifecycleRoundTripper func(*http.Request) (*http.Response, error)

func (f retryLifecycleRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type unfinishedRetryResponseBody struct {
	readStarted chan struct{}
	release     chan struct{}
	closed      chan struct{}
	readOnce    sync.Once
	closeOnce   sync.Once
}

func newUnfinishedRetryResponseBody() *unfinishedRetryResponseBody {
	return &unfinishedRetryResponseBody{
		readStarted: make(chan struct{}),
		release:     make(chan struct{}),
		closed:      make(chan struct{}),
	}
}

func (b *unfinishedRetryResponseBody) Read([]byte) (int, error) {
	b.readOnce.Do(func() { close(b.readStarted) })
	<-b.release
	return 0, io.EOF
}

func (b *unfinishedRetryResponseBody) Close() error {
	b.closeOnce.Do(func() {
		close(b.closed)
		close(b.release)
	})
	return nil
}

type retryLifecycleResult struct {
	resp *http.Response
	err  error
}

func installRetryLifecycleClient(t *testing.T, transport http.RoundTripper) {
	t.Helper()
	oldClient := conf.Client
	conf.Client = &http.Client{Transport: transport}
	t.Cleanup(func() {
		conf.Client = oldClient
	})
}

func newRetryLifecycleFailedResponse(ctx context.Context) *http.Response {
	req := httptest.NewRequest(http.MethodPost, "http://failed.example/v1/responses", nil)
	req.Header.Set("Content-Type", "application/json")
	data := &ContextData{OriginalPath: "/v1/responses"}
	req = req.WithContext(context.WithValue(ctx, contextDataKey, data))
	return &http.Response{Request: req}
}

func retryLifecycleKey() *models.Key {
	return &models.Key{
		Provider:  "http://retry.example",
		SecretKey: "retry-secret",
	}
}

func successfulRetryLifecycleResponse(req *http.Request, body io.ReadCloser) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     make(http.Header),
		Body:       body,
		Request:    req,
	}
}

func TestSendHTTPRequestReturnsWithoutBufferingUnfinishedResponse(t *testing.T) {
	body := newUnfinishedRetryResponseBody()
	installRetryLifecycleClient(t, retryLifecycleRoundTripper(func(req *http.Request) (*http.Response, error) {
		return successfulRetryLifecycleResponse(req, body), nil
	}))

	resultCh := make(chan retryLifecycleResult, 1)
	go func() {
		resp, err := (&ProxyHandler{}).sendHTTPRequest(
			newRetryLifecycleFailedResponse(context.Background()),
			retryLifecycleKey(),
			[]byte(`{"model":"gpt-5.6-sol","input":"hello"}`),
			"gpt-5.6-sol",
		)
		resultCh <- retryLifecycleResult{resp: resp, err: err}
	}()

	var result retryLifecycleResult
	select {
	case result = <-resultCh:
	case <-body.readStarted:
		_ = body.Close()
		select {
		case result = <-resultCh:
		case <-time.After(retryLifecycleTestTimeout):
			t.Fatal("sendHTTPRequest remained blocked after releasing the response body")
		}
		if result.resp != nil && result.resp.Body != nil {
			_ = result.resp.Body.Close()
		}
		t.Fatal("sendHTTPRequest read the unfinished response body before returning")
	case <-time.After(retryLifecycleTestTimeout):
		_ = body.Close()
		t.Fatal("sendHTTPRequest did not return after receiving response headers")
	}

	if result.err != nil {
		_ = body.Close()
		t.Fatalf("sendHTTPRequest() error = %v", result.err)
	}
	if result.resp == nil || result.resp.Body == nil {
		_ = body.Close()
		t.Fatal("sendHTTPRequest() returned no response body")
	}
	select {
	case <-body.readStarted:
		_ = result.resp.Body.Close()
		t.Fatal("sendHTTPRequest consumed the response body before handoff")
	default:
	}
	if err := result.resp.Body.Close(); err != nil {
		t.Fatalf("close response body: %v", err)
	}
}

func TestSendHTTPRequestKeepsRetryContextUntilResponseBodyClose(t *testing.T) {
	body := newUnfinishedRetryResponseBody()
	requestSeen := make(chan *http.Request, 1)
	installRetryLifecycleClient(t, retryLifecycleRoundTripper(func(req *http.Request) (*http.Response, error) {
		requestSeen <- req
		return successfulRetryLifecycleResponse(req, body), nil
	}))

	resp, err := (&ProxyHandler{}).sendHTTPRequest(
		newRetryLifecycleFailedResponse(context.Background()),
		retryLifecycleKey(),
		[]byte(`{"model":"gpt-5.6-sol","input":"hello"}`),
		"gpt-5.6-sol",
	)
	if err != nil {
		_ = body.Close()
		t.Fatalf("sendHTTPRequest() error = %v", err)
	}
	if resp == nil || resp.Body == nil {
		_ = body.Close()
		t.Fatal("sendHTTPRequest() returned no response body")
	}

	var retryReq *http.Request
	select {
	case retryReq = <-requestSeen:
	case <-time.After(retryLifecycleTestTimeout):
		_ = resp.Body.Close()
		t.Fatal("retry transport did not receive a request")
	}
	select {
	case <-retryReq.Context().Done():
		_ = resp.Body.Close()
		t.Fatalf("retry context ended before response body close: %v", retryReq.Context().Err())
	default:
	}

	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close response body: %v", err)
	}
	select {
	case <-retryReq.Context().Done():
		if !errors.Is(retryReq.Context().Err(), context.Canceled) {
			t.Fatalf("retry context error = %v, want context canceled", retryReq.Context().Err())
		}
	case <-time.After(retryLifecycleTestTimeout):
		t.Fatal("closing the response body did not release the retry context")
	}
	select {
	case <-body.closed:
	default:
		t.Fatal("closing the wrapped response body did not close the upstream body")
	}
}

func TestSendHTTPRequestCancelsUpstreamWhenInboundRequestIsCanceled(t *testing.T) {
	requestSeen := make(chan *http.Request, 1)
	installRetryLifecycleClient(t, retryLifecycleRoundTripper(func(req *http.Request) (*http.Response, error) {
		requestSeen <- req
		<-req.Context().Done()
		return nil, req.Context().Err()
	}))

	inboundCtx, cancelInbound := context.WithCancel(context.Background())
	t.Cleanup(cancelInbound)
	resultCh := make(chan retryLifecycleResult, 1)
	go func() {
		resp, err := (&ProxyHandler{}).sendHTTPRequest(
			newRetryLifecycleFailedResponse(inboundCtx),
			retryLifecycleKey(),
			[]byte(`{"model":"gpt-5.6-sol","input":"hello"}`),
			"gpt-5.6-sol",
		)
		resultCh <- retryLifecycleResult{resp: resp, err: err}
	}()

	var retryReq *http.Request
	select {
	case retryReq = <-requestSeen:
	case <-time.After(retryLifecycleTestTimeout):
		cancelInbound()
		t.Fatal("retry transport did not receive a request")
	}
	select {
	case <-retryReq.Context().Done():
		t.Fatalf("retry context ended before inbound cancellation: %v", retryReq.Context().Err())
	default:
	}

	cancelInbound()
	select {
	case <-retryReq.Context().Done():
		if !errors.Is(retryReq.Context().Err(), context.Canceled) {
			t.Fatalf("retry context error = %v, want context canceled", retryReq.Context().Err())
		}
	case <-time.After(retryLifecycleTestTimeout):
		t.Fatal("inbound cancellation did not reach the upstream retry request")
	}

	select {
	case result := <-resultCh:
		if result.resp != nil {
			t.Fatalf("sendHTTPRequest() response = %#v, want nil after cancellation", result.resp)
		}
		if !errors.Is(result.err, context.Canceled) {
			t.Fatalf("sendHTTPRequest() error = %v, want context canceled", result.err)
		}
	case <-time.After(retryLifecycleTestTimeout):
		t.Fatal("sendHTTPRequest did not return after inbound cancellation")
	}
}
