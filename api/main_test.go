package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"

	"xsi/conf"
)

type lifecycleServer struct {
	stopped chan struct{}
}

func (s lifecycleServer) ListenAndServe() error {
	<-s.stopped
	return http.ErrServerClosed
}

func (s lifecycleServer) Shutdown(context.Context) error { return s.Close() }
func (s lifecycleServer) Close() error {
	close(s.stopped)
	return nil
}

func TestServeUntilShutdownCheckpointsAndWaitsForTermination(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, terminate := context.WithCancel(t.Context())
		defer terminate()
		hup := make(chan os.Signal, 1)
		server := lifecycleServer{stopped: make(chan struct{})}
		done := make(chan error, 1)
		var checkpointed, restored, finalized bool
		hooks := serverLifecycleHooks{
			checkpoint: func(context.Context) error {
				checkpointed = true
				return nil
			},
			restoreSignals: func() { restored = true },
			finalize: func(_ context.Context, graceful bool) error {
				finalized = graceful && restored
				return nil
			},
		}
		go func() {
			done <- serveUntilShutdown(ctx, hup, server, httpShutdownTimeout, finalFlushTimeout, hupCheckpointTimeout, hooks)
		}()

		hup <- syscall.SIGHUP
		synctest.Wait()
		if !checkpointed || restored || finalized {
			t.Fatalf("SIGHUP: checkpointed=%t restored=%t finalized=%t", checkpointed, restored, finalized)
		}
		terminate()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !finalized {
			t.Fatal("expected restored signal handling and graceful final checkpoint")
		}
	})
}

func TestHealthzAdvertisesSubscriptionLevelCASCapability(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/healthz", nil)

	healthz(recorder, request)

	if recorder.Code != 200 || recorder.Body.String() != "OK" {
		t.Fatalf("healthz response = %d %q", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("X-YAI-Capabilities"); got != "system-subscription-level-cas-v1" {
		t.Fatalf("healthz capability = %q", got)
	}
}

func TestLlmsTxtIsServedWithoutAKey(t *testing.T) {
	recorder := httptest.NewRecorder()
	llmsTxt(recorder, httptest.NewRequest("GET", "/llms.txt", nil))

	body := recorder.Body.String()
	if recorder.Code != 200 || !strings.HasPrefix(body, "# XSI\n") {
		t.Fatalf("llms.txt response = %d %.40q", recorder.Code, body)
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Fatalf("llms.txt content type = %q", got)
	}
	for _, section := range []string{"\n## 中文\n", "\n## English\n"} {
		if !strings.Contains(body, section) {
			t.Fatalf("llms.txt has no section %q", section)
		}
	}

	recorder = httptest.NewRecorder()
	llmsTxt(recorder, httptest.NewRequest("POST", "/llms.txt", nil))
	if recorder.Code != 405 {
		t.Fatalf("POST /llms.txt = %d", recorder.Code)
	}
}

// The note describes what any tenant can do. What only the platform's root
// account can do, and rotating a key, are left out of it on purpose.
func TestLlmsTxtLeavesOutRootAndKeyRotation(t *testing.T) {
	text := strings.ToLower(string(llmsText))
	for _, word := range []string{"root", "/x-self", "rotate", "轮换", "轮转", "signup_", "/x-notify"} {
		if strings.Contains(text, word) {
			t.Errorf("llms.txt mentions %q", word)
		}
	}
}

type countingReader struct {
	io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += n
	return n, err
}

// /x-sign needs no key and decodes its JSON body whole, so it has to stop
// reading at its limit whatever the client sends.
func TestSignRouteBoundsRequestBody(t *testing.T) {
	// The sign-up abuse checks need Redis; the body limit does not.
	defer func(sign, safe bool) { conf.SignEnable, conf.SafeEnable = sign, safe }(conf.SignEnable, conf.SafeEnable)
	conf.SignEnable, conf.SafeEnable = true, false

	body := &countingReader{Reader: strings.NewReader(`{"email":"` + strings.Repeat("a", 1<<20) + `"}`)}
	recorder := httptest.NewRecorder()

	setupRoutes(nil).ServeHTTP(recorder, httptest.NewRequest("POST", "/x-sign", body))

	if body.n > 64<<10+1 {
		t.Fatalf("read %d bytes of a 1 MiB body", body.n)
	}
	if !strings.Contains(recorder.Body.String(), "Invalid request body") {
		t.Fatalf("response = %q", recorder.Body.String())
	}
}
