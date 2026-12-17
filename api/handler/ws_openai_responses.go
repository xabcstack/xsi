package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"xsi/conf"
	"xsi/models"
	"xsi/pkg/gjson"
	"xsi/pkg/sjson"

	"github.com/gorilla/websocket"
)

var errStopResponsesWSSession = errors.New("stop responses websocket session")
var wsResponsesInitialConnectAttempts = max(conf.GetEnvInt("WS_RESPONSES_INITIAL_CONNECT_ATTEMPTS", 3, 1), 1)

// The Responses WebSocket serves the Codex CLI and app. A session pins one
// upstream connection, chosen by the model of its first response.create, and
// relays every frame as is. XSI admits and rewrites each response.create and
// bills each response from its terminal event. It never reconnects or replays
// a request: when the upstream account fails, the session ends and Codex,
// which retries on its own, reconnects with the full history.
type openAIResponsesWSAdapter struct{}

func (openAIResponsesWSAdapter) Name() string {
	return "openai-responses-ws"
}

func (openAIResponsesWSAdapter) SupportsPath(path string) bool {
	return isResponsesWebsocketPath(path)
}

func (openAIResponsesWSAdapter) RequiresOpenAIProvider() bool {
	return false
}

// wsResponsesTurn is one admitted response.create: the terms it is billed on
// and the content observed for its response.
type wsResponsesTurn struct {
	RequestN           int64
	XModel             string
	YModel             string
	LimitModel         string
	FundingSource      models.FundingSource
	TrackBusinessQuota bool
	DesiredLevel       int
	UserSnapshot       *models.User
	StartedAt          time.Time
	Payload            []byte
	RequestedSpeed     string
	ResponseSpeed      string
	// Admission reads these from the client payload once for settlement.
	RequestKind      string
	UsageSessionHash string
	// UsageFallback counts model-visible content of this turn's response, never
	// transport bytes. It settles a turn whose terminal event never arrives.
	UsageFallback chatUsageFallback
}

type wsUpstreamFailure struct {
	Message        string
	Type           string
	Code           string
	StatusCode     int
	StatusExplicit bool
	Retryable      bool
	SleepKey       bool
	CloseCode      int
	ErrorFields    map[string]interface{}
	Headers        map[string]interface{}
}

type openAIResponsesRuntime struct {
	session *wsSession

	// Set while connecting, before the relay starts; read-only afterwards.
	key         *models.Key
	poolLength  uint32
	sessionHash string
	// acceptedTurns is only touched by the goroutine reading the client.
	acceptedTurns int64

	mu sync.Mutex
	// current is the turn sent upstream whose response has not ended. A
	// connection runs one response at a time, as Codex does, so every event
	// of the upstream belongs to it.
	current *wsResponsesTurn
}

func (a openAIResponsesWSAdapter) Handle(ctx context.Context, session *wsSession) error {
	if err := session.upgradeClient(); err != nil {
		return err
	}
	rt := &openAIResponsesRuntime{session: session}
	rt.setSessionHash(stickySessionHashForWebSocket(session.r))
	// However the session ends, a turn sent upstream whose terminal event never
	// arrived is settled once from what was observed, as on HTTP.
	defer rt.settleOpenTurn()

	// One deadline bounds the whole session: waiting for the first request,
	// dialing, and relaying.
	deadline := time.Now().Add(wsMaxConnDuration)
	if err := rt.connect(deadline); err != nil {
		return err
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil
	}
	return session.runRelay(ctx, wsRelayHooks{
		OnClientMessage: rt.onClientMessage,
		OnServerMessage: rt.onServerMessage,
		OnServerClosed:  rt.onServerClosed,
	}, remaining)
}

// connect waits for the first response.create, which names the model and so
// the key pool, dials the session's upstream connection and sends the request.
func (rt *openAIResponsesRuntime) connect(deadline time.Time) error {
	clientConn := rt.session.clientConn
	if err := clientConn.SetReadDeadline(deadline); err != nil {
		return err
	}
	// Ending the session also ends the wait for its first request.
	stop := context.AfterFunc(rt.session.requestContext(), func() { _ = clientConn.SetReadDeadline(time.Now()) })
	defer stop()
	for {
		messageType, payload, err := readWSMessage(clientConn, wsMaxMessageBytes)
		if err != nil {
			return err
		}
		_, eventType, reject := readResponsesEvent(messageType, payload)
		if reject != "" {
			if err := rt.session.writeClientMessage(websocket.TextMessage, wsInvalidEventPayload(reject)); err != nil {
				return err
			}
			continue
		}
		if eventType != "response.create" {
			return rt.failClientWithLocalError("The first event must be response.create.")
		}
		if err := rt.openSession(payload, deadline); err != nil {
			return err
		}
		return clientConn.SetReadDeadline(time.Time{})
	}
}

