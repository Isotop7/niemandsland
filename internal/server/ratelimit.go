package server

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Demo rate limits, per client address. The hosted demo has no login, so the
// endpoints that reach the public BRouter and Photon instances are capped.
// Everything that only touches the demo's own data directory stays unlimited.
// Loop suggestions are the strictest because one request fans out into up to
// six BRouter calls.
const (
	demoGeocodePerMinute = 20
	demoGeocodeBurst     = 10
	demoPlanPerMinute    = 6
	demoPlanBurst        = 2
	demoSuggestPerMinute = 3
	demoSuggestBurst     = 2
)

// rateLimiter is a per-key token bucket. A key starts with burst tokens and
// gains rate tokens per second up to burst again, so a rider typing or
// pressing Plan a few times in a row is not stopped, while a script is.
type rateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*tokenBucket
}

type tokenBucket struct {
	tokens float64
	at     time.Time
}

// newRateLimiter allows perMinute requests per key on average with a burst
// of burst requests at once.
func newRateLimiter(perMinute, burst int) *rateLimiter {
	return &rateLimiter{
		rate:    float64(perMinute) / 60,
		burst:   float64(burst),
		buckets: make(map[string]*tokenBucket),
	}
}

// idleAfter is how long a bucket must have gone untouched before a sweep
// may drop it. An untouched bucket has refilled to burst anyway, so dropping
// it loses no state.
const idleAfter = 10 * time.Minute

// allow takes one token for key at time now and reports whether one was
// available.
func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) > 512 {
			l.sweep(now)
		}
		b = &tokenBucket{tokens: l.burst, at: now}
		l.buckets[key] = b
	} else if elapsed := now.Sub(b.at).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.at = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// sweep drops buckets untouched for idleAfter. Called with l.mu held.
func (l *rateLimiter) sweep(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.at) >= idleAfter {
			delete(l.buckets, k)
		}
	}
}

// demoPlanLimitNote, demoSuggestLimitNote and demoGeocodeLimitNote explain a
// demo rate limit, so the rider does not read it as the public services being
// down.
func demoPlanLimitNote() string {
	return fmt.Sprintf("Demo route planning is limited to %d a minute. Try again in a moment, or pick the sample route from the saved routes.", demoPlanPerMinute)
}

func demoSuggestLimitNote() string {
	return fmt.Sprintf("Demo loop suggestions are limited to %d a minute. Try again in a moment.", demoSuggestPerMinute)
}

func demoGeocodeLimitNote() string {
	return fmt.Sprintf("Demo place searches are limited to %d a minute. Try again in a moment.", demoGeocodePerMinute)
}

// clientIP returns the address a demo request counts against. Behind a
// reverse proxy requests arrive from a loopback or private address and the
// proxy appends the client address to X-Forwarded-For, so its last entry is
// the one to use. A direct client cannot reach the limiter from a loopback or
// private address, so its own forwarded header is ignored.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return host
	}
	if !ip.IsLoopback() && !ip.IsPrivate() {
		return ip.String()
	}
	values := r.Header.Values("X-Forwarded-For")
	if len(values) == 0 {
		return ip.String()
	}
	parts := strings.Split(values[len(values)-1], ",")
	if forwarded := net.ParseIP(strings.TrimSpace(parts[len(parts)-1])); forwarded != nil {
		return forwarded.String()
	}
	return ip.String()
}
