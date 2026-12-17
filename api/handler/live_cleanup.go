package handler

import (
	"context"
	"io"
	"log"
	"net/http"
	"time"

	"xsi/models"
)

// A failed observer must not leave a detached WebRTC session consuming voice
// minutes. The HTTP hangup also works when the sideband itself has failed.
func (p *ProxyHandler) hangupLiveSession(s *wsSession, key *models.Key, id string) {
	provider, err := getProviderURL(key)
	if err != nil || !validRealtimeCallID(id) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	target := realtimeProviderTarget(provider, liveSessionsPath+"/"+id+"/hangup", "")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
	if err != nil {
		return
	}
	req.Header = s.buildDialHeaders(key, target.Host)
	resp, err := p.proxyPool.transport.RoundTrip(req)
	if err != nil {
		log.Printf("Live hangup failed for user %d: %v", s.user.ID, err)
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		log.Printf("Live hangup returned HTTP %d for user %d", resp.StatusCode, s.user.ID)
	}
}
