package geo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// UserAgent identifies this client to the public routing services. It
// deliberately carries no contact details.
const UserAgent = "niemandsland/0.1 (bike trainer controller)"

// DefaultBRouterURL is the public BRouter instance.
const DefaultBRouterURL = "https://brouter.de/brouter"

// Profiles are the BRouter routing profiles offered in the UI.
var Profiles = []string{"trekking", "fastbike", "safety", "shortest"}

// ValidProfile reports whether p is an offered BRouter profile.
func ValidProfile(p string) bool {
	for _, v := range Profiles {
		if v == p {
			return true
		}
	}
	return false
}

// BRouter is a client for the BRouter HTTP API.
type BRouter struct {
	BaseURL string
	Client  *http.Client
	// AllowPrivate permits loopback and private-network destinations for a
	// user-run BRouter. Off by default so the editable settings URL cannot
	// be pointed at the local network. An injected Client is trusted as is.
	AllowPrivate bool
}

// RouteResult is the raw geometry returned by BRouter.
type RouteResult struct {
	Coords   []Coord
	Length   float64 // metres, as reported by BRouter
	Ascent   float64 // metres, as reported by BRouter
	Duration float64 // seconds
}

// Route calculates a route through places in order.
func (b *BRouter) Route(ctx context.Context, places []Place, profile string) (*RouteResult, error) {
	if len(places) < 2 {
		return nil, fmt.Errorf("a route needs a start and a destination")
	}
	if !ValidProfile(profile) {
		return nil, fmt.Errorf("unknown routing profile %q", profile)
	}
	parts := make([]string, len(places))
	for i, p := range places {
		if err := ValidateCoord(p.Lat, p.Lon); err != nil {
			return nil, err
		}
		parts[i] = formatLonLat(p.Lon, p.Lat)
	}
	q := url.Values{}
	q.Set("lonlats", strings.Join(parts, "|"))
	q.Set("profile", profile)
	q.Set("alternativeidx", "0")
	q.Set("format", "geojson")
	return b.fetch(ctx, q)
}

// Loop calculates a round trip that starts and ends at start. radius is the
// distance in metres from the start to the circle on which BRouter places
// its via points; the loop itself comes out several times longer. bearing
// picks the side of the start the loop opens towards.
func (b *BRouter) Loop(ctx context.Context, start Place, profile string, radius, bearing int) (*RouteResult, error) {
	if !ValidProfile(profile) {
		return nil, fmt.Errorf("unknown routing profile %q", profile)
	}
	if err := ValidateCoord(start.Lat, start.Lon); err != nil {
		return nil, err
	}
	if radius <= 0 {
		return nil, fmt.Errorf("a loop needs a positive radius")
	}
	bearing %= 360
	if bearing < 0 {
		bearing += 360
	}
	q := url.Values{}
	q.Set("lonlats", formatLonLat(start.Lon, start.Lat))
	q.Set("profile", profile)
	q.Set("alternativeidx", "0")
	q.Set("format", "geojson")
	// Round trips are an engine mode, not a profile. The fixed point count
	// is what the loop length estimate in the suggest package is calibrated
	// against.
	q.Set("engineMode", "4")
	q.Set("roundTripDistance", strconv.Itoa(radius))
	q.Set("roundTripPoints", "5")
	q.Set("direction", strconv.Itoa(bearing))
	return b.fetch(ctx, q)
}

// fetch sends a prepared query to BRouter and parses its GeoJSON reply.
func (b *BRouter) fetch(ctx context.Context, q url.Values) (*RouteResult, error) {
	base := b.BaseURL
	if base == "" {
		base = DefaultBRouterURL
	}
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("invalid BRouter URL: %w", err)
	}
	u.RawQuery = q.Encode()

	body, err := b.fetchBody(ctx, u.String())
	if err != nil {
		return nil, err
	}

	var fc struct {
		Features []struct {
			Geometry struct {
				Type        string      `json:"type"`
				Coordinates [][]float64 `json:"coordinates"`
			} `json:"geometry"`
			Properties map[string]any `json:"properties"`
		} `json:"features"`
	}
	if err := json.Unmarshal(body, &fc); err != nil {
		return nil, fmt.Errorf("BRouter returned an unreadable response")
	}
	if len(fc.Features) == 0 || len(fc.Features[0].Geometry.Coordinates) < 2 {
		return nil, fmt.Errorf("BRouter found no route between these points")
	}
	f := fc.Features[0]
	coords := make([]Coord, 0, len(f.Geometry.Coordinates))
	for _, c := range f.Geometry.Coordinates {
		if len(c) < 3 {
			return nil, fmt.Errorf("BRouter returned no elevation data for this route")
		}
		if err := ValidateCoord(c[1], c[0]); err != nil {
			return nil, fmt.Errorf("BRouter returned an invalid coordinate")
		}
		coords = append(coords, Coord{Lat: c[1], Lon: c[0], Ele: c[2]})
	}
	return &RouteResult{
		Coords:   coords,
		Length:   propFloat(f.Properties, "track-length"),
		Ascent:   propFloat(f.Properties, "filtered ascend"),
		Duration: propFloat(f.Properties, "total-time"),
	}, nil
}

