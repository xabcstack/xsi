package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"xsi/conf"
	"xsi/models"

	"github.com/gorilla/websocket"
	"golang.org/x/sync/errgroup"
)

const (
	wsPathResponses = "/v1/responses"
	wsPathRealtime  = "/v1/realtime"

	// Bound a single websocket frame before Gorilla allocates its payload. The
	// limit is deliberately generous for Responses/audio metadata while still
	// preventing an unbounded upstream or client frame from exhausting memory.
	wsMaxMessageBytes = 16 * 1024 * 1024
)

var (
	wsMaxConnDuration = conf.GetEnvDuration("WS_MAX_CONN_DURATION", 60*time.Minute, 5*time.Minute)
	wsWriteTimeout    = conf.GetEnvDuration("WS_WRITE_TIMEOUT", 15*time.Second, 3*time.Second)
)

var wsDialHeaderDenylist = map[string]struct{}{
	"authorization":     {},
	"connection":        {},
	"content-length":    {},
	"host":              {},
	"proxy-connection":  {},
	"transfer-encoding": {},
	"upgrade":           {},
}

type wsAdapter interface {
	Name() string
	SupportsPath(path string) bool
	RequiresOpenAIProvider() bool
	Handle(ctx context.Context, session *wsSession) error
}

type wsProviderProfile struct {
	Hosts           []string
	ProviderType    string
	PathMapperID    int
	MaxConnDuration time.Duration
}

func (p wsProviderProfile) supportsHost(host string) bool {
	normalized := strings.TrimSpace(host)
	for _, candidate := range p.Hosts {
		if strings.EqualFold(normalized, strings.TrimSpace(candidate)) {
			return true
		}
	}
	return false
}

type wsProviderProfileResolver interface {
	WSProviderProfiles() []wsProviderProfile
}

// wsFrame is one message for a peer. A close frame (websocket.CloseMessage)
// sent to the client ends the session once the frames before it are out.
type wsFrame struct {
	MessageType int
	Payload     []byte
}

func wsCloseFrame(code int, reason string) wsFrame {
	return wsFrame{MessageType: websocket.CloseMessage, Payload: websocket.FormatCloseMessage(code, reason)}
}

// wsUpstreamClose passes the upstream's close code on to the client; a
// connection lost without one reports an internal error.
func wsUpstreamClose(err error) wsFrame {
	code := websocket.CloseInternalServerErr
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) && closeErr.Code != websocket.CloseNoStatusReceived && closeErr.Code != websocket.CloseAbnormalClosure {
		code = closeErr.Code
	}
	return wsCloseFrame(code, "upstream closed")
}

type wsRelayOutcome struct {
	Forward      *wsFrame
	EmitToClient []wsFrame
}

type wsRelayHooks struct {
	OnClientMessage func(messageType int, payload []byte) (wsRelayOutcome, error)
	OnServerMessage func(messageType int, payload []byte) (wsRelayOutcome, error)
	// OnServerClosed observes the read error that ended the upstream side.
	OnServerClosed func(err error)
	OnSessionClose func()
}

// wsSession relays one client connection to one upstream connection. The
// adapter installs the upstream before the relay starts, and it stays for the
// whole session: XSI never reconnects or replaces it. When the upstream fails,
// the session ends and the client reconnects.
type wsSession struct {
	// beforeClose finalizes a WebRTC session which otherwise outlives its observer.
	beforeClose  func(*websocket.Conn)
	proxy        *ProxyHandler
	adapter      wsAdapter
	w            http.ResponseWriter
	r            *http.Request
	subprotocols []string
	// upstreamSubprotocols is the negotiation list actually offered to the
	// provider. It is derived once at session start so credential-bearing
	// tokens never leave YAI; client-side negotiation still sees the full list.
	upstreamSubprotocols []string
	secretKey            string
	user                 *models.User
	quota                *requestQuotaState
	requestN             int64
	proxyStartTime       time.Time
	ctx                  context.Context
	cancel               context.CancelFunc

	clientConn *websocket.Conn

	mu         sync.RWMutex
	closed     bool
	serverKey  *models.Key
	serverConn *websocket.Conn

	clientWriteMu sync.Mutex
	serverWriteMu sync.Mutex
	closeOnce     sync.Once
}

type wsHTTPError struct {
	StatusCode int
	Message    string
}