// openSession admits the first request, dials the session's upstream for it
// and sends it.
func (rt *openAIResponsesRuntime) openSession(payload []byte, deadline time.Time) error {
	turn, err := rt.processResponseCreate(payload)
	if err != nil {
		return rt.failAdmission(err)
	}
	if err := rt.dial(turn, deadline); err != nil {
		return err
	}
	if !time.Now().Before(deadline) {
		return rt.closeForReconnect()
	}
	return rt.send(turn)
}

// send makes a turn the current one and then writes it upstream, so its first
// event always finds it. If the write fails, the session ends and settles it.
func (rt *openAIResponsesRuntime) send(turn *wsResponsesTurn) error {
	rt.mu.Lock()
	rt.current = turn
	rt.mu.Unlock()
	return rt.session.writeServerMessage(websocket.TextMessage, turn.Payload)
}

// readResponsesEvent applies the rules the proxy needs to read an event the
// way the upstream decoder will. It returns the message type to forward and
// the event type, or why the event is refused.
func readResponsesEvent(messageType int, payload []byte) (int, string, string) {
	// Events are UTF-8 JSON; decoders that detect UTF-16 and UTF-32 would read
	// an event the proxy cannot, in either frame type.
	if wideJSONObject(payload) {
		return 0, "", "Events must be UTF-8 JSON."
	}
	// JSON carried in a binary frame has the same account and admission rules;
	// any other binary frame is not an event and is refused, not forwarded.
	if messageType == websocket.BinaryMessage {
		if !jsonObjectBody(payload) {
			return 0, "", "Binary frames must carry a UTF-8 JSON event."
		}
		messageType = websocket.TextMessage
	}
	// The fields the proxy acts on must each occur once, spelled exactly, so the
	// proxy and the upstream decoder read the same values.
	fields, ambiguous := gjson.GetTopLevelBytesUnique(payload, "type", "model", "service_tier", "speed", "previous_response_id", "prompt_cache_key")
	if ambiguous {
		return 0, "", errAmbiguousRequestBody.Error()
	}
	return messageType, fields[0].String(), ""
}

func wsInvalidEventPayload(message string) []byte {
	return encodeWSErrorEventDetails(wsErrorEvent{
		Message: message, Type: "invalid_request_error", Code: "invalid_request", Status: http.StatusBadRequest,
	})
}

// wsInvalidEvent answers a client event the proxy cannot act on with an error
// event and keeps the connection open.
func wsInvalidEvent(message string) wsRelayOutcome {
	return wsRelayOutcome{EmitToClient: []wsFrame{{MessageType: websocket.TextMessage, Payload: wsInvalidEventPayload(message)}}}
}

func (rt *openAIResponsesRuntime) onClientMessage(messageType int, payload []byte) (wsRelayOutcome, error) {
	messageType, eventType, reject := readResponsesEvent(messageType, payload)
	if reject != "" {
		return wsInvalidEvent(reject), nil
	}
	switch eventType {
	case "response.create":
	case "response.steer":
		// Codex never steers. Steering would let the server start responses
		// without an admitted request of their own.
		return wsInvalidEvent("response.steer is not supported."), nil
	default:
		return wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}, nil
	}
	rt.mu.Lock()
	busy := rt.current != nil
	rt.mu.Unlock()
	if busy {
		// Codex sends a request once the previous response has ended, and
		// after a failure it reconnects.
		return wsInvalidEvent("A response is already open on this connection; wait for its terminal event or reconnect."), nil
	}

	turn, err := rt.processResponseCreate(payload)
	if err != nil {
		return wsRelayOutcome{}, rt.failAdmission(err)
	}
	return wsRelayOutcome{}, rt.send(turn)
}

func (rt *openAIResponsesRuntime) failAdmission(err error) error {
	var httpErr *wsHTTPError
	if errors.As(err, &httpErr) {
		return rt.failClientWithLocalStatus(httpErr.StatusCode, httpErr.Message)
	}
	return rt.failClientWithLocalError(err.Error())
}