// A BRouter instance kills the oldest running request when its worker pool is
// full ("operation killed by thread-priority-watchdog"). The killed request
// never ran long, so a short pause and another try usually gets the route.
const (
	brouterAttempts   = 3
	brouterRetryPause = 250 * time.Millisecond
)

// fetchBody GETs the prepared query, retrying a request that BRouter's
// thread watchdog killed. A kill means the instance was busy, not that the
// request was wrong.
func (b *BRouter) fetchBody(ctx context.Context, rawURL string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		body, err := get(ctx, b.client(), rawURL, "application/json")
		if err == nil {
			return body, nil
		}
		if !watchdogKilled(err) {
			return nil, err
		}
		if attempt >= brouterAttempts || ctx.Err() != nil {
			return nil, &BusyError{Err: err}
		}
		timer := time.NewTimer(time.Duration(attempt) * brouterRetryPause)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, &BusyError{Err: err}
		case <-timer.C:
		}
	}
}

// watchdogKilled reports whether BRouter answered with the error its thread
// watchdog writes when it kills a request on an overloaded instance.
func watchdogKilled(err error) bool {
	return err != nil && strings.Contains(err.Error(), "thread-priority-watchdog")
}

// BusyError reports that the routing service was too busy to answer. The
// message is meant for the interface; the cause is available through Unwrap
// for logging.
type BusyError struct {
	Err error
}

// Error names the action, not the host: a hostname at the start of a
// sentence is capitalised by the interface and reads like a typo.
func (e *BusyError) Error() string {
	return "the routing service is busy right now, try again in a minute"
}
func (e *BusyError) Unwrap() error { return e.Err }

// UnreachableError reports that a remote service could not be contacted.
// The message is meant for the interface; the cause is available through
// Unwrap for logging.
type UnreachableError struct {
	Host string
	Err  error
}

func (e *UnreachableError) Error() string { return "could not reach " + e.Host }
func (e *UnreachableError) Unwrap() error { return e.Err }

func (b *BRouter) client() *http.Client {
	if b.Client != nil {
		return b.Client
	}
	if b.AllowPrivate {
		return plainClient()
	}
	return guardedClient()
}

// propFloat reads a numeric property. BRouter sends numbers as strings.
func propFloat(m map[string]any, key string) float64 {
	switch v := m[key].(type) {
	case float64:
		return v
	case string:
		f, err := strconv.ParseFloat(v, 64)
		if err == nil {
			return f
		}
	}
	return 0
}

func formatLonLat(lon, lat float64) string {
	return strconv.FormatFloat(lon, 'f', 6, 64) + "," + strconv.FormatFloat(lat, 'f', 6, 64)
}

// get performs a GET request and returns the body, turning non-200
// responses into errors that are safe to show to the user.
func get(ctx context.Context, client *http.Client, rawURL, accept string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid request: %w", err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, &UnreachableError{Host: req.URL.Host, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("could not read the response from %s: %w", req.URL.Host, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, remoteError(req.URL.Host, resp.StatusCode, body)
	}
	return body, nil
}

func remoteError(host string, status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if i := strings.IndexAny(msg, "<{"); i >= 0 {
		msg = strings.TrimSpace(msg[:i])
	}
	if len(msg) > 200 || msg == "" {
		return fmt.Errorf("%s returned HTTP %d", host, status)
	}
	return fmt.Errorf("%s: %s", host, msg)
}
