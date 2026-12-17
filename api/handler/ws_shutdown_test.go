package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"xsi/conf"
	"xsi/models"

	"github.com/gorilla/websocket"
)

type shutdownTestWSAdapter struct{}

func (shutdownTestWSAdapter) Name() string                             { return "shutdown-test" }
func (shutdownTestWSAdapter) SupportsPath(string) bool                 { return true }
func (shutdownTestWSAdapter) RequiresOpenAIProvider() bool             { return false }
func (shutdownTestWSAdapter) Handle(context.Context, *wsSession) error { return nil }

func newShutdownTestWebSocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	type upgradeResult struct {
		conn *websocket.Conn
		err  error
	}
	upgraded := make(chan upgradeResult, 1)
	releaseHandler := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		upgraded <- upgradeResult{conn: conn, err: err}
		if err == nil {
			<-releaseHandler
		}
	}))
	t.Cleanup(func() {
		close(releaseHandler)
		server.Close()
	})

	dialer := websocket.Dialer{HandshakeTimeout: time.Second}
	clientConn, response, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if response != nil && response.Body != nil {
		_ = response.Body.Close()
	}
	if err != nil {
		t.Fatalf("websocket dial error = %v", err)
	}
	t.Cleanup(func() { _ = clientConn.Close() })

	var serverConn *websocket.Conn
	select {
	case result := <-upgraded:
		if result.err != nil {
			t.Fatalf("websocket upgrade error = %v", result.err)
		}
		serverConn = result.conn
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for websocket upgrade")
	}
	t.Cleanup(func() { _ = serverConn.Close() })
	return serverConn, clientConn
}

func TestWSSessionShutdownCancelsPendingUpstreamDial(t *testing.T) {
	requestStarted := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
	}))
	defer upstream.Close()

	ctx, cancel := context.WithCancel(context.Background())
	session := &wsSession{
		adapter: shutdownTestWSAdapter{},
		r:       httptest.NewRequest(http.MethodGet, "/v1/responses", nil),
		ctx:     ctx,
		cancel:  cancel,
	}
	result := make(chan error, 1)
	go func() {
		_, err := session.dialServerConnection(&models.Key{Provider: upstream.URL, SecretKey: "provider-secret"})
		result <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		t.Fatal("upstream dial did not start")
	}
	session.closeConnections()

	select {
	case err := <-result:
		if err == nil {
			t.Fatal("dialServerConnection() succeeded after shutdown")
		}
	case <-time.After(time.Second):
		t.Fatal("pending upstream dial was not canceled by shutdown")
	}
}

func TestRegisterWSSessionRejectsNewSessionDuringShutdown(t *testing.T) {
	p := &ProxyHandler{}
	p.closing.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	session := &wsSession{ctx: ctx, cancel: cancel}

	if p.registerWSSession(session) {
		t.Fatal("registerWSSession() accepted a session during shutdown")
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("rejected websocket session was not canceled")
	}
}