type wsErrorEvent struct {
	Message     string
	Type        string
	Code        string
	Status      int
	Retryable   bool
	ErrorFields map[string]interface{}
	Headers     map[string]interface{}
}

type wsUpstreamDialError struct {
	StatusCode int
	Headers    map[string]interface{}
	Err        error
	// KeyDisabled reports that auto-management disabled or deleted the key
	// for this status.
	KeyDisabled bool
}

func (e *wsHTTPError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *wsUpstreamDialError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("dial upstream websocket failed: %v (status=%d)", e.Err, e.StatusCode)
}

func (e *wsUpstreamDialError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func newWSHTTPError(statusCode int, message string) error {
	return &wsHTTPError{
		StatusCode: statusCode,
		Message:    message,
	}
}

var wsAdapters = []wsAdapter{
	deepSeekTTSWSAdapter{},
	openAIResponsesWSAdapter{},
	openAILiveWSAdapter{},
	openAIRealtimeWSAdapter{},
}

func wsAdapterForPath(path string) wsAdapter {
	for _, adapter := range wsAdapters {
		if adapter.SupportsPath(path) {
			return adapter
		}
	}
	return nil
}

func isWebSocketRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if !headerContainsToken(r.Header, "Connection", "upgrade") {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	return strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key")) != ""
}

func isResponsesWebsocketPath(requestPath string) bool {
	clean := strings.TrimSuffix(strings.TrimSpace(requestPath), "/")
	return clean == wsPathResponses || clean == "/responses"
}

func headerContainsToken(h http.Header, key, token string) bool {
	for _, value := range h.Values(key) {
		for _, part := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func parseSubprotocols(value string) []string {
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// openAIInsecureAPIKeySubprotocolPrefix marks the negotiation token browser
// clients of the OpenAI Realtime API use to smuggle a bearer credential
// through the WebSocket handshake.
const openAIInsecureAPIKeySubprotocolPrefix = "openai-insecure-api-key."

// bearerSubprotocolPrefix is DeepSeek's form of the same: bearer.<key>.
const bearerSubprotocolPrefix = "bearer."

// upstreamSubprotocols drops credential-bearing negotiation tokens before the
// upstream dial. A browser client sends its own key as
// `openai-insecure-api-key.<key>`; against YAI that key is the caller's YAI
// key, so forwarding the list verbatim would disclose it to the provider. The
// client-facing list is left untouched so negotiation with the caller is
// unchanged.
func upstreamSubprotocols(subprotocols []string) []string {
	if len(subprotocols) == 0 {
		return nil
	}

	filtered := make([]string, 0, len(subprotocols))
	for _, subprotocol := range subprotocols {
		if lower := strings.ToLower(subprotocol); strings.HasPrefix(lower, openAIInsecureAPIKeySubprotocolPrefix) || strings.HasPrefix(lower, bearerSubprotocolPrefix) {
			continue
		}
		filtered = append(filtered, subprotocol)
	}
	if len(filtered) == 0 {
		return nil
	}
	return filtered
}

func isOpenAIProviderHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "api.openai.com"
}

func resolveWSProviderProfile(adapter wsAdapter, host string, key *models.Key) (wsProviderProfile, bool) {
	if adapter == nil {
		return wsProviderProfile{}, false
	}
	if resolver, ok := adapter.(wsProviderProfileResolver); ok {
		for _, profile := range resolver.WSProviderProfiles() {
			if profile.supportsHost(host) || (profile.ProviderType != "" && profile.ProviderType == providerTypeOfKey(key)) {
				return profile, true
			}
		}
		return wsProviderProfile{}, false
	}
	if adapter.RequiresOpenAIProvider() {
		if isOpenAIProviderHost(host) {
			return wsProviderProfile{}, true
		}
		return wsProviderProfile{}, false
	}
	return wsProviderProfile{}, true
}

func resolveWSUpstreamPath(adapter wsAdapter, providerHost, requestPath string, profile wsProviderProfile) (string, error) {
	targetPath := requestPath
	if adapter.Name() == "openai-realtime-ws" || adapter.Name() == "openai-live-ws" {
		targetPath = normalizeRealtimeIngressPath(targetPath)
	}
	if mapped, ok := conf.PathMappers[0][targetPath]; ok {
		targetPath = mapped
	}
	if profile.PathMapperID > 0 {
		if mapped, exists := mappedPathForProvider(profile.PathMapperID, targetPath); exists {
			return mapped, nil
		}
		return "", fmt.Errorf("missing websocket path mapping for provider %s and path %s", providerHost, targetPath)
	}
	return targetPath, nil
}

func resolveWSMaxSessionDuration(adapter wsAdapter, providerHost string) time.Duration {
	profile, ok := resolveWSProviderProfile(adapter, providerHost, nil)
	if ok && profile.MaxConnDuration > 0 {
		return profile.MaxConnDuration
	}
	return wsMaxConnDuration
}

func shouldSkipWSDialHeader(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if strings.HasPrefix(normalized, "sec-websocket-") {
		return true
	}
	if _, blocked := wsDialHeaderDenylist[normalized]; blocked {
		return true
	}
	return isCredentialHeader(name) || isForwardingIdentityHeader(name)
}

func (s *wsSession) upgradeClient() error {
	s.mu.RLock()
	clientConn := s.clientConn
	closed := s.closed
	s.mu.RUnlock()
	if clientConn != nil {
		return nil
	}
	if closed {
		return context.Canceled
	}

	localUpgrader := upgrader
	if len(s.subprotocols) > 0 {
		localUpgrader.Subprotocols = s.subprotocols
	}

	clientConn, err := localUpgrader.Upgrade(s.w, s.r, nil)
	if err != nil {
		return fmt.Errorf("upgrade client websocket failed: %w", err)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = clientConn.Close()
		return context.Canceled
	}
	s.clientConn = clientConn
	clientConn.SetReadLimit(wsMaxMessageBytes)
	s.mu.Unlock()
	return nil
}

func websocketSchemeFromProvider(providerScheme string) string {
	scheme := strings.ToLower(strings.TrimSpace(providerScheme))
	switch scheme {
	case "ws", "wss":
		return scheme
	case "http":
		return "ws"
	default:
		return "wss"
	}
}

func (s *wsSession) buildWSTargetURL(key *models.Key) (*url.URL, error) {
	keyProvider, err := getProviderURL(key)
	if err != nil {
		return nil, fmt.Errorf("invalid key provider URL: %w", err)
	}
	providerHost := strings.ToLower(strings.TrimSpace(keyProvider.Hostname()))
	profile, ok := resolveWSProviderProfile(s.adapter, providerHost, key)
	if !ok {
		return nil, fmt.Errorf("%s does not support provider host %s", s.adapter.Name(), keyProvider.Hostname())
	}

	targetPath, err := resolveWSUpstreamPath(s.adapter, providerHost, s.r.URL.Path, profile)
	if err != nil {
		return nil, err
	}

	targetURL := &url.URL{
		Scheme:   websocketSchemeFromProvider(keyProvider.Scheme),
		Host:     keyProvider.Host,
		Path:     path.Join("/", keyProvider.Path, targetPath),
		RawQuery: s.r.URL.RawQuery,
	}
	if s.adapter.Name() == "openai-live-ws" {
		targetURL = realtimeProviderTarget(keyProvider, targetPath, s.r.URL.RawQuery)
		targetURL.Scheme = websocketSchemeFromProvider(keyProvider.Scheme)
	}
	return targetURL, nil
}

func (s *wsSession) buildDialHeaders(key *models.Key, host string) http.Header {
	headers := make(http.Header, len(s.r.Header)+2)

	for name, values := range s.r.Header {
		if shouldSkipWSDialHeader(name) {
			continue
		}
		for _, value := range values {
			headers.Add(name, value)
		}
	}

	headers.Set("Authorization", "Bearer "+key.SecretKey)
	headers.Set("Host", host)

	return headers
}

func (s *wsSession) requestContext() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	if s.r != nil {
		return s.r.Context()
	}
	return context.Background()
}

func (s *wsSession) dialServerConnection(key *models.Key) (*websocket.Conn, error) {
	targetURL, err := s.buildWSTargetURL(key)
	if err != nil {
		return nil, err
	}

	dialCtx := s.ctx
	if dialCtx == nil && s.r != nil {
		dialCtx = s.r.Context()
	}
	if dialCtx == nil {
		dialCtx = context.Background()
	}
	dialFinished := make(chan struct{})
	dialer := websocket.Dialer{
		HandshakeTimeout:  30 * time.Second,
		Proxy:             http.ProxyFromEnvironment,
		Subprotocols:      s.upstreamSubprotocols,
		EnableCompression: true,
		NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			if done := dialCtx.Done(); done != nil {
				go func() {
					select {
					case <-done:
						_ = conn.Close()
					case <-dialFinished:
					}
				}()
			}
			return conn, nil
		},
	}

	headers := s.buildDialHeaders(key, targetURL.Host)
	serverConn, resp, err := dialer.DialContext(dialCtx, targetURL.String(), headers)
	close(dialFinished)
	if err != nil {
		statusCode := 0
		var responseHeaders map[string]interface{}
		if resp != nil {
			statusCode = resp.StatusCode
			responseHeaders = copyAllowedWSErrorHTTPHeaders(resp.Header)
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
		}
		return nil, &wsUpstreamDialError{
			StatusCode: statusCode,
			Headers:    responseHeaders,
			Err:        err,
		}
	}
	serverConn.SetReadLimit(wsMaxMessageBytes)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	return serverConn, nil
}

// ensureServerConnection dials the session's upstream connection and installs
// it. Installation happens once, before the relay starts; a session that
// already has a connection keeps it.
func (s *wsSession) ensureServerConnection(key *models.Key) error {
	s.mu.RLock()
	closed, installed := s.closed, s.serverConn != nil
	s.mu.RUnlock()
	if closed {
		return context.Canceled
	}
	if installed {
		return nil
	}

	serverConn, err := s.dialServerConnection(key)
	if err != nil {
		var dialErr *wsUpstreamDialError
		if errors.As(err, &dialErr) && dialErr.StatusCode > 0 && s.proxy != nil {
			dialErr.KeyDisabled = s.proxy.autoManageKeyForStatus(key, s.user, dialErr.StatusCode).Applied
		}
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.serverConn != nil {
		_ = serverConn.Close()
		if s.closed {
			return context.Canceled
		}
		return nil
	}
	s.serverConn = serverConn
	s.serverKey = key
	return nil
}

func (s *wsSession) writeClientMessage(messageType int, payload []byte) error {
	s.mu.RLock()
	conn := s.clientConn
	s.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("client websocket is not initialized")
	}
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return errStopResponsesWSSession
	}
	if err := conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return conn.WriteMessage(wsMessageType(messageType), payload)
}

