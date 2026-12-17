package handler

import (
	"bytes"
	"mime"
	"net/http"
	"strings"

	"xsi/pkg/gjson"
)

// requestBodyFields are the top-level fields the proxy reads from a JSON
// request body. processBody collects them in one pass: a separate gjson lookup
// per field rescans the body each time, and a key the client did not send is
// searched for through the whole body. The zero value means the body was not
// scanned; readers then look the field up in the body itself.
type requestBodyFields struct {
	scanned        bool
	ambiguous      bool
	model          string
	stream         bool
	promptCacheKey string
	speed          string
}

// scanRequestBodyFields returns exactly what a gjson lookup per field returns;
// ambiguous reports a field that occurs twice or under another letter case,
// which an upstream decoder may read differently.
func scanRequestBodyFields(body []byte) requestBodyFields {
	v, ambiguous := gjson.GetTopLevelBytesUnique(body, "model", "stream", "prompt_cache_key", "speed", "service_tier")
	f := requestBodyFields{
		scanned:        true,
		ambiguous:      ambiguous,
		model:          v[0].String(),
		stream:         v[1].Bool(),
		promptCacheKey: strings.TrimSpace(v[2].String()),
	}
	if f.speed = normalizeBillingSpeed(v[3].String()); f.speed == "" {
		f.speed = billingSpeedFromServiceTier(v[4].String())
	}
	return f
}

// requestedSpeed returns the billing speed of body, reusing the scan when the
// fields describe this body.
func (f requestBodyFields) requestedSpeed(body []byte) string {
	if f.scanned {
		return f.speed
	}
	return requestedSpeedFromBody(body)
}

// hasMediaType reports whether a Content-Type value names mediaType. Media
// types are case-insensitive; a mismatch here would hide the requested model
// from routing, access control and billing while the upstream still reads it.
func hasMediaType(contentType, mediaType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), mediaType)
}

// isJSONRequest reports a JSON request body.
func isJSONRequest(r *http.Request) bool {
	return hasMediaType(r.Header.Get("Content-Type"), "application/json")
}

// jsonObjectBody reports whether body starts with a JSON object, as a JSON
// request sent with another Content-Type does. Upstream decoders read that
// first object, so the proxy reads it too.
func jsonObjectBody(body []byte) bool {
	body = bytes.TrimLeft(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")), " \t\r\n")
	return len(body) > 0 && body[0] == '{'
}

// readableEncoding reports whether a body is in UTF-8, the one encoding the
// proxy reads (RFC 8259). Some decoders honour a charset parameter, and Python's
// json and Jackson detect UTF-16 and UTF-32 from the first bytes, so a body the
// proxy could not read the same way is refused instead of forwarded unread.
func readableEncoding(contentType string, body []byte) bool {
	if strings.IndexByte(contentType, ';') >= 0 {
		// A parameter list Go cannot parse (a repeated charset, say) may be read
		// differently elsewhere, so it is refused too.
		_, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			return false
		}
		switch strings.ToLower(params["charset"]) {
		case "", "utf-8", "utf8", "us-ascii":
		default:
			return false
		}
	}
	return !wideJSONObject(body)
}

// wideJSONObject reports a JSON object encoded in UTF-16 or UTF-32, detected
// the way Python's json.detect_encoding does.
func wideJSONObject(b []byte) bool {
	width, big := 0, false
	switch {
	case bytes.HasPrefix(b, []byte{0, 0, 0xfe, 0xff}):
		b, width, big = b[4:], 4, true
	case bytes.HasPrefix(b, []byte{0xff, 0xfe, 0, 0}):
		b, width = b[4:], 4
	case bytes.HasPrefix(b, []byte{0xfe, 0xff}):
		b, width, big = b[2:], 2, true
	case bytes.HasPrefix(b, []byte{0xff, 0xfe}):
		b, width = b[2:], 2
	case len(b) >= 4 && b[0] == 0:
		width, big = 2, true
		if b[1] == 0 {
			width = 4
		}
	case len(b) >= 4 && b[1] == 0:
		width = 4
		if b[2] != 0 || b[3] != 0 {
			width = 2
		}
	default:
		return false
	}
	for ; len(b) >= width; b = b[width:] {
		var c uint32
		for i := range width {
			if big {
				c = c<<8 | uint32(b[i])
			} else {
				c |= uint32(b[i]) << (8 * i)
			}
		}
		switch c {
		case ' ', '\t', '\r', '\n':
		case '{':
			return true
		default:
			return false
		}
	}
	return false
}
