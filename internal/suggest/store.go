package suggest

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"time"

	"niemandsland/internal/geo"
)

// Set is one generated group of candidates. It lives in memory until the
// rider picks one or it expires.
type Set struct {
	Token      string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Start      geo.Place
	Profile    string
	LengthM    float64
	Level      Level
	Candidates []Candidate
}

// Store keeps suggestion sets between the generate request and the pick.
type Store struct {
	mu    sync.Mutex
	sets  map[string]*Set
	order []string
	max   int
	ttl   time.Duration
	now   func() time.Time
}

// NewStore returns a store that keeps at most max sets for ttl each.
func NewStore(max int, ttl time.Duration) *Store {
	if max < 1 {
		max = 1
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &Store{
		sets: make(map[string]*Set),
		max:  max,
		ttl:  ttl,
		now:  time.Now,
	}
}

// Put stores a set and returns its token. The oldest set is dropped when
// the store is full.
func (s *Store) Put(set *Set) string {
	if set == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.prune(now)
	for len(s.order) >= s.max {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.sets, oldest)
	}
	set.Token = newToken()
	set.CreatedAt = now
	set.ExpiresAt = now.Add(s.ttl)
	s.sets[set.Token] = set
	s.order = append(s.order, set.Token)
	return set.Token
}

// Get returns a live set. An expired set is dropped and reported missing.
func (s *Store) Get(token string) (*Set, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set, ok := s.sets[token]
	if !ok {
		return nil, false
	}
	if !s.now().Before(set.ExpiresAt) {
		delete(s.sets, token)
		s.removeOrder(token)
		return nil, false
	}
	return set, true
}

func (s *Store) prune(now time.Time) {
	live := s.order[:0]
	for _, token := range s.order {
		set, ok := s.sets[token]
		if !ok || !now.Before(set.ExpiresAt) {
			delete(s.sets, token)
			continue
		}
		live = append(live, token)
	}
	s.order = live
}

func (s *Store) removeOrder(token string) {
	for i, t := range s.order {
		if t == token {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// tokenFallback makes the fallback unique even when crypto/rand fails twice
// in the same nanosecond.
var tokenFallback atomic.Uint64

// newToken is a random, unguessable handle for a suggestion set.
func newToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail in practice. A counter mixed with the
		// clock still gives every set its own handle, unlike the truncated
		// date the old fallback produced for a whole day.
		binary.LittleEndian.PutUint64(b[:], uint64(time.Now().UnixNano())^tokenFallback.Add(1))
	}
	return hex.EncodeToString(b[:])
}