func wsMessageType(messageType int) int {
	if messageType == 0 {
		return websocket.TextMessage
	}
	return messageType
}

func (s *wsSession) writeClientClose(code int, reason string) error {
	s.mu.RLock()
	conn := s.clientConn
	s.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("client websocket is not initialized")
	}
	s.clientWriteMu.Lock()
	defer s.clientWriteMu.Unlock()
	deadline := time.Now().Add(wsWriteTimeout)
	if err := conn.SetWriteDeadline(deadline); err != nil {
		return err
	}
	return conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason),
		deadline,
	)
}

func (s *wsSession) writeServerMessage(messageType int, payload []byte) error {
	s.mu.RLock()
	conn := s.serverConn
	s.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("upstream websocket is not initialized")
	}
	s.serverWriteMu.Lock()
	defer s.serverWriteMu.Unlock()
	if err := conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout)); err != nil {
		return err
	}
	return conn.WriteMessage(wsMessageType(messageType), payload)
}

func (s *wsSession) closeConnections() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		serverConn := s.serverConn
		clientConn := s.clientConn
		cancel := s.cancel
		s.mu.Unlock()

		if serverConn != nil && s.beforeClose != nil {
			s.serverWriteMu.Lock()
			s.beforeClose(serverConn)
			s.serverWriteMu.Unlock()
		}
		if cancel != nil {
			cancel()
		}
		if serverConn != nil {
			_ = serverConn.Close()
		}
		if clientConn != nil {
			_ = clientConn.Close()
		}
	})
}