// dial connects the session's upstream for its first turn. Other keys of the
// pool are tried after an account failure while nothing has been sent; once
// installed, the connection stays for the whole session.
func (rt *openAIResponsesRuntime) dial(turn *wsResponsesTurn, deadline time.Time) error {
	s := rt.session
	user := turn.UserSnapshot
	preferSticky := s.proxy.stickyEnabledForLevel(user, turn.DesiredLevel)
	tried := make(map[uint]struct{}, wsResponsesInitialConnectAttempts)
	var excludeKeyID uint
	var lastErr error
	for attempt := 0; attempt < wsResponsesInitialConnectAttempts && time.Now().Before(deadline); attempt++ {
		key, _, length := s.proxy.getKeyByRoundRobinWithOptions(
			user, s.secretKey, turn.DesiredLevel, turn.RequestN, excludeKeyID, preferSticky, rt.currentSessionHash(),
		)
		if key == nil {
			break
		}
		if _, seen := tried[key.ID]; seen {
			break
		}
		tried[key.ID] = struct{}{}

		err := s.ensureServerConnection(key)
		if err == nil {
			rt.key, rt.poolLength = key, length
			return nil
		}
		lastErr = err
		if errors.Is(err, context.Canceled) {
			break
		}
		failure := classifyWSUpstreamConnectFailure(err)
		if !failure.Retryable {
			break // a failure of the request itself is reported, not retried
		}
		rt.maybeSleepKey(key, length, failure, user)
		excludeKeyID = key.ID
		if length <= 1 {
			level := key.Level
			if level <= 0 {
				level = turn.DesiredLevel
			}
			if !failure.StatusExplicit || !isRetryableWSStatus(failure.StatusCode) ||
				s.proxy.wakeAutoSleepingKeysForOwnerLevel(ownerIDForUser(user), level, key.ID) == 0 {
				break
			}
		}
	}
	if lastErr == nil {
		// No usable key in the pool right now: like an account failure, the
		// client reconnects (and, after its retries, falls back to HTTP).
		return rt.closeForReconnect()
	}
	return rt.failConnect(lastErr)
}

// failConnect answers a first request whose upstream could not be reached. A
// failure XSI would retry on another key ends the session so Codex
// reconnects; anything else is reported to the client.
func (rt *openAIResponsesRuntime) failConnect(err error) error {
	failure := classifyWSUpstreamConnectFailure(err)
	if failure.Retryable {
		return rt.closeForReconnect()
	}
	return rt.failClientWithUpstreamFailure(failure)
}

// wsReconnectClose ends a session after a failure of the upstream account,
// which is not forwarded. Codex treats some of those failures as final (a
// usage limit), while any close before a response completes makes it
// reconnect and resend the full history, which XSI then routes to another key.
var wsReconnectClose = wsCloseFrame(websocket.CloseTryAgainLater, "upstream unavailable")

// closeForReconnect sends wsReconnectClose before the relay has started.
func (rt *openAIResponsesRuntime) closeForReconnect() error {
	if err := rt.session.writeClientMessage(wsReconnectClose.MessageType, wsReconnectClose.Payload); err != nil && !isExpectedWSClose(err) {
		return err
	}
	return errStopResponsesWSSession
}

// take ends the current turn and returns it. A response ends once: a later
// terminal finds no turn and is not billed.
func (rt *openAIResponsesRuntime) take() *wsResponsesTurn {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	turn := rt.current
	rt.current = nil
	return turn
}

func (rt *openAIResponsesRuntime) onServerMessage(messageType int, payload []byte) (wsRelayOutcome, error) {
	forward := wsRelayOutcome{Forward: &wsFrame{MessageType: messageType, Payload: payload}}
	if messageType != websocket.TextMessage && messageType != websocket.BinaryMessage {
		return forward, nil
	}
	eventType := gjson.Get(jsonView(payload), "type").String()
	rt.observe(eventType, payload)

	switch eventType {
	case "response.created", "response.in_progress":
		rt.noteResponse(payload)
	case "response.completed", "response.incomplete", "response.done", "response.cancelled", "response.canceled":
		// The terminal events HTTP bills from, as in its usage tracker.
		var body map[string]interface{}
		if json.Unmarshal(payload, &body) == nil {
			if usage, ok := rt.finalizeTurn(body); ok {
				rt.session.emitUsage(usage)
			}
		}
	case "response.failed", "error":
		// An error event leaves the turn open: its response may still end with
		// a terminal event, and Codex drops the connection after any failure,
		// which settles the turn.
		failure, classified := classifyWSUpstreamPayloadFailure(payload)
		if eventType == "response.failed" {
			var body map[string]interface{}
			if json.Unmarshal(payload, &body) == nil {
				rt.finalizeFailedTurn(body, failedResponseStatus(body, failure))
			}
		}
		if classified && rt.handleUpstreamFailure(failure) {
			return wsRelayOutcome{EmitToClient: []wsFrame{wsReconnectClose}}, nil
		}
	}
	return forward, nil
}

// finalizeTurn bills the turn a terminal event ends.
func (rt *openAIResponsesRuntime) finalizeTurn(body map[string]interface{}) (Usage, bool) {
	turn := rt.take()
	if turn == nil {
		return Usage{}, false
	}
	return rt.turnUsage(turn, body), true
}

