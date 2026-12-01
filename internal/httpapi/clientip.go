package httpapi

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// maxForwardedForBytes caps how much X-Forwarded-For text is parsed. A longer
// header is treated as malformed and ignored.
const maxForwardedForBytes = 2048

// clientIP returns the address to attribute a request to in the audit and
// request logs. Forwarding headers are caller-controlled, so they are honored
// only when the TCP peer is a configured trusted proxy.
func (s *Server) clientIP(r *http.Request) string {
	ip, ignoredForwarding := resolveClientIP(r, s.cfg.TrustedProxies)
	if ignoredForwarding {
		s.forwardingWarnOnce.Do(func() {
			s.logger.Warn("ignoring forwarding headers from an untrusted peer; set PHLOX_GW_TRUSTED_PROXIES to the reverse proxy address if this gateway runs behind one",
				"peer", ip)
		})
	}
	return ip
}

// resolveClientIP reports the client address and whether forwarding headers
// were present but ignored because the peer is not a trusted proxy.
func resolveClientIP(r *http.Request, trusted []netip.Prefix) (string, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	hasForwarding := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != ""

	peer, ok := parseForwardedAddr(host)
	if !ok {
		// Without a parseable peer address trust cannot be established.
		return host, hasForwarding
	}
	if !isTrustedProxy(peer, trusted) {
		return peer.String(), hasForwarding
	}

	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if strings.TrimSpace(forwarded) == "" {
		if realIP, ok := parseForwardedAddr(r.Header.Get("X-Real-IP")); ok {
			return realIP.String(), false
		}
		return peer.String(), false
	}
	if len(forwarded) > maxForwardedForBytes {
		return peer.String(), false
	}

	// Each proxy appends the address it received the request from, so the
	// chain is walked from the trusted edge (right) toward the client (left).
	// The first address that is not itself a trusted proxy is the client.
	// Entries further left were supplied by that client and are not trusted.
	client := peer
	parts := strings.Split(forwarded, ",")
	for i := len(parts) - 1; i >= 0; i-- {
		addr, ok := parseForwardedAddr(parts[i])
		if !ok {
			return client.String(), false
		}
		client = addr
		if !isTrustedProxy(addr, trusted) {
			break
		}
	}
	return client.String(), false
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// parseForwardedAddr parses one forwarding-chain entry. It accepts a bare
// IPv4 or IPv6 address, a bracketed IPv6 address, and either form with a port.
func parseForwardedAddr(value string) (netip.Addr, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	if addrPort, err := netip.ParseAddrPort(value); err == nil {
		return addrPort.Addr().Unmap().WithZone(""), true
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		if addr, err := netip.ParseAddr(value[1 : len(value)-1]); err == nil {
			return addr.Unmap().WithZone(""), true
		}
	}
	return netip.Addr{}, false
}