func (s *wsSession) closeForShutdown() {
	if s == nil {
		return
	}
	s.mu.RLock()
	clientConn := s.clientConn
	s.mu.RUnlock()
	if clientConn != nil {
		deadline := time.Now().Add(time.Second)
		_ = clientConn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutting down"),
			deadline,
		)
	}
	s.closeConnections()
}

func (p *ProxyHandler) registerWSSession(session *wsSession) bool {
	if p == nil || session == nil {
		return false
	}
	p.wsSessionsMu.Lock()
	if p.closing.Load() {
		p.wsSessionsMu.Unlock()
		session.closeConnections()
		return false
	}
	if p.wsSessions == nil {
		p.wsSessions = make(map[*wsSession]struct{})
	}
	p.wsSessions[session] = struct{}{}
	p.wsSessionsWG.Add(1)
	p.wsSessionsMu.Unlock()
	return true
}

func (p *ProxyHandler) unregisterWSSession(session *wsSession) {
	if p == nil || session == nil {
		return
	}
	p.wsSessionsMu.Lock()
	if _, found := p.wsSessions[session]; !found {
		p.wsSessionsMu.Unlock()
		return
	}
	delete(p.wsSessions, session)
	p.wsSessionsWG.Done()
	p.wsSessionsMu.Unlock()
}