func TestEstablishedWSSessionFinalCheckpointClosesAndPersistsFinalUsage(t *testing.T) {
	env := newHandlerTestEnv(t)
	startLifecyclePersistenceWorkers(t, env.p)
	user := env.createUser(t, testUserSeed{
		name:          "shutdown-ws-user",
		email:         "shutdown-ws-user@example.com",
		pid:           1,
		oid:           1,
		dna:           ".1.",
		rates:         1,
		factor:        1,
		level:         1,
		gear:          1,
		creditBalance: models.CreditBalance{{Amount: 50, Balance: 50, ExpiresAt: time.Now().AddDate(0, 1, 0)}},
		updatedAt:     time.Now(),
	})
	cachedUser := env.cacheUser(user)

	proxyConn, peerConn := newShutdownTestWebSocketPair(t)
	upstreamConn, _ := newShutdownTestWebSocketPair(t)
	sessionCtx, cancelSession := context.WithCancel(context.Background())
	session := &wsSession{
		proxy:          env.p,
		adapter:        shutdownTestWSAdapter{},
		user:           cachedUser,
		ctx:            sessionCtx,
		cancel:         cancelSession,
		clientConn:     proxyConn,
		serverConn:     upstreamConn,
		proxyStartTime: time.Now(),
	}
	if !env.p.registerWSSession(session) {
		t.Fatal("registerWSSession() rejected a session before shutdown")
	}

	relayReady := make(chan struct{})
	sessionCloseCalled := make(chan struct{})
	relayResult := make(chan error, 1)
	relayDone := make(chan struct{})
	go func() {
		defer close(relayDone)
		err := session.runRelay(sessionCtx, wsRelayHooks{
			OnClientMessage: func(int, []byte) (wsRelayOutcome, error) {
				close(relayReady)
				return wsRelayOutcome{}, nil
			},
			OnSessionClose: func() {
				session.emitUsage(Usage{
					XModel:        "unit-unknown-model",
					YModel:        "unit-unknown-model",
					User:          cloneUserState(cachedUser),
					RequestN:      2,
					StatusCode:    http.StatusInternalServerError,
					FundingSource: models.FundingSourceAuto,
				})
				close(sessionCloseCalled)
			},
		}, time.Minute)
		env.p.unregisterWSSession(session)
		relayResult <- err
	}()
	t.Cleanup(func() {
		cancelSession()
		session.closeConnections()
		env.p.unregisterWSSession(session)
		select {
		case <-relayDone:
		case <-time.After(time.Second):
			t.Errorf("websocket relay did not stop during cleanup")
		}
	})

	if err := peerConn.WriteMessage(websocket.TextMessage, []byte("ready")); err != nil {
		t.Fatalf("peer WriteMessage() error = %v", err)
	}
	select {
	case <-relayReady:
	case <-time.After(time.Second):
		t.Fatal("websocket relay did not start reading the established connection")
	}

	peerReadResult := make(chan error, 1)
	go func() {
		_, _, err := peerConn.ReadMessage()
		peerReadResult <- err
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := env.p.FinalCheckpoint(ctx, env.p.date, env.p.month, false); err != nil {
		t.Fatalf("FinalCheckpoint() error = %v", err)
	}

	select {
	case err := <-peerReadResult:
		var closeErr *websocket.CloseError
		if !errors.As(err, &closeErr) || closeErr.Code != websocket.CloseGoingAway {
			t.Fatalf("peer ReadMessage() error = %v, want websocket close 1001", err)
		}
	case <-time.After(time.Second):
		t.Fatal("peer did not receive the websocket shutdown close frame")
	}
	select {
	case err := <-relayResult:
		if err != nil {
			t.Fatalf("runRelay() error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("websocket relay did not return during FinalCheckpoint")
	}
	select {
	case <-sessionCloseCalled:
	default:
		t.Fatal("websocket final usage hook was not called")
	}

	env.p.wsSessionsMu.Lock()
	remainingSessions := len(env.p.wsSessions)
	env.p.wsSessionsMu.Unlock()
	if remainingSessions != 0 {
		t.Fatalf("tracked websocket sessions after FinalCheckpoint = %d, want 0", remainingSessions)
	}
	stats := env.p.usage.GetUserUsage(conf.Redis, cachedUser.ID, env.p.date)
	if stats == nil || stats.Requests != 1 || stats.CreditUsed <= 0 {
		t.Fatalf("final websocket usage after FinalCheckpoint = %#v", stats)
	}
	redisUser, err := conf.Redis.GetUserByID(cachedUser.ID)
	if err != nil {
		t.Fatalf("GetUserByID() after FinalCheckpoint error = %v", err)
	}
	if redisUser.CreditUsed <= 0 {
		t.Fatalf("Redis CreditUsed after websocket FinalCheckpoint = %g", redisUser.CreditUsed)
	}
}
