package geo

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// IsPrivateHost reports whether host is a loopback or private IP literal, or
// a localhost name. Resolved names are checked when dialing instead.
func IsPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	if ip == nil {
		return false
	}
	return isPrivateIP(ip)
}

func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast()
}

// publicDialer refuses connections to loopback and private addresses after
// name resolution, so a public BRouter hostname cannot later resolve inward.
func publicDialer() *net.Dialer {
	d := &net.Dialer{Timeout: 30 * time.Second}
	d.Control = func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || isPrivateIP(ip) {
			return fmt.Errorf("refusing private BRouter destination %s", host)
		}
		return nil
	}
	return d
}

func guardedClient() *http.Client {
	return &http.Client{
		Timeout:   45 * time.Second,
		Transport: &http.Transport{DialContext: publicDialer().DialContext},
	}
}
