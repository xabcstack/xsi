package handler

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"xsi/conf"
	"xsi/models"
	"xsi/repo"
)

// failingResponseWriter reproduces a client that disappears mid-stream: the
// first body write fails, which makes ReverseProxy panic with ErrAbortHandler.
type failingResponseWriter struct {
	header http.Header
	status int
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("client went away")
}

func (w *failingResponseWriter) WriteHeader(statusCode int) { w.status = statusCode }

func TestServeThenSettleRunsSettleExactlyOnceOnNormalReturn(t *testing.T) {
	t.Parallel()

	settled, aborted := 0, true
	serveThenSettle(func() {}, func(a bool) { settled, aborted = settled+1, a })
	if settled != 1 || aborted {
		t.Fatalf("settle ran %d times with aborted=%t, want once and not aborted", settled, aborted)
	}
}

func TestServeThenSettleSettlesBeforeRepanickingErrAbortHandler(t *testing.T) {
	t.Parallel()

	settled, aborted := 0, false
	defer func() {
		recovered := recover()
		if recovered == nil {
			t.Fatal("ErrAbortHandler was swallowed; net/http must still see it")
		}
		if err, ok := recovered.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
			t.Fatalf("re-raised %v, want http.ErrAbortHandler", recovered)
		}
		if settled != 1 || !aborted {
			t.Fatalf("settle ran %d times with aborted=%t before the re-panic, want once and aborted", settled, aborted)
		}
	}()

	serveThenSettle(func() { panic(http.ErrAbortHandler) }, func(a bool) { settled, aborted = settled+1, a })
}

func TestServeThenSettleSettlesBeforeRepanickingUnknownPanics(t *testing.T) {
	t.Parallel()

	settled, aborted := 0, true
	defer func() {
		recovered := recover()
		if got, ok := recovered.(string); !ok || got != "boom" {
			t.Fatalf("re-raised %v, want \"boom\"", recovered)
		}
		if settled != 1 || aborted {
			t.Fatalf("settle ran %d times with aborted=%t, want once and not as an aborted response", settled, aborted)
		}
	}()

	serveThenSettle(func() { panic("boom") }, func(a bool) { settled, aborted = settled+1, a })
}

// End to end through a real ReverseProxy: a mid-stream client failure must
// still reach settlement. Without http.ServerContextKey the stdlib suppresses
// the panic and the test would pass without exercising the recovery path.
func TestServeThenSettleReachesSettlementWhenProxyCopyAborts(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("url.Parse() error = %v", err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = upstreamURL.Scheme
			pr.Out.URL.Host = upstreamURL.Host
		},
	}

	req := httptest.NewRequest(http.MethodPost, "https://gateway.example.com/v1/responses", strings.NewReader("{}"))
	req = req.WithContext(context.WithValue(req.Context(), http.ServerContextKey, &http.Server{}))
	rw := &failingResponseWriter{}

	settled := 0
	func() {
		defer func() {
			recovered := recover()
			if err, ok := recovered.(error); !ok || !errors.Is(err, http.ErrAbortHandler) {
				t.Fatalf("expected ErrAbortHandler to be re-raised after settlement, got %v", recovered)
			}
		}()
		serveThenSettle(func() { proxy.ServeHTTP(rw, req) }, func(bool) { settled++ })
	}()

	if settled != 1 {
		t.Fatalf("settle ran %d times, want 1", settled)
	}
}

// clientRecorder tells the test when the proxied response headers and the
// first of its body have reached the client side, and can play a client that
// stopped reading.
type clientRecorder struct {
	*httptest.ResponseRecorder
	headersOnce, bodyOnce sync.Once
	headers, body         chan struct{}
	deaf                  bool
}

func newClientRecorder(deaf bool) *clientRecorder {
	return &clientRecorder{ResponseRecorder: httptest.NewRecorder(), headers: make(chan struct{}), body: make(chan struct{}), deaf: deaf}
}

func (w *clientRecorder) WriteHeader(statusCode int) {
	w.ResponseRecorder.WriteHeader(statusCode)
	w.headersOnce.Do(func() { close(w.headers) })
}

func (w *clientRecorder) Write(b []byte) (int, error) {
	if w.deaf {
		return 0, errors.New("client went away")
	}
	n, err := w.ResponseRecorder.Write(b)
	w.bodyOnce.Do(func() { close(w.body) })
	return n, err
}