func (p *ProxyHandler) closeWebSocketSessions() {
	if p == nil {
		return
	}
	p.wsSessionsMu.Lock()
	sessions := make([]*wsSession, 0, len(p.wsSessions))
	for session := range p.wsSessions {
		sessions = append(sessions, session)
	}
	p.wsSessionsMu.Unlock()

	var closeWG sync.WaitGroup
	closeWG.Add(len(sessions))
	for _, session := range sessions {
		go func() {
			defer closeWG.Done()
			session.closeForShutdown()
		}()
	}
	closeWG.Wait()
}

func isExpectedWSClose(err error) bool {
	if err == nil {
		return true
	}
	if websocket.IsCloseError(err,
		websocket.CloseNormalClosure,
		websocket.CloseGoingAway,
		websocket.CloseNoStatusReceived,
		websocket.CloseAbnormalClosure,
		websocket.CloseServiceRestart,
		websocket.CloseTryAgainLater,
		websocket.CloseMessageTooBig,
	) {
		return true
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unexpected eof") || strings.Contains(msg, "close 1006") {
		return true
	}
	if websocket.IsUnexpectedCloseError(err) {
		return false
	}
	return strings.Contains(msg, "use of closed network connection")
}

func shouldLogWSError(err error) bool {
	if err == nil || isExpectedWSClose(err) || errors.Is(err, errStopResponsesWSSession) {
		return false
	}
	return !errors.Is(err, context.Canceled)
}

// runRelay copies frames between the client and the installed upstream
// connection until either side ends, the context ends or maxDuration passes.
// Client frames go upstream directly. Upstream frames are read, and their
// hooks run, as they arrive; a separate writer drains them to the client, so a
// slow client never keeps an upstream event that already arrived, such as the
// one carrying the final usage, from being processed. When the upstream ends
// the session, the client still gets what was read before the close.
func (s *wsSession) runRelay(parent context.Context, hooks wsRelayHooks, maxDuration time.Duration) error {
	s.mu.RLock()
	clientConn, serverConn := s.clientConn, s.serverConn
	s.mu.RUnlock()
	if clientConn == nil {
		return fmt.Errorf("client websocket is not initialized")
	}
	if serverConn == nil {
		return fmt.Errorf("upstream websocket is not initialized")
	}
	if maxDuration <= 0 {
		maxDuration = wsMaxConnDuration
	}

	ctx, cancel := context.WithTimeout(parent, maxDuration)
	defer cancel()
	g, gctx := errgroup.WithContext(ctx)
	toClient := newWSFrameQueue()
	// queue hands a frame to the writer and reports whether the session ends:
	// the frame could not be queued, or it was a close, which the writer sends
	// after everything queued before it.
	queue := func(frame wsFrame) (bool, error) {
		if err := toClient.send(gctx, frame); err != nil {
			return true, err
		}
		if frame.MessageType == websocket.CloseMessage {
			<-gctx.Done()
			return true, nil
		}
		return false, nil
	}

	g.Go(func() error {
		defer cancel()
		for {
			messageType, payload, err := readWSMessage(clientConn, wsMaxMessageBytes)
			if err != nil {
				return err
			}
			outcome := wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}
			if hooks.OnClientMessage != nil {
				if outcome, err = hooks.OnClientMessage(messageType, payload); err != nil {
					return err
				}
			}
			for _, frame := range outcome.EmitToClient {
				if err := s.writeClientMessage(frame.MessageType, frame.Payload); err != nil {
					return err
				}
			}
			if outcome.Forward != nil {
				if err := s.writeServerMessage(outcome.Forward.MessageType, outcome.Forward.Payload); err != nil {
					if errors.Is(err, websocket.ErrCloseSent) {
						// The upstream has closed; its reader ends the session
						// once the client has what was read.
						<-gctx.Done()
						return nil
					}
					return err
				}
			}
		}
	})

	g.Go(func() error {
		defer cancel()
		for {
			messageType, payload, err := readWSMessage(serverConn, wsMaxMessageBytes)
			if err != nil {
				if hooks.OnServerClosed != nil {
					hooks.OnServerClosed(err)
				}
				// The client gets what was read, then the upstream's close.
				queue(wsUpstreamClose(err))
				return err
			}
			outcome := wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}
			if hooks.OnServerMessage != nil {
				if outcome, err = hooks.OnServerMessage(messageType, payload); err != nil {
					return err
				}
			}
			for _, frame := range outcome.EmitToClient {
				if ended, err := queue(frame); ended {
					return err
				}
			}
			if outcome.Forward != nil {
				if ended, err := queue(*outcome.Forward); ended {
					return err
				}
			}
		}
	})

	g.Go(func() error {
		defer cancel()
		for {
			select {
			case <-gctx.Done():
				return nil
			case frame := <-toClient.frames:
				toClient.bytes.Release(int64(len(frame.Payload)))
				if err := s.writeClientMessage(frame.MessageType, frame.Payload); err != nil {
					return err
				}
				if frame.MessageType == websocket.CloseMessage {
					return nil
				}
			}
		}
	})

	g.Go(func() error {
		<-gctx.Done()
		s.closeConnections()
		return nil
	})

	err := g.Wait()
	if hooks.OnSessionClose != nil {
		hooks.OnSessionClose()
	}
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || isExpectedWSClose(err) {
		return nil
	}
	return err
}