// finalizeFailedTurn always closes the turn, but bills it only when the failed
// terminal itself carries valid authoritative usage.
func (rt *openAIResponsesRuntime) finalizeFailedTurn(body map[string]interface{}, statusCode int) {
	billable := hasUsableAuthoritativeResponseUsage(body)
	if usage, ok := rt.finalizeTurn(body); ok && billable {
		usage.StatusCode = statusCode
		usage.BillableUsage = true
		rt.session.emitUsage(usage)
	}
}

// handleUpstreamFailure applies an upstream failure to the session's key and
// reports whether the client should reconnect: the failure belongs to the
// account (XSI would retry it on another key), or the key was just disabled.
func (rt *openAIResponsesRuntime) handleUpstreamFailure(failure wsUpstreamFailure) bool {
	failure = normalizeWSUpstreamFailure(failure)
	applied := false
	if failure.StatusExplicit && rt.session.proxy != nil && rt.key != nil {
		applied = rt.session.proxy.autoManageKeyForStatus(rt.key, rt.session.user, failure.StatusCode).Applied
	}
	if failure.Retryable {
		rt.maybeSleepKey(rt.key, rt.poolLength, failure, rt.session.user)
	}
	return applied || failure.Retryable
}

// onServerClosed sleeps the key when its upstream closed with "try again
// later"; the session ends and Codex reconnects.
func (rt *openAIResponsesRuntime) onServerClosed(err error) {
	if failure, ok := classifyWSPassthroughRetryableReadFailure(err); ok {
		rt.maybeSleepKey(rt.key, rt.poolLength, failure, rt.session.user)
	}
}

// observe counts the content of the current turn's response, for a settlement
// without a terminal event. Content deltas, the bulk of every turn, skip
// validation.
func (rt *openAIResponsesRuntime) observe(eventType string, payload []byte) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.current == nil {
		return
	}
	if strings.HasSuffix(eventType, ".delta") {
		rt.current.UsageFallback.observeValid(payload)
		return
	}
	rt.current.UsageFallback.observePayload(payload)
}

// noteResponse keeps the model and tier the upstream says it serves, so a turn
// settled without its terminal event is still billed for what was served.
func (rt *openAIResponsesRuntime) noteResponse(payload []byte) {
	fields := gjson.GetManyBytes(payload, "response.model", "response.service_tier")
	rt.mu.Lock()
	defer rt.mu.Unlock()
	turn := rt.current
	if turn == nil {
		return
	}
	if model := fields[0]; model.Type == gjson.String && model.Str != "" {
		turn.YModel = model.Str
		if turn.XModel == "" {
			turn.XModel = model.Str
		}
	}
	if speed := billingSpeedFromServiceTier(fields[1].String()); speed != "" {
		turn.ResponseSpeed = speed
	}
}

func (rt *openAIResponsesRuntime) failClientWithLocalError(message string) error {
	return rt.failClientWithLocalStatus(http.StatusBadRequest, message)
}

func (rt *openAIResponsesRuntime) failClientWithLocalStatus(status int, message string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "Upstream websocket request failed."
	}
	if status < 400 || status > 599 {
		status = http.StatusBadRequest
	}
	errType := "invalid_request_error"
	code := "invalid_request"
	retryable := false
	closeCode := websocket.ClosePolicyViolation
	switch status {
	case http.StatusUnauthorized:
		errType = "authentication_error"
		code = "unauthorized"
	case http.StatusForbidden:
		errType = "permission_error"
		code = "forbidden"
	case http.StatusTooManyRequests:
		errType = "rate_limit_error"
		code = "rate_limit_exceeded"
		retryable = true
		closeCode = websocket.CloseTryAgainLater
	default:
		if status >= 500 {
			errType = "server_error"
			code = "internal_error"
			retryable = true
			closeCode = websocket.CloseInternalServerErr
		}
	}
	if err := rt.session.writeClientMessage(websocket.TextMessage, encodeWSErrorEventDetails(wsErrorEvent{
		Message:   message,
		Type:      errType,
		Code:      code,
		Status:    status,
		Retryable: retryable,
	})); err != nil {
		if isExpectedWSClose(err) {
			return errStopResponsesWSSession
		}
		return err
	}
	if err := rt.session.writeClientClose(closeCode, trimWSCloseReason(message)); err != nil {
		if isExpectedWSClose(err) {
			return errStopResponsesWSSession
		}
		return err
	}
	return errStopResponsesWSSession
}