// Only a request that was cancelled, and failed because of that, is put down to
// its client.
func TestProxyErrorHandlerBlamesTheClientOnlyForItsOwnCancel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancelled bool
		err       error
		status    int
	}{
		{"cancelled, and failed by it", true, context.Canceled, statusClientClosedRequest},
		{"cancelled after the upstream failed", true, io.ErrUnexpectedEOF, http.StatusBadGateway},
		{"live, something of the gateway's own was cancelled", false, context.Canceled, http.StatusBadGateway},
	} {
		data := &ContextData{}
		ctx, cancel := context.WithCancel(context.WithValue(context.Background(), contextDataKey, data))
		if tc.cancelled {
			cancel()
		}
		rec := httptest.NewRecorder()
		proxyErrorHandler(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx), tc.err)
		cancel()
		if clientGone := tc.status == statusClientClosedRequest; rec.Code != tc.status || data.ClientGone != clientGone {
			t.Errorf("%s: status %d, ClientGone=%t; want %d, %t", tc.name, rec.Code, data.ClientGone, tc.status, clientGone)
		}
	}
}

// A client that leaves is not an upstream fault, and what it left behind is
// still settled. Gone before the response headers, the request ends as 499 and
// stays out of failover whatever the status lists hold, unlike an upstream
// that fails by itself. Gone after them with nothing received yet, the cut
// stream is billed its input. A stream that delivered anything, or that the
// upstream ended by itself, is judged on what it delivered.
func TestClientGoneIsNeitherAnUpstreamFailureNorFree(t *testing.T) {
	loadTestPricing(t)
	mini := miniredis.RunT(t)
	oldRedis, oldOwnerConfigs, oldNoRetryStatus, oldStatusCodes := conf.Redis, conf.OwnerConfigs, conf.NoRetryStatus, conf.StatusCodes
	conf.Redis = repo.NewRedisClient(mini.Addr(), "", 0)
	conf.OwnerConfigs = conf.InitOwnerConfigManagerWithOptions(conf.Redis, false)
	// Status lists under which a 499 would count as a failure and sleep a key.
	conf.NoRetryStatus = map[int]bool{}
	conf.StatusCodes = []int{statusClientClosedRequest}
	t.Cleanup(func() {
		conf.Redis, conf.OwnerConfigs, conf.NoRetryStatus, conf.StatusCodes = oldRedis, oldOwnerConfigs, oldNoRetryStatus, oldStatusCodes
	})

	const model = "gpt-6.2-sol"
	body := `{"model":"` + model + `","stream":true,"messages":[{"role":"user","content":"` + strings.Repeat("x", 400) + `"}]}`
	for i, tc := range []struct {
		name string
		// The upstream drops the connection, or answers, sends stream, and
		// then ends the stream or waits. When it waits, the client leaves; a
		// deaf client is one whose connection takes no more.
		drop, answer, end, deaf bool
		stream                  string
		status                  int
		failures                int
		aborted                 bool
		source, reason          string // of the usage record, empty for none
		prompt                  float64
	}{
		{name: "client gone before the response headers", status: statusClientClosedRequest},
		{name: "upstream drops the connection", drop: true, status: http.StatusBadGateway, failures: 1},
		{name: "client gone before anything arrived", answer: true, status: http.StatusOK, aborted: true,
			source: usageSourceEstimated, reason: "stream_interrupted", prompt: 100},
		{name: "client gone after keep-alives only", answer: true, stream: ": keep-alive\n\n", status: http.StatusOK, aborted: true,
			source: usageSourceUnavailable, reason: "no_model_response"},
		{name: "upstream ends an empty stream", answer: true, end: true, status: http.StatusOK,
			source: usageSourceUnavailable, reason: "no_model_response"},
		{name: "client gone as an empty stream completes", answer: true, stream: "data: [DONE]\n\n", end: true, deaf: true, status: http.StatusOK, aborted: true,
			source: usageSourceUnavailable, reason: "no_model_response"},
		{name: "client gone as a stream without model work ends", answer: true, stream: "data: {\"type\":\"ping\"}\n\n", end: true, deaf: true, status: http.StatusOK, aborted: true,
			source: usageSourceUnavailable, reason: "no_model_response"},
	} {
		reached := make(chan struct{})
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if tc.drop {
				panic(http.ErrAbortHandler)
			}
			if tc.answer {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
			}
			if tc.stream != "" {
				_, _ = io.WriteString(w, tc.stream)
				w.(http.Flusher).Flush()
			}
			if tc.end {
				return
			}
			close(reached)
			<-r.Context().Done()
		}))
		t.Cleanup(upstream.Close)

		// Failures are counted per owner and model, for the life of the process.
		ownerID := uint(9301 + i)
		failureKey := ownerModelKey{OID: ownerID, XModel: model}
		forgetFailures := func() {
			MuK.Lock()
			delete(modelCancelCount, failureKey)
			delete(modelCancelTime, failureKey)
			MuK.Unlock()
		}
		forgetFailures()
		t.Cleanup(forgetFailures)
		p := newVideoJobTestProxy(t, ownerID,
			&models.Key{ID: 9311, OID: ownerID, Level: 7, Provider: "http://api.openai.com", SecretKey: "upstream-key-a", Status: true},
			&models.Key{ID: 9312, OID: ownerID, Level: 7, Provider: "http://api.openai.com", SecretKey: "upstream-key-b", Status: true})
		p.usageChan = make(chan Usage, 1)
		transport := conf.Transport.Clone()
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		}
		t.Cleanup(transport.CloseIdleConnections)
		p.proxyPool = NewProxyPool(transport)
		installRetryLifecycleClient(t, transport)
		user := newVideoJobTestUser(9321, ownerID, 7)
		user.Rates, user.Factor = 1, 1
		p.userCache.Store(uint(9321), user)

		// ReverseProxy only aborts a broken copy under a real server.
		ctx, clientLeaves := context.WithCancel(context.WithValue(context.Background(), http.ServerContextKey, &http.Server{}))
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		rec := newClientRecorder(tc.deaf)
		done, exited := make(chan any, 1), make(chan struct{})
		go func() {
			defer close(exited)
			defer func() { done <- recover() }()
			p.handleProxyResponse(rec, req, videoJobTestClientKey, "Authorization", user, 1, time.Now(), nil)
		}()
		// However the case ends, nothing of it may outlive the fixtures above.
		t.Cleanup(func() {
			clientLeaves()
			<-exited
			p.asyncUsageWG.Wait()
		})
		if !tc.drop && !tc.end {
			waitFor := reached
			switch {
			case tc.stream != "":
				waitFor = rec.body
			case tc.answer:
				waitFor = rec.headers
			}
			select {
			case <-waitFor:
			case <-time.After(5 * time.Second):
				t.Fatalf("%s: the request did not get that far", tc.name)
			}
			clientLeaves()
		}
		select {
		case recovered := <-done:
			// The only panic to come out is the re-raised abort of the response.
			if aborted := recovered == http.ErrAbortHandler; aborted != tc.aborted || (recovered != nil && !aborted) {
				t.Fatalf("%s: handler ended with panic %v, want aborted=%t", tc.name, recovered, tc.aborted)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: the handler did not return", tc.name)
		}
		p.asyncUsageWG.Wait()

		MuK.Lock()
		failures := modelCancelCount[failureKey]
		MuK.Unlock()
		p.timersMu.Lock()
		asleep := len(p.sleepingKeys)
		p.timersMu.Unlock()
		if rec.Code != tc.status || failures != tc.failures || asleep != 0 {
			t.Fatalf("%s: status %d with %d model failures and %d keys asleep, want %d with %d and none",
				tc.name, rec.Code, failures, asleep, tc.status, tc.failures)
		}
		select {
		case usage := <-p.usageChan:
			if tc.source == "" || usage.UsageSource != tc.source || usage.FallbackReason != tc.reason || usage.Prompt != tc.prompt || usage.Completion != 0 {
				t.Fatalf("%s: settled as %s/%s with %v input and %v output tokens, want %q/%q with %v and none",
					tc.name, usage.UsageSource, usage.FallbackReason, usage.Prompt, usage.Completion, tc.source, tc.reason, tc.prompt)
			}
		default:
			if tc.source != "" {
				t.Fatalf("%s: no usage record, want %s/%s", tc.name, tc.source, tc.reason)
			}
		}
	}
}
