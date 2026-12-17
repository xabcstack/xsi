package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"xsi/conf"
	"xsi/handler"
	"xsi/repo"
)

const (
	httpShutdownTimeout  = 20 * time.Second
	finalFlushTimeout    = 30 * time.Second
	hupCheckpointTimeout = 30 * time.Second
)

// llmsText is the note for agents served at /llms.txt.
//
//go:embed llms.txt
var llmsText []byte

type managedHTTPServer interface {
	ListenAndServe() error
	Shutdown(context.Context) error
	Close() error
}

type serverLifecycleHooks struct {
	checkpoint     func(context.Context) error
	finalize       func(context.Context, bool) error
	restoreSignals func()
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	proxy := initProxy(conf.Postgres, conf.Redis)
	mux := setupRoutes(proxy)
	server := &http.Server{
		Addr:              ":" + conf.Port,
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	terminationCtx, stopTerminationSignals := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
		syscall.SIGQUIT,
	)
	defer stopTerminationSignals()

	hupChan := make(chan os.Signal, 1)
	signal.Notify(hupChan, syscall.SIGHUP)
	defer signal.Stop(hupChan)
	persistGate := make(chan struct{}, 1)
	persistGate <- struct{}{}
	persist := func(ctx context.Context, final, waitDetached bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-persistGate:
		}
		defer func() { persistGate <- struct{}{} }()
		return persistProxyCheckpoint(ctx, proxy, final, waitDetached)
	}

	log.Println("Listening:", conf.Port)
	return serveUntilShutdown(
		terminationCtx,
		hupChan,
		server,
		httpShutdownTimeout,
		finalFlushTimeout,
		hupCheckpointTimeout,
		serverLifecycleHooks{
			checkpoint: func(ctx context.Context) error {
				return persist(ctx, false, false)
			},
			finalize: func(ctx context.Context, gracefulHTTP bool) error {
				return persist(ctx, true, gracefulHTTP)
			},
			restoreSignals: stopTerminationSignals,
		},
	)
}

func serveUntilShutdown(
	terminationCtx context.Context,
	hupChan <-chan os.Signal,
	server managedHTTPServer,
	shutdownTimeout time.Duration,
	flushTimeout time.Duration,
	checkpointTimeout time.Duration,
	hooks serverLifecycleHooks,
) error {
	serveErrChan := make(chan error, 1)
	go func() {
		serveErrChan <- server.ListenAndServe()
	}()
	var checkpointDone <-chan error
	var cancelCheckpoint context.CancelFunc

	for {
		select {
		case serveErr := <-serveErrChan:
			if cancelCheckpoint != nil {
				cancelCheckpoint()
			}
			if errors.Is(serveErr, http.ErrServerClosed) {
				return nil
			}
			return serveErr
		case <-hupChan:
			if hooks.checkpoint == nil || checkpointDone != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), checkpointTimeout)
			cancelCheckpoint = cancel
			result := make(chan error, 1)
			checkpointDone = result
			go func() { result <- hooks.checkpoint(ctx) }()
		case err := <-checkpointDone:
			cancelCheckpoint()
			cancelCheckpoint = nil
			checkpointDone = nil
			if err != nil {
				log.Printf("SIGHUP checkpoint failed: %v", err)
			}
		case <-terminationCtx.Done():
			if hooks.restoreSignals != nil {
				hooks.restoreSignals()
			}
			if cancelCheckpoint != nil {
				cancelCheckpoint()
			}

			shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
			shutdownErr := server.Shutdown(shutdownCtx)
			cancelShutdown()
			gracefulHTTP := shutdownErr == nil

			var closeErr error
			if !gracefulHTTP {
				closeErr = server.Close()
			}

			flushCtx, cancelFlush := context.WithTimeout(context.Background(), flushTimeout)
			var finalizeErr error
			if hooks.finalize != nil {
				finalizeErr = hooks.finalize(flushCtx, gracefulHTTP)
			}
			cancelFlush()

			serveErr := <-serveErrChan
			if errors.Is(serveErr, http.ErrServerClosed) {
				serveErr = nil
			}
			return errors.Join(shutdownErr, closeErr, finalizeErr, serveErr)
		}
	}
}

func persistProxyCheckpoint(ctx context.Context, proxy *handler.ProxyHandler, final, waitDetached bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if proxy == nil || conf.Redis == nil {
		return fmt.Errorf("proxy persistence is not initialized")
	}
	now := time.Now()
	date := now.Format(conf.DateFormat)
	month := now.Format(conf.MonthFormat)

	var checkpointErr error
	if final {
		checkpointErr = proxy.FinalCheckpoint(ctx, date, month, waitDetached)
	} else {
		checkpointErr = proxy.Checkpoint(ctx, date, month)
	}
	redisErr := conf.Redis.SaveContext(ctx)
	if redisErr == nil {
		log.Println("Redis saved successfully")
	}
	return errors.Join(checkpointErr, redisErr)
}

func setupRoutes(proxy *handler.ProxyHandler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", proxy.Proxy)
	mux.HandleFunc("/x-users/", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-keys/", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-dna/", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-dna", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-users", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-keys", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-gkey", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-ekey/", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-dkey/", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-info", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-conf", handler.KeysHandler(proxy))
	mux.HandleFunc("/x-bill", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-self", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-sign", handler.SignHandler(proxy))
	mux.HandleFunc("/x-sign/", handler.SignHandler(proxy))
	mux.HandleFunc("/x-notify/group-buy-formed", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/group-buy-auto-refund", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/invoice-completed", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/digital-delivered", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/revenue-daily-report", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/fulfillment-dead", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-notify/refund-reconcile-stale", handler.XPayNotificationHandler(proxy))
	mux.HandleFunc("/x-news", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-news/", handler.UsersHandler(proxy))
	mux.HandleFunc("/x-config", handler.ConfigHandler(proxy))
	mux.HandleFunc("/x-pricing", handler.PublicPricingHandler(proxy))
	mux.HandleFunc("/x-pricing/", handler.PublicPricingHandler(proxy))
	mux.HandleFunc("/healthz", healthz)
	mux.HandleFunc("/llms.txt", llmsTxt)
	return mux
}

func initProxy(postgres *repo.PostgreSQL, redis *repo.RedisClient) *handler.ProxyHandler {
	proxy := handler.NewProxyHandler(postgres, redis)
	proxy.EnsureRootFunding()
	return proxy
}

// llmsTxt tells an agent how to use this deployment with the address and key
// its user holds. Like the price list, it needs no key.
func llmsTxt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(llmsText)
}

func healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-YAI-Capabilities", "system-subscription-level-cas-v1")
	fmt.Fprintf(w, "OK")
}