func (rt *openAIResponsesRuntime) failClientWithUpstreamFailure(failure wsUpstreamFailure) error {
	failure = normalizeWSUpstreamFailure(failure)
	if err := rt.session.writeClientMessage(websocket.TextMessage, encodeWSErrorEventDetails(wsErrorEvent{
		Message:     failure.Message,
		Type:        failure.Type,
		Code:        failure.Code,
		Status:      failure.StatusCode,
		Retryable:   failure.Retryable,
		ErrorFields: failure.ErrorFields,
		Headers:     failure.Headers,
	})); err != nil && !isExpectedWSClose(err) {
		return err
	}

	closeCode := failure.CloseCode
	if closeCode == 0 {
		closeCode = websocket.CloseInternalServerErr
	}
	if err := rt.session.writeClientClose(closeCode, trimWSCloseReason(failure.Message)); err != nil {
		if !isExpectedWSClose(err) {
			return err
		}
	}
	return errStopResponsesWSSession
}

func trimWSCloseReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "upstream websocket failure"
	}
	if len(reason) > 120 {
		return reason[:120]
	}
	return reason
}

func normalizeWSUpstreamFailure(failure wsUpstreamFailure) wsUpstreamFailure {
	message := strings.TrimSpace(failure.Message)
	if message == "" {
		if failure.Retryable {
			message = "Upstream websocket request failed, please try again later."
		} else {
			message = "Upstream websocket request failed."
		}
	}
	failure.Message = message

	if strings.TrimSpace(failure.Type) == "" {
		if failure.Retryable {
			failure.Type = "server_error"
		} else {
			failure.Type = "invalid_request_error"
		}
	}
	if failure.Retryable && failure.CloseCode == 0 {
		failure.CloseCode = websocket.CloseTryAgainLater
	}
	if failure.Retryable && !failure.SleepKey {
		failure.SleepKey = true
	}
	return failure
}

func (rt *openAIResponsesRuntime) maybeSleepKey(key *models.Key, length uint32, failure wsUpstreamFailure, user *models.User) {
	if key == nil || !failure.SleepKey || length <= 1 || key.Level <= 0 || keyDisabledMarkerExists(key.ID) {
		return
	}
	if failure.StatusExplicit && configuredAutoKeyAction(failure.StatusCode) != autoKeyActionNone {
		return
	}
	if user == nil {
		return
	}
	rt.session.proxy.sleepKey(key, user)
}

func (rt *openAIResponsesRuntime) setSessionHash(hash string) {
	rt.sessionHash = hash
}

func (rt *openAIResponsesRuntime) currentSessionHash() string {
	return rt.sessionHash
}

func classifyWSUpstreamConnectFailure(err error) wsUpstreamFailure {
	failure := wsUpstreamFailure{
		Message:    "Upstream websocket connect failed.",
		Type:       "server_error",
		Code:       "upstream_connect_failed",
		Retryable:  true,
		SleepKey:   true,
		CloseCode:  websocket.CloseTryAgainLater,
		StatusCode: http.StatusBadGateway,
	}
	var dialErr *wsUpstreamDialError
	if errors.As(err, &dialErr) {
		failure.Headers = copyAllowedWSErrorHeaders(dialErr.Headers)
		if dialErr.StatusCode > 0 {
			failure.StatusCode = dialErr.StatusCode
			failure.StatusExplicit = true
			// A key that auto-management just disabled is an account failure
			// whatever its status: another key may serve the request.
			failure.Retryable = isRetryableWSStatus(dialErr.StatusCode) || dialErr.KeyDisabled
			failure.SleepKey = failure.Retryable
		}
		message := strings.TrimSpace(dialErr.Error())
		if dialErr.StatusCode > 0 {
			message = fmt.Sprintf("Upstream websocket connect failed with status %d.", dialErr.StatusCode)
		}
		if message != "" {
			failure.Message = message
		}
		return failure
	}

	if err != nil {
		failure.Message = "Upstream websocket connect failed."
	}
	return failure
}

func classifyWSPassthroughRetryableReadFailure(err error) (wsUpstreamFailure, bool) {
	var closeErr *websocket.CloseError
	if !errors.As(err, &closeErr) || closeErr.Code != websocket.CloseTryAgainLater {
		return wsUpstreamFailure{}, false
	}

	return normalizeWSUpstreamFailure(wsUpstreamFailure{
		Message:    closeErr.Text,
		Type:       "server_error",
		Code:       "upstream_temporarily_unavailable",
		StatusCode: http.StatusServiceUnavailable,
		Retryable:  true,
		SleepKey:   true,
		CloseCode:  websocket.CloseTryAgainLater,
	}), true
}

