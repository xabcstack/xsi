package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
)

const realtimeCallBodyLimit = 4 * 1024 * 1024

func normalizeRealtimeIngressPath(requestPath string) string {
	clean := strings.TrimSuffix(requestPath, "/")
	for strings.HasPrefix(clean, "/v1/") {
		clean = strings.TrimPrefix(clean, "/v1")
	}
	return "/v1" + clean
}

func isRealtimeCallPath(requestPath string) bool {
	return normalizeRealtimeIngressPath(requestPath) == "/v1/realtime/calls"
}

func validRealtimeCallID(id string) bool {
	if id == "" || len(id) > 256 {
		return false
	}
	for _, c := range id {
		if !(c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// An invalid or ambiguous sideband identifier must never become a new session.
func realtimeCallID(r *http.Request) (string, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", fmt.Errorf("invalid realtime query")
	}
	clean := normalizeRealtimeIngressPath(r.URL.Path)
	ids, inQuery := query["call_id"]
	if inQuery {
		if clean != "/v1/realtime" || len(ids) != 1 || !validRealtimeCallID(ids[0]) {
			return "", fmt.Errorf("invalid realtime call ID")
		}
		return ids[0], nil
	}
	return "", nil
}

type realtimeCallPayload struct {
	body        []byte
	contentType string
	root        map[string]json.RawMessage
	session     map[string]json.RawMessage
	model       string
	multipart   bool
}

// Decode only call setup metadata. Unknown session fields and the SDP remain
// opaque; multipart stays multipart for the provider.
func parseRealtimeCallPayload(body []byte, contentType string) (*realtimeCallPayload, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, fmt.Errorf("invalid realtime content type")
	}
	p := &realtimeCallPayload{body: body, contentType: contentType}
	var sessionBytes []byte
	var sdp string
	switch mediaType {
	case "application/json":
		if err := json.Unmarshal(body, &p.root); err != nil {
			return nil, fmt.Errorf("invalid realtime call JSON")
		}
		sessionBytes = p.root["session"]
		if err := json.Unmarshal(p.root["sdp"], &sdp); err != nil {
			return nil, fmt.Errorf("realtime call requires an SDP offer")
		}
	case "multipart/form-data":
		p.multipart = true
		reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		fields := make(map[string][]byte, 2)
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, fmt.Errorf("invalid realtime multipart body")
			}
			name := part.FormName()
			if _, duplicate := fields[name]; duplicate || (name != "session" && name != "sdp") {
				return nil, fmt.Errorf("invalid or duplicate realtime call field")
			}
			value, err := io.ReadAll(part) // The whole decoded body is bounded first.
			if err != nil {
				return nil, fmt.Errorf("invalid realtime multipart field")
			}
			fields[name] = value
		}
		sessionBytes, sdp = fields["session"], string(fields["sdp"])
	default:
		return nil, fmt.Errorf("realtime call requires JSON or multipart/form-data")
	}
	if sdp == "" || json.Unmarshal(sessionBytes, &p.session) != nil || p.session == nil {
		return nil, fmt.Errorf("realtime call requires sdp and session")
	}
	if json.Unmarshal(p.session["model"], &p.model) != nil || strings.TrimSpace(p.model) == "" || len(p.model) > 256 {
		return nil, fmt.Errorf("realtime call session.model is required")
	}
	return p, nil
}

func (p *realtimeCallPayload) rewriteModel(model string) ([]byte, string, error) {
	p.session["model"], _ = json.Marshal(model)
	session, err := json.Marshal(p.session)
	if err != nil {
		return nil, "", err
	}
	if p.multipart {
		return rewriteMultipartField(p.body, p.contentType, "session", string(session), true)
	}
	p.root["session"] = session
	body, err := json.Marshal(p.root)
	return body, p.contentType, err
}

func extractRealtimeCallID(location string) string {
	parsed, err := url.Parse(location)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(parsed.Path, "/"), "/")
	id := parts[len(parts)-1]
	if !validRealtimeCallID(id) || len(parts) < 2 || (parts[len(parts)-2] != "calls" && parts[len(parts)-2] != "live") {
		return ""
	}
	return id
}
