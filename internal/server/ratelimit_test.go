package server

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestRateLimiterBurstAndRefill(t *testing.T) {
	l := newRateLimiter(60, 3)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := range 3 {
		if !l.allow("a", now) {
			t.Fatalf("request %d inside the burst was denied", i+1)
		}
	}
	if l.allow("a", now) {
		t.Fatal("request over the burst was allowed")
	}
	// 60 a minute is one a second, so a second later one more is allowed.
	now = now.Add(time.Second)
	if !l.allow("a", now) {
		t.Fatal("request after one token refilled was denied")
	}
	if l.allow("a", now) {
		t.Fatal("second request in the same second was allowed")
	}
}

func TestRateLimiterSeparateKeys(t *testing.T) {
	l := newRateLimiter(60, 1)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	if !l.allow("a", now) {
		t.Fatal("first request denied")
	}
	if !l.allow("b", now) {
		t.Fatal("another key was limited by the first one")
	}
}

func TestRateLimiterRefillsToBurst(t *testing.T) {
	l := newRateLimiter(60, 2)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.allow("a", now)
	l.allow("a", now)
	// An hour later the bucket holds at most burst, not the whole hour.
	now = now.Add(time.Hour)
	if !l.allow("a", now) {
		t.Fatal("first request after refill was denied")
	}
	if !l.allow("a", now) {
		t.Fatal("second request after refill was denied")
	}
	if l.allow("a", now) {
		t.Fatal("bucket grew beyond the burst")
	}
}

func TestRateLimiterSweepsIdleBuckets(t *testing.T) {
	l := newRateLimiter(60, 1)
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for i := range 600 {
		key := string(rune('a'+i%26)) + strconv.Itoa(i)
		l.allow(key, base)
	}
	later := base.Add(2 * idleAfter)
	l.allow("fresh", later)
	if len(l.buckets) >= 600 {
		t.Errorf("idle buckets were not swept: %d left", len(l.buckets))
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"public remote ignores header", "203.0.113.7:5000", []string{"198.51.100.1"}, "203.0.113.7"},
		{"loopback proxy uses forwarded", "127.0.0.1:5000", []string{"198.51.100.1, 198.51.100.9"}, "198.51.100.9"},
		{"private proxy uses last header", "10.1.2.3:5000", []string{"198.51.100.1", "2001:db8::5"}, "2001:db8::5"},
		{"loopback without header", "127.0.0.1:5000", nil, "127.0.0.1"},
		{"garbage header falls back", "127.0.0.1:5000", []string{"not-an-ip"}, "127.0.0.1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.test/", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := clientIP(req); got != tc.want {
				t.Errorf("clientIP = %q, want %q", got, tc.want)
			}
		})
	}
}