func classifyWSUpstreamPayloadFailure(payload []byte) (wsUpstreamFailure, bool) {
	eventType := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	var errorPath string
	switch eventType {
	case "error":
		errorPath = "error"
	case "response.failed":
		errorPath = "response.error"
	default:
		return wsUpstreamFailure{}, false
	}

	message := strings.TrimSpace(gjson.GetBytes(payload, errorPath+".message").String())
	errType := strings.TrimSpace(gjson.GetBytes(payload, errorPath+".type").String())
	code := strings.TrimSpace(gjson.GetBytes(payload, errorPath+".code").String())
	if message == "" {
		message = strings.TrimSpace(gjson.GetBytes(payload, "message").String())
	}
	if errType == "" {
		errType = strings.TrimSpace(gjson.GetBytes(payload, "error_type").String())
	}
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(payload, "code").String())
	}
	statusCode := firstValidWSStatus(payload,
		"status",
		"status_code",
		errorPath+".status",
		errorPath+".status_code",
	)
	statusExplicit := statusCode > 0
	retryable := gjson.GetBytes(payload, errorPath+".retryable").Bool()
	errorFields, headers := extractWSErrorMetadata(payload, errorPath)

	if !retryable && statusCode > 0 {
		retryable = isRetryableWSStatus(statusCode)
	}
	if !retryable {
		retryable = isRetryableWSErrorType(errType) ||
			isRetryableWSErrorCode(code) ||
			isRetryableWSMessage(message)
	}

	if message == "" && errType == "" && code == "" && statusCode == 0 && !retryable {
		return wsUpstreamFailure{}, false
	}

	sleepKey := shouldSleepWSKey(statusCode, message, errType, code)
	if statusCode == 0 && retryable {
		if isRateLimitWSFailure(message, errType, code) {
			statusCode = http.StatusTooManyRequests
		} else {
			statusCode = http.StatusServiceUnavailable
		}
	}

	return normalizeWSUpstreamFailure(wsUpstreamFailure{
		Message:        message,
		Type:           errType,
		Code:           code,
		StatusCode:     statusCode,
		StatusExplicit: statusExplicit,
		Retryable:      retryable,
		SleepKey:       sleepKey,
		CloseCode:      websocket.CloseTryAgainLater,
		ErrorFields:    errorFields,
		Headers:        headers,
	}), true
}

func firstValidWSStatus(payload []byte, paths ...string) int {
	for _, path := range paths {
		result := gjson.GetBytes(payload, path)
		if !result.Exists() {
			continue
		}
		statusCode := int(result.Int())
		if statusCode >= 100 && statusCode <= 599 {
			return statusCode
		}
	}
	return 0
}

func extractWSErrorMetadata(payload []byte, errorPath string) (map[string]interface{}, map[string]interface{}) {
	var body map[string]interface{}
	if json.Unmarshal(payload, &body) != nil {
		return nil, nil
	}

	errorObject := nestedWSObject(body, errorPath)
	errorFields := copyAllowedWSErrorFields(errorObject)
	headers, _ := body["headers"].(map[string]interface{})
	return errorFields, copyAllowedWSErrorHeaders(headers)
}

func nestedWSObject(body map[string]interface{}, path string) map[string]interface{} {
	if len(body) == 0 || strings.TrimSpace(path) == "" {
		return nil
	}
	var current interface{} = body
	for _, segment := range strings.Split(path, ".") {
		object, ok := current.(map[string]interface{})
		if !ok {
			return nil
		}
		current, ok = object[segment]
		if !ok {
			return nil
		}
	}
	result, _ := current.(map[string]interface{})
	return result
}

func isRetryableWSStatus(statusCode int) bool {
	if statusCode <= 0 {
		return false
	}
	for _, candidate := range conf.StatusCodes {
		if candidate == statusCode {
			return true
		}
	}
	return false
}

func isRetryableWSErrorType(errType string) bool {
	errType = strings.ToLower(strings.TrimSpace(errType))
	switch errType {
	case "rate_limit_error", "server_error":
		return true
	default:
		return strings.Contains(errType, "rate_limit") || strings.Contains(errType, "quota") || strings.Contains(errType, "usage_limit")
	}
}

func isRetryableWSErrorCode(code string) bool {
	code = strings.ToLower(strings.TrimSpace(code))
	return strings.Contains(code, "rate_limit") ||
		strings.Contains(code, "quota") ||
		strings.Contains(code, "usage_limit") ||
		strings.Contains(code, "insufficient_quota")
}

func isRetryableWSMessage(message string) bool {
	message = strings.ToLower(strings.TrimSpace(message))
	return strings.Contains(message, "usage limit") ||
		strings.Contains(message, "rate limit") ||
		strings.Contains(message, "too many requests") ||
		strings.Contains(message, "insufficient quota") ||
		strings.Contains(message, "quota exceeded")
}

func isRateLimitWSFailure(message, errType, code string) bool {
	return isRetryableWSErrorCode(code) || isRetryableWSErrorCode(errType) || isRetryableWSMessage(message)
}

