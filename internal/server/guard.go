package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// hostRule is one allowed Host: a hostname or IP, with an optional port.
type hostRule struct {
	host string
	port string
}

type hostAllowlist []hostRule

// newHostAllowlist builds the Host allowlist. Empty entries mean loopback
// only; binding 0.0.0.0 must not make the app trust arbitrary Host headers.
func newHostAllowlist(entries []string) hostAllowlist {
	if len(entries) == 0 {
		entries = []string{"localhost", "127.0.0.1", "::1"}
	}
	rules := make(hostAllowlist, 0, len(entries))
	for _, entry := range entries {
		host, port, ok := splitHost(entry)
		if !ok {
			continue
		}
		rules = append(rules, hostRule{host: host, port: port})
	}
	return rules
}

// splitHost parses a Host header or allowlist entry into a normalized host
// and port. An entry without a port matches any port.
func splitHost(raw string) (host, port string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", false
	}
	if h, p, err := net.SplitHostPort(raw); err == nil {
		return normalizeHost(h), p, true
	}
	h := raw
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if strings.Contains(h, ":") && net.ParseIP(h) == nil {
		return "", "", false
	}
	if strings.ContainsAny(h, "/\\ @") {
		return "", "", false
	}
	return normalizeHost(h), "", true
}

func normalizeHost(h string) string {
	h = strings.ToLower(strings.TrimSuffix(h, "."))
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.String()
	}
	return h
}

func (a hostAllowlist) allows(host, port string) bool {
	for _, r := range a {
		if r.host != host {
			continue
		}
		if r.port == "" || r.port == port {
			return true
		}
	}
	return false
}

func (a hostAllowlist) allowsHost(raw string) (host, port string, ok bool) {
	host, port, ok = splitHost(raw)
	if !ok {
		return "", "", false
	}
	return host, port, a.allows(host, port)
}

// sameOriginOnly enforces the Host allowlist on every request and refuses
// state-changing cross-site requests. Without a login, DNS rebinding to
// 127.0.0.1 would otherwise let any web page drive the local API.
func sameOriginOnly(allowed hostAllowlist, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, port, ok := allowed.allowsHost(r.Host)
		if !ok {
			writeErrorPage(w, http.StatusForbidden, "host not allowed")
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "same-origin", "none":
		default:
			writeErrorPage(w, http.StatusForbidden, "cross-site request refused")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin == "null" {
				writeErrorPage(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
			u, err := url.Parse(origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				writeErrorPage(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
			oh, op, ok := splitHost(u.Host)
			if !ok || oh != host || op != port || !allowed.allows(oh, op) {
				writeErrorPage(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
