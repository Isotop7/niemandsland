package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultPhotonURL is the public Photon geocoder.
const DefaultPhotonURL = "https://photon.komoot.io/api/"

// photonLangs are the languages Photon can return names in.
var photonLangs = map[string]bool{"de": true, "en": true, "fr": true, "it": true}

// photonMinInterval keeps the public instance happy: at most one request
// per second.
const photonMinInterval = time.Second

// Suggestion is one geocoding result.
type Suggestion struct {
	Label string // full, human readable
	Name  string // short name, without the administrative tail
	Tail  string // administrative tail: postcode, city, state, country
	Lat   float64
	Lon   float64
}

// Photon is a client for the Photon geocoder with a small cache and a
// rate limiter.
type Photon struct {
	BaseURL string
	Client  *http.Client
	// Interval is the minimum time between two requests. Zero means the
	// default of one second; a negative value disables the limiter.
	Interval time.Duration

	mu    sync.Mutex
	cache map[string]photonEntry
	last  time.Time
}

type photonEntry struct {
	results []Suggestion
	at      time.Time
}

// Search geocodes query. lang is a two-letter language code; unsupported
// languages fall back to English.
func (p *Photon) Search(ctx context.Context, query, lang string, limit int) ([]Suggestion, error) {
	query = strings.TrimSpace(query)
	if len([]rune(query)) < 2 {
		return nil, nil
	}
	if limit <= 0 || limit > 10 {
		limit = 5
	}
	if !photonLangs[lang] {
		lang = "en"
	}
	// The limit is part of the key: a suggestion list (5) and a place
	// resolve (1) for the same text must not share an answer.
	key := lang + "|" + strconv.Itoa(limit) + "|" + strings.ToLower(query)

	p.mu.Lock()
	if e, ok := p.cache[key]; ok && time.Since(e.at) < 10*time.Minute {
		p.mu.Unlock()
		return e.results, nil
	}
	interval := p.Interval
	if interval == 0 {
		interval = photonMinInterval
	}
	wait := interval - time.Since(p.last)
	if wait < 0 {
		wait = 0
	}
	p.last = time.Now().Add(wait)
	p.mu.Unlock()
	if wait > 0 {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}

	base := p.BaseURL
	if base == "" {
		base = DefaultPhotonURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid Photon URL: %w", err)
	}
	q := u.Query()
	q.Set("q", query)
	q.Set("limit", strconv.Itoa(limit))
	q.Set("lang", lang)
	u.RawQuery = q.Encode()

	body, err := get(ctx, p.client(), u.String(), "application/json")
	if err != nil {
		return nil, err
	}

	var fc struct {
		Features []struct {
			Geometry struct {
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
			Properties map[string]any `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &fc); err != nil {
		return nil, fmt.Errorf("Photon returned an unreadable response")
	}

	out := make([]Suggestion, 0, len(fc.Features))
	for _, f := range fc.Features {
		c := f.Geometry.Coordinates
		if len(c) < 2 {
			continue
		}
		if err := ValidateCoord(c[1], c[0]); err != nil {
			continue
		}
		name, tail := photonLabel(f.Properties)
		label := name
		if tail != "" {
			label = name + ", " + tail
		}
		out = append(out, Suggestion{Label: label, Name: name, Tail: tail, Lat: c[1], Lon: c[0]})
	}

	p.mu.Lock()
	if p.cache == nil || len(p.cache) > 256 {
		p.cache = map[string]photonEntry{}
	}
	p.cache[key] = photonEntry{results: out, at: time.Now()}
	p.mu.Unlock()
	return out, nil
}

func (p *Photon) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func propString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return strings.TrimSpace(s)
}

// photonLabel builds a short name and an administrative tail from Photon
// properties.
func photonLabel(m map[string]any) (name, tail string) {
	name = propString(m, "name")
	street := propString(m, "street")
	house := propString(m, "housenumber")
	if street != "" {
		addr := street
		if house != "" {
			addr += " " + house
		}
		if name == "" {
			name = addr
		} else if !strings.Contains(name, street) {
			name += ", " + addr
		}
	}
	if name == "" {
		name = propString(m, "city")
	}
	if name == "" {
		name = "Unnamed place"
	}

	postcode := propString(m, "postcode")
	city := propString(m, "city")
	state := propString(m, "state")
	country := propString(m, "country")

	var parts []string
	if city != "" {
		if postcode != "" {
			city = postcode + " " + city
		}
		parts = append(parts, city)
	} else if postcode != "" {
		parts = append(parts, postcode)
	}
	if state != "" && state != city && !strings.Contains(name, state) {
		parts = append(parts, state)
	}
	if country != "" {
		parts = append(parts, country)
	}
	return name, strings.Join(parts, ", ")
}

// LangFromAcceptLanguage picks the first language tag in an Accept-Language
// header that Photon supports.
func LangFromAcceptLanguage(header string) string {
	for _, part := range strings.Split(header, ",") {
		tag := strings.TrimSpace(part)
		if i := strings.IndexAny(tag, ";-"); i >= 0 {
			tag = tag[:i]
		}
		tag = strings.ToLower(tag)
		if i := strings.Index(tag, "-"); i >= 0 {
			tag = tag[:i]
		}
		if photonLangs[tag] {
			return tag
		}
	}
	return "en"
}