func shouldSleepWSKey(statusCode int, message, errType, code string) bool {
	if statusCode > 0 && isRetryableWSStatus(statusCode) {
		return true
	}
	return isRateLimitWSFailure(message, errType, code)
}

func (rt *openAIResponsesRuntime) allocateRequestN() int64 {
	if rt.acceptedTurns == 0 {
		return rt.session.requestN
	}
	return atomic.AddInt64(&rt.session.proxy.requestN, 1)
}

func (rt *openAIResponsesRuntime) markTurnAccepted() {
	rt.acceptedTurns++
}

func (rt *openAIResponsesRuntime) processResponseCreate(payload []byte) (*wsResponsesTurn, error) {
	if rt.session.user == nil {
		return nil, fmt.Errorf("websocket user is not initialized")
	}
	currentUser := rt.session.currentSessionUser()
	if currentUser == nil {
		return nil, newWSHTTPError(http.StatusForbidden, "Account is no longer available")
	}

	ownerConfig := conf.OwnerConfigs.GetOrLoadConfig(currentUser.OID)
	xModel := gjson.GetBytes(payload, "model").String()
	yModel := xModel
	var upstreamPayload []byte
	if xModel != "" {
		yModel = rt.session.proxy.getModelWithConfig(currentUser, xModel, ownerConfig)
		if yModel != "" && yModel != xModel {
			var err error
			upstreamPayload, err = sjson.SetBytes(payload, "model", yModel)
			if err != nil {
				return nil, fmt.Errorf("error setting websocket model using sjson: %w", err)
			}
		}
	}
	if upstreamPayload == nil {
		upstreamPayload = append([]byte(nil), payload...)
	}
	level := rt.session.proxy.getLevelWithConfig(currentUser, yModel, ownerConfig)
	limitModel, quota, err := rt.admitResponsesTurn(currentUser, ownerConfig, xModel, yModel)
	if err != nil {
		return nil, err
	}

	requestN := rt.allocateRequestN()
	rt.session.proxy.updateUser(currentUser)
	rt.markTurnAccepted()
	startedAt := time.Now()
	requestKind := codexRequestKindFromPayload(payload)
	usageSessionHash := rt.turnUsageSessionHash(payload)
	rt.session.proxy.resetSessionUsageForCompaction(currentUser.ID, usageSessionHash, requestKind, payload, startedAt)

	return &wsResponsesTurn{
		RequestN:           requestN,
		XModel:             xModel,
		YModel:             yModel,
		LimitModel:         limitModel,
		FundingSource:      quota.fundingSource(),
		TrackBusinessQuota: quota.shouldTrackBusinessUsage(),
		DesiredLevel:       level,
		UserSnapshot:       currentUser,
		StartedAt:          startedAt,
		Payload:            upstreamPayload,
		RequestedSpeed:     requestedSpeedFromBody(upstreamPayload),
		RequestKind:        requestKind,
		UsageSessionHash:   usageSessionHash,
	}, nil
}

// settleOpenTurn bills a turn whose response never ended from this relay's
// point of view. Settlement is shared with HTTP: content and the session's
// latest real usage estimate a turn, and a turn showing no model work is
// recorded without charge.
func (rt *openAIResponsesRuntime) settleOpenTurn() {
	if turn := rt.take(); turn != nil {
		rt.settle(turn)
	}
}

func (rt *openAIResponsesRuntime) settle(turn *wsResponsesTurn) {
	usage := rt.newTurnUsage(turn)
	rt.prepareTurnUsage(&usage, turn)
	fallback := turn.UsageFallback
	settleChatUsage(&usage, turn.Payload, &fallback)
	rt.session.emitUsage(usage)
}

func (rt *openAIResponsesRuntime) newTurnUsage(turn *wsResponsesTurn) Usage {
	return Usage{
		SecretKey:          rt.session.secretKey,
		XModel:             turn.XModel,
		YModel:             turn.YModel,
		LimitModel:         turn.LimitModel,
		FundingSource:      turn.FundingSource,
		TrackBusinessQuota: turn.TrackBusinessQuota,
		User:               turn.UserSnapshot,
		RequestN:           turn.RequestN,
		ProxyTime:          time.Since(turn.StartedAt),
		ResponseTime:       time.Since(turn.StartedAt),
		Level:              rt.key.Level,
		KeyID:              rt.key.ID,
		StatusCode:         http.StatusOK,
		Stream:             true,
		RequestedSpeed:     turn.RequestedSpeed,
		ResponseSpeed:      turn.ResponseSpeed,
		PromptDetails:      make(map[string]float64),
		CompletionDetails:  make(map[string]float64),
		CachedDetails:      make(map[string]float64),
	}
}