func encodeWSErrorEvent(message string) []byte {
	return encodeWSErrorEventDetails(wsErrorEvent{
		Message: message,
		Type:    "invalid_request_error",
		Status:  http.StatusBadRequest,
	})
}

func encodeWSErrorEventDetails(event wsErrorEvent) []byte {
	message := strings.TrimSpace(event.Message)
	if message == "" {
		message = "Unknown websocket error"
	}
	errType := strings.TrimSpace(event.Type)
	if errType == "" {
		errType = "invalid_request_error"
	}
	errBody := copyAllowedWSErrorFields(event.ErrorFields)
	if errBody == nil {
		errBody = make(map[string]interface{}, 5)
	}
	errBody["message"] = message
	errBody["type"] = errType
	if code := strings.TrimSpace(event.Code); code != "" {
		errBody["code"] = code
	}
	if event.Status > 0 {
		errBody["status"] = event.Status
	}
	if event.Retryable {
		errBody["retryable"] = true
	}

	eventBody := map[string]interface{}{
		"type":  "error",
		"error": errBody,
	}
	// The current Codex websocket client maps wrapped errors only when the HTTP
	// status is present at the event top level. Keep error.status as a legacy
	// compatibility field while emitting the canonical top-level status.
	if event.Status > 0 {
		eventBody["status"] = event.Status
	}
	if headers := copyAllowedWSErrorHeaders(event.Headers); len(headers) > 0 {
		eventBody["headers"] = headers
	}

	payload, err := json.Marshal(eventBody)
	if err != nil {
		fallback := fmt.Sprintf(`{"type":"error","error":{"message":%q,"type":%q}}`, message, errType)
		if event.Status > 0 {
			fallback = fmt.Sprintf(`{"type":"error","status":%d,"error":{"message":%q,"type":%q,"status":%d}}`, event.Status, message, errType, event.Status)
		}
		return []byte(fallback)
	}
	return payload
}

const (
	maxWSErrorMetadataFields  = 32
	maxWSErrorMetadataKeyLen  = 128
	maxWSErrorMetadataTextLen = 4096
)

