package geo

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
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

var (
	sharedGuardedOnce sync.Once
	sharedGuarded     *http.Client
	sharedPlainOnce   sync.Once
	sharedPlain       *http.Client
)

// guardedClient returns the process-wide guarded client. A new client per
// request would build a new connection pool (and its idle goroutines) for
// every route plan and every suggestion round; sharing one Transport keeps
// the pool alive and bounded by the idle timeouts below.
func guardedClient() *http.Client {
	sharedGuardedOnce.Do(func() {
		sharedGuarded = &http.Client{
			Timeout: 45 * time.Second,
			Transport: &http.Transport{
				DialContext:         publicDialer().DialContext,
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     60 * time.Second,
			},
		}
	})
	return sharedGuarded
}

// plainClient is the process-wide client for an explicit private BRouter:
// the same timeouts and pool limits without the dialer restriction.
func plainClient() *http.Client {
	sharedPlainOnce.Do(func() {
		sharedPlain = &http.Client{
			Timeout: 45 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        8,
				MaxIdleConnsPerHost: 4,
				IdleConnTimeout:     60 * time.Second,
			},
		}
	})
	return sharedPlain
}
