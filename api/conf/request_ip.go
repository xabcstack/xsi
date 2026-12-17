package conf

import (
	"net"
	"net/http"
	"strings"
)

var trustedIPHeaders = []string{
	"X-Forwarded-For",
	"Cf-Connecting-Ip",
	"True-Client-IP",
	"X-Real-IP",
}

// ParseTrustedProxyNetworks parses TRUSTED_PROXY_CIDRS entries.
// Plain IPs are accepted and converted to single-host CIDRs.
func ParseTrustedProxyNetworks(raw string) []*net.IPNet {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	})

	nets := make([]*net.IPNet, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}

		if !strings.Contains(field, "/") {
			ip := net.ParseIP(field)
			if ip == nil {
				continue
			}
			if ip.To4() != nil {
				field += "/32"
			} else {
				field += "/128"
			}
		}

		_, network, err := net.ParseCIDR(field)
		if err != nil || network == nil {
			continue
		}
		nets = append(nets, network)
	}

	return nets
}

func parseIPToken(raw string) net.IP {
	raw = strings.TrimSpace(strings.Trim(raw, `"`))
	if raw == "" || strings.EqualFold(raw, "unknown") {
		return nil
	}

	if strings.HasPrefix(strings.ToLower(raw), "for=") {
		raw = strings.TrimSpace(raw[len("for="):])
		raw = strings.Trim(raw, `"`)
	}

	if host, _, err := net.SplitHostPort(raw); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			return ip
		}
	}

	if strings.HasPrefix(raw, "[") && strings.Contains(raw, "]") {
		if host, _, err := net.SplitHostPort(raw); err == nil {
			if ip := net.ParseIP(host); ip != nil {
				return ip
			}
		}
		raw = strings.TrimPrefix(raw, "[")
		raw = strings.TrimSuffix(raw, "]")
	}

	return net.ParseIP(raw)
}

func isTrustedProxy(ip net.IP) bool {
	if ip == nil {
		return false
	}
	for _, network := range TrustedProxyNetworks {
		if network != nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

// IsTrustedProxyAddress reports whether raw belongs to the configured trusted
// proxy networks.
func IsTrustedProxyAddress(raw string) bool {
	return isTrustedProxy(parseIPToken(raw))
}

// ShouldApplyIPSignupLimits reports whether signup anti-abuse should use this
// IP as a rate-limit key. If GetClientIP falls back to a trusted proxy address,
// using it would make all users behind that proxy share one abuse bucket.
func ShouldApplyIPSignupLimits(ip string) bool {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return false
	}
	return !IsTrustedProxyAddress(ip)
}

func clientIPFromXForwardedFor(raw string) net.IP {
	parts := strings.Split(raw, ",")
	ips := make([]net.IP, 0, len(parts))

	for _, part := range parts {
		if ip := parseIPToken(part); ip != nil {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		return nil
	}

	// Walk from the closest hop back to the client and stop at the first
	// address that is not one of our trusted proxies.
	for i := len(ips) - 1; i >= 0; i-- {
		if !isTrustedProxy(ips[i]) {
			return ips[i]
		}
	}

	return ips[0]
}

// GetClientIP resolves the caller IP. Forwarded headers are used only when the
// immediate peer is a configured trusted proxy.
func GetClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}

	remoteIP := parseIPToken(host)
	if remoteIP == nil {
		return host
	}

	if !isTrustedProxy(remoteIP) {
		return remoteIP.String()
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if ip := clientIPFromXForwardedFor(xff); ip != nil {
			return ip.String()
		}
	}

	for _, header := range trustedIPHeaders[1:] {
		if ip := parseIPToken(r.Header.Get(header)); ip != nil {
			return ip.String()
		}
	}

	return remoteIP.String()
}