func copyAllowedWSErrorFields(source map[string]interface{}) map[string]interface{} {
	if len(source) == 0 {
		return nil
	}
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	result := make(map[string]interface{}, min(len(keys), maxWSErrorMetadataFields))
	for _, rawKey := range keys {
		key := strings.TrimSpace(rawKey)
		if key == "" || len(key) > maxWSErrorMetadataKeyLen || strings.ContainsAny(key, "\r\n") {
			continue
		}
		switch strings.ToLower(key) {
		case "message", "type", "code", "status", "status_code", "retryable":
			continue
		}
		value, ok := allowedWSErrorScalar(source[rawKey])
		if !ok {
			continue
		}
		result[key] = value
		if len(result) >= maxWSErrorMetadataFields {
			break
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func copyAllowedWSErrorHeaders(source map[string]interface{}) map[string]interface{} {
	if len(source) == 0 {
		return nil
	}
	keys := make([]string, 0, len(source))
	for key := range source {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	result := make(map[string]interface{}, min(len(keys), maxWSErrorMetadataFields))
	for _, rawKey := range keys {
		normalizedKey := strings.ToLower(strings.TrimSpace(rawKey))
		if !isAllowedWSErrorHeader(normalizedKey) || len(normalizedKey) > maxWSErrorMetadataKeyLen {
			continue
		}
		value, ok := allowedWSErrorScalar(source[rawKey])
		if !ok {
			continue
		}
		if text, ok := value.(string); ok && strings.ContainsAny(text, "\r\n") {
			continue
		}
		result[normalizedKey] = value
		if len(result) >= maxWSErrorMetadataFields {
			break
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func copyAllowedWSErrorHTTPHeaders(source http.Header) map[string]interface{} {
	if len(source) == 0 {
		return nil
	}
	raw := make(map[string]interface{}, len(source))
	for key, values := range source {
		if len(values) == 0 {
			continue
		}
		raw[key] = strings.Join(values, ", ")
	}
	return copyAllowedWSErrorHeaders(raw)
}

func isAllowedWSErrorHeader(name string) bool {
	return name == "retry-after" ||
		name == "request-id" ||
		name == "x-request-id" ||
		name == "x-oai-request-id" ||
		name == "cf-ray" ||
		name == "x-openai-authorization-error" ||
		name == "x-error-json" ||
		strings.HasPrefix(name, "x-ratelimit-")
}

func allowedWSErrorScalar(value interface{}) (interface{}, bool) {
	switch typed := value.(type) {
	case string:
		if len(typed) > maxWSErrorMetadataTextLen || strings.ContainsAny(typed, "\r\n") {
			return nil, false
		}
		return typed, true
	case bool, float64, float32,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		json.Number:
		return value, true
	default:
		return nil, false
	}
}

func (s *wsSession) emitUsage(usage Usage) {
	if s == nil || s.proxy == nil || s.proxy.usageChan == nil {
		log.Printf("Warning: websocket usage queue is unavailable")
		return
	}
	stampUsagePeriod(&usage, time.Now())
	select {
	case s.proxy.usageChan <- usage:
	default:
		if usage.UsageSource == usageSourceUnavailable {
			log.Printf("Warning: usageChan is full; discarded non-billable websocket usage")
			return
		}
		usageUser := usage.User
		if usageUser == nil {
			usageUser = s.user
		}
		s.proxy.deductUserCreditWithFunding(usageUser, conf.XAPIFee, usage.FundingSource, usage.TrackBusinessQuota)
		log.Printf("Warning: usageChan is full while processing websocket usage [%s]", s.adapter.Name())
	}
}

func (p *ProxyHandler) handleWebSocketProxy(w http.ResponseWriter, r *http.Request, secretKey string, user *models.User, requestN int64, proxyStartTime time.Time, adapter wsAdapter, quota *requestQuotaState) {
	sessionCtx, cancelSession := context.WithCancel(r.Context())
	clientSubprotocols := parseSubprotocols(r.Header.Get("Sec-WebSocket-Protocol"))
	session := &wsSession{
		proxy:                p,
		adapter:              adapter,
		w:                    w,
		r:                    r,
		subprotocols:         clientSubprotocols,
		upstreamSubprotocols: upstreamSubprotocols(clientSubprotocols),
		secretKey:            secretKey,
		user:                 user,
		quota:                quota,
		requestN:             requestN,
		proxyStartTime:       proxyStartTime,
		ctx:                  sessionCtx,
		cancel:               cancelSession,
	}
	if !p.registerWSSession(session) {
		http.Error(w, "Server is shutting down", http.StatusServiceUnavailable)
		return
	}
	defer p.unregisterWSSession(session)
	defer cancelSession()

	if err := adapter.Handle(sessionCtx, session); err != nil {
		if shouldLogWSError(err) {
			log.Printf("WebSocket adapter %s failed: %v", adapter.Name(), err)
		}
		session.mu.RLock()
		clientConnReady := session.clientConn != nil
		session.mu.RUnlock()
		if !clientConnReady {
			var httpErr *wsHTTPError
			if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
				http.Error(w, httpErr.Message, httpErr.StatusCode)
			} else {
				http.Error(w, "WebSocket upstream failure", http.StatusBadGateway)
			}
		}
	}
	session.closeConnections()
}
