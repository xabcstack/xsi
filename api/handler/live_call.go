package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/http/httputil"
	"strconv"
	"time"

	"xsi/models"
	"xsi/pkg/gjson"

	"github.com/gorilla/websocket"
)

func (p *ProxyHandler) handleLiveSession(w http.ResponseWriter, r *http.Request, secretKey string, user *models.User, requestN int64, quota *requestQuotaState) {
	if normalizeRealtimeIngressPath(r.URL.Path) != liveSessionsPath {
		http.Error(w, "Unknown Live endpoint", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "Live requires POST for WebRTC or a WebSocket upgrade", http.StatusMethodNotAllowed)
		return
	}
	if _, err := liveAttachID(r); err != nil {
		writeLiveHTTPError(w, err)
		return
	}
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		http.Error(w, "Live WebRTC requires application/json", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, realtimeCallBodyLimit+1))
	if err != nil {
		http.Error(w, "Invalid Live request body", 400)
		return
	}
	root, config, err := parseLiveStart(body, true)
	if err != nil {
		writeLiveHTTPError(w, err)
		return
	}
	if err := restrictLiveFrontend(config); err != nil {
		writeLiveHTTPError(w, err)
		return
	}
	// The observer survives the POST response and belongs to the server's
	// managed WS lifecycle, with a bounded maximum duration.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), min(wsMaxConnDuration, time.Hour))
	s := &wsSession{
		proxy: p, adapter: openAILiveWSAdapter{}, r: r.Clone(ctx),
		user: cloneUserState(user), secretKey: secretKey, requestN: requestN, quota: quota,
		proxyStartTime: time.Now(), ctx: ctx, cancel: cancel,
	}
	binding, err := s.admitLiveStart(config)
	if err != nil {
		cancel()
		writeLiveHTTPError(w, err)
		return
	}
	key, _, _ := p.getKeyByRoundRobin(user, secretKey, binding.Level, requestN, "")
	if !liveProviderKey(key) || key.Level != binding.Level {
		cancel()
		http.Error(w, "No OpenAI Live project key at the configured model level", 503)
		return
	}
	provider, err := getProviderURL(key)
	if err != nil {
		cancel()
		writeLiveHTTPError(w, err)
		return
	}
	body, err = json.Marshal(root)
	if err != nil {
		cancel()
		writeLiveHTTPError(w, err)
		return
	}
	s.beforeClose = func(conn *websocket.Conn) {
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.close"}`))
	}
	if !p.registerWSSession(s) {
		cancel()
		http.Error(w, "Server is shutting down", 503)
		return
	}
	started := false
	upstreamID := ""
	defer func() {
		if !started {
			s.closeConnections()
			if upstreamID != "" {
				p.hangupLiveSession(s, key, upstreamID)
			}
			p.unregisterWSSession(s)
		}
	}()
	rt := &openAILiveRuntime{session: s, key: key, binding: binding, attached: true, meter: newLiveUsageMeter(s, binding, key.ID)}
	proxy := p.proxyPool.NewProxy(func(resp *http.Response) error {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil
		}
		defer resp.Body.Close()
		response, readErr := io.ReadAll(io.LimitReader(resp.Body, realtimeCallBodyLimit+1))
		if readErr != nil || len(response) > realtimeCallBodyLimit || !gjson.ValidBytes(response) {
			return fmt.Errorf("invalid Live session response")
		}
		id := gjson.GetBytes(response, "session.id").String()
		if validRealtimeCallID(id) {
			upstreamID = id
		}
		if !validRealtimeCallID(id) || gjson.GetBytes(response, "transport.type").String() != "webrtc" || gjson.GetBytes(response, "transport.sdp").String() == "" {
			return fmt.Errorf("Live response requires session.id and transport.sdp")
		}
		// This is a minimum, credited against the cumulative running duration.
		// Do not add another 15 seconds at session.closed.
		if err := rt.meter.recordSeconds(15); err != nil {
			return err
		}
		rt.binding, err = s.bindLiveSession(binding, id, key)
		if err != nil {
			return err
		}
		s.r.URL.Path, s.r.URL.RawPath = liveSessionsPath+"/"+id+"/attach", ""
		s.r.URL.RawQuery = ""
		s.r.Body = nil
		if err := s.ensureServerConnection(key); err != nil {
			return err
		}
		// Closing a sideband alone leaves the WebRTC audio session alive.
		// Always send the application-level close before releasing its socket.
		resp.Body = io.NopCloser(bytes.NewReader(response))
		resp.ContentLength = int64(len(response))
		resp.Header.Set("Content-Length", strconv.Itoa(len(response)))
		started = true
		go rt.observeWebRTC()
		return nil
	})
	proxy.Rewrite = func(preq *httputil.ProxyRequest) {
		rewriteRealtimeCallRequest(preq, provider, liveSessionsPath, "", key.SecretKey, body, "application/json")
		// Reading the JSON reply is required to bind its session ID.
		preq.Out.Header.Set("Accept-Encoding", "identity")
	}
	proxy.ServeHTTP(w, r)
}

func (rt *openAILiveRuntime) observeWebRTC() {
	s := rt.session
	defer s.proxy.unregisterWSSession(s)
	defer s.closeConnections()
	defer rt.meter.finish()
	defer func() {
		if !rt.meter.closed {
			s.proxy.hangupLiveSession(s, rt.key, rt.binding.UpstreamCallID)
		}
	}()
	s.mu.RLock()
	serverConn := s.serverConn
	s.mu.RUnlock()
	// On timeout request graceful finalization and allow final usage to drain.
	stop := context.AfterFunc(s.ctx, func() {
		_ = s.writeServerMessage(websocket.TextMessage, []byte(`{"type":"session.close"}`))
		_ = serverConn.SetReadDeadline(time.Now().Add(15 * time.Second))
	})
	defer stop()
	closing := false
	for {
		kind, body, err := readWSMessage(serverConn, wsMaxMessageBytes)
		if err != nil {
			if !isExpectedWSClose(err) {
				log.Printf("Live observer disconnected for user %d: %v", s.user.ID, err)
			}
			return
		}
		if closing {
			if kind == websocket.TextMessage {
				event := gjson.GetBytes(body, "type").String()
				if event == "session.closed" || event == "session.usage.updated" || event == "response.event" {
					if err := rt.meter.observe(event, body); err != nil {
						return
					}
				}
			}
		} else if _, err = rt.onServerMessage(kind, body); err != nil {
			log.Printf("Live observer finalizing for user %d: %v", s.user.ID, err)
			closing = true
			_ = s.writeServerMessage(websocket.TextMessage, []byte(`{"type":"session.close"}`))
			_ = serverConn.SetReadDeadline(time.Now().Add(15 * time.Second))
		}
		if rt.meter.closed {
			return
		}
	}
}