// turnUsage bills a turn from its terminal event.
func (rt *openAIResponsesRuntime) turnUsage(turn *wsResponsesTurn, body map[string]interface{}) Usage {
	usage := rt.newTurnUsage(turn)
	applyResponseBillingSpeed(&usage, body)

	response, _ := body["response"].(map[string]interface{})
	if response != nil {
		updateUsageResponseModelFromResponse(body, &usage)
	}
	if usageMap, owner, ok := firstCanonicalUsageEnvelope(body); ok {
		applyUsagePayload(&usage, usageMap)
		applyResponseOutputToolUsage(&usage, owner, &requestImageModel{body: turn.Payload})
	} else if response != nil {
		// Preserve tool accounting for terminal payloads that have no usage
		// envelope (the image/request fallbacks below still apply).
		applyResponseOutputToolUsage(&usage, response, &requestImageModel{body: turn.Payload})
	}
	applyImageGenerationRequestFallback(&usage, turn.Payload)
	rt.prepareTurnUsage(&usage, turn)
	if usage.UsageSource != usageSourceEstimated {
		fallback := turn.UsageFallback
		// The relay observes every frame, including this terminal one; direct
		// callers (tests) have only it.
		if fallback.frames == 0 {
			fallback.observeJSONValue(body)
		}
		settleChatUsage(&usage, turn.Payload, &fallback)
	}
	return usage
}

// prepareTurnUsage labels a websocket turn for settlement: the Codex request
// kind (sent in client_metadata) and the session prior for estimates.
func (rt *openAIResponsesRuntime) prepareTurnUsage(usage *Usage, turn *wsResponsesTurn) {
	if rt == nil || usage == nil || turn == nil {
		return
	}
	usage.RequestKind = turn.RequestKind
	usage.compaction = isCompactionRequest(usage.RequestKind, turn.Payload)
	usage.startedAt = turn.StartedAt
	if usage.User == nil || rt.session == nil {
		return
	}
	rt.session.proxy.attachSessionPrior(usage, usage.User.ID, turn.UsageSessionHash)
}

// turnUsageSessionHash scopes a websocket turn's usage to its session and,
// when known, its thread (Codex subagents share the parent's session).
func (rt *openAIResponsesRuntime) turnUsageSessionHash(payload []byte) string {
	if rt == nil {
		return ""
	}
	threadID := gjson.GetBytes(payload, "client_metadata.thread_id").String()
	if threadID == "" && rt.session != nil && rt.session.r != nil {
		threadID = rt.session.r.Header.Get("thread-id")
	}
	return usageSessionHash(rt.currentSessionHash(), threadID)
}

func failedResponseStatus(body map[string]interface{}, failure wsUpstreamFailure) int {
	if failure.StatusCode >= 400 && failure.StatusCode <= 599 {
		return failure.StatusCode
	}
	response, _ := body["response"].(map[string]interface{})
	errorBody, _ := response["error"].(map[string]interface{})
	for _, candidate := range []interface{}{
		body["status"], body["status_code"],
		response["status_code"],
		errorBody["status"], errorBody["status_code"],
	} {
		if value, ok := usageNumber(candidate); ok {
			statusCode := int(value)
			if value == float64(statusCode) && statusCode >= 400 && statusCode <= 599 {
				return statusCode
			}
		}
	}
	return http.StatusBadGateway
}

func hasUsableAuthoritativeResponseUsage(body map[string]interface{}) bool {
	usageMap, _, ok := firstCanonicalUsageEnvelope(body)
	if !ok || usageMap == nil {
		return false
	}
	snapshot := parseCanonicalUsageSnapshot(usageMap)
	// total_tokens is useful for consistency validation, but it cannot by itself
	// be priced because it does not identify the input/output split. Only fields
	// that applyUsagePayload can map into a billable quantity may authorize a
	// failed-terminal charge.
	values := []maybeFloat{
		snapshot.input,
		snapshot.output,
		snapshot.reasoning,
		snapshot.queryN,
	}
	hasPositiveBillableQuantity := false
	for _, value := range values {
		if !value.set {
			continue
		}
		if value.value < 0 || math.IsNaN(value.value) || math.IsInf(value.value, 0) {
			return false
		}
		if value.value > 0 {
			hasPositiveBillableQuantity = true
		}
	}
	if snapshot.total.set && (snapshot.total.value < 0 || math.IsNaN(snapshot.total.value) || math.IsInf(snapshot.total.value, 0)) {
		return false
	}
	for _, details := range []map[string]float64{snapshot.inputDetails, snapshot.outputDetails, snapshot.cacheDetails} {
		for _, value := range details {
			if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
				return false
			}
			if value > 0 {
				hasPositiveBillableQuantity = true
			}
		}
	}
	return hasPositiveBillableQuantity
}
