// Package server serves the web interface: full pages for the browser and
// HTML fragments for htmx.
package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"math"
	"math/rand"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/ble"
	"niemandsland/internal/blelink"
	"niemandsland/internal/chart"
	"niemandsland/internal/climbs"
	"niemandsland/internal/demo"
	"niemandsland/internal/dreeve"
	"niemandsland/internal/efforts"
	"niemandsland/internal/favourites"
	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
	"niemandsland/internal/history"
	"niemandsland/internal/ride"
	"niemandsland/internal/routes"
	"niemandsland/internal/settings"
	"niemandsland/internal/suggest"
	"niemandsland/internal/tiles"
	"niemandsland/internal/units"
	"niemandsland/internal/version"
	"niemandsland/internal/workout"
	"niemandsland/web"
)

// Config configures a Server.
type Config struct {
	// DataDir holds routes, rides, the settings file and the favourites.
	DataDir string
	// PhotonURL is the geocoder base URL; empty means the public instance.
	PhotonURL string
	// HTTPClient is used for the routing and geocoding services.
	HTTPClient *http.Client
	Logger     *log.Logger
	// SuggestBearing returns the direction of the first suggested loop in
	// degrees. Tests set it to keep the request reproducible; nil means a
	// random bearing, so pressing the button again explores other sides.
	SuggestBearing func() float64
	// AllowedHosts lists the Host names (optionally host:port) the app
	// answers to. Empty means loopback only.
	AllowedHosts []string
	// AllowPrivateBRouter permits a BRouter URL on loopback or a private
	// network. Off by default.
	AllowPrivateBRouter bool
	// AllowPrivateDreeve permits a Dreeve URL on loopback or a private
	// network. Off by default; independent from AllowPrivateBRouter.
	AllowPrivateDreeve bool
	// DreeveAPIKey is the bearer token for the Dreeve API. It comes from the
	// environment only and is never stored in settings, logged, or returned
	// by any endpoint.
	DreeveAPIKey string
	// Demo marks the page as a demo and loads the mock Bluetooth stack.
	Demo bool
	// BLE picks the Bluetooth mode: "browser" (Web Bluetooth, the default),
	// "server" (the host's BlueZ adapter) or "auto" (server when the adapter
	// answers, else browser). Demo always stays on browser mode.
	BLE string
	// BLEAdapter names the BlueZ adapter for server mode (hci0 when empty).
	BLEAdapter string
	// BLECentral is the Bluetooth central for server mode. Nil means the
	// platform central; tests inject the blelink Fake.
	BLECentral blelink.Central
	// AuthToken is an opt-in shared secret. When set, every request except
	// the exempt ones needs the bearer token or the session cookie from
	// /login. Empty disables authentication.
	AuthToken string
}

// Server wires the stores, the upstream services and the templates.
type Server struct {
	cfg         Config
	tpl         *template.Template
	historyTpl  *template.Template
	rideTpl     *template.Template
	verifyTpl   *template.Template
	routes      *routes.Store
	rides       *ride.Store
	settings    *settings.Store
	favourites  *favourites.Store
	workouts    *workout.Store
	suggestions *suggest.Store
	brouter     *geo.BRouter
	photon      *geo.Photon
	dreeve      *dreeve.Client
	bearing     func() float64
	allowed     hostAllowlist
	handler     http.Handler
	log         *log.Logger
	unitsMu     sync.RWMutex
	unitsCache  string

	// serviceWorker is the embedded sw.js with a hash of the shell assets in
	// its cache name, computed once at startup (see pwa.go).
	serviceWorker []byte

	// loginLimit caps sign-in attempts per client address so the token
	// cannot be guessed online. Nil when authentication is off.
	loginLimit *rateLimiter

	// Server-side Bluetooth (issue #86). ble is nil in browser mode;
	// bleMode is what the boot JSON tells the page to load. bleProbeFailed
	// records that server mode was asked for and the adapter did not
	// answer, so the 409 can say which of the two it is; the probe error
	// itself (D-Bus paths) only goes to the log (issue #103).
	ble            *ble.Session
	bleMode        string
	bleProbeFailed bool
	done           chan struct{}
	closed         sync.Once

	// Demo rate limits, per client address, guarding the endpoints that call
	// BRouter or Photon. All three are nil outside demo mode.
	demoGeocode *rateLimiter
	demoPlan    *rateLimiter
	demoSuggest *rateLimiter

	// dreeveMu serialises background Dreeve uploads so one slow instance
	// cannot stack goroutines.
	dreeveMu sync.Mutex
	// dreeveSweepSem caps concurrent startup-sweep uploads so an instance
	// with many pending rides cannot spawn unbounded goroutines.
	dreeveSweepSem chan struct{}
}

// allowed reports whether a request may call BRouter or Photon. Outside demo
// mode it always is; in demo mode the limiter caps it per client address.
func allowed(l *rateLimiter, r *http.Request) bool {
	if l == nil {
		return true
	}
	return l.allow(clientIP(r), time.Now())
}

// New builds a Server.
func New(cfg Config) (*Server, error) {
	if cfg.DataDir == "" {
		cfg.DataDir = "data"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(log.Writer(), "", log.LstdFlags)
	}

	routeStore, err := routes.NewStore(filepath.Join(cfg.DataDir, "routes"))
	if err != nil {
		return nil, err
	}
	if cfg.Demo {
		if err := demo.EnsureSample(routeStore); err != nil {
			return nil, fmt.Errorf("demo route: %w", err)
		}
	}
	rideStore, err := ride.NewStore(filepath.Join(cfg.DataDir, "rides"))
	if err != nil {
		return nil, err
	}
	workoutStore, err := workout.NewStore(filepath.Join(cfg.DataDir, "workouts"))
	if err != nil {
		return nil, err
	}
	tpl, err := template.New("").Funcs(templateFuncs).ParseFS(web.FS,
		"templates/layout.gohtml", "templates/index.gohtml", "templates/partials/*.gohtml")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	historyTpl, err := tpl.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone templates: %w", err)
	}
	if _, err := historyTpl.ParseFS(web.FS, "templates/history.gohtml"); err != nil {
		return nil, fmt.Errorf("parse history template: %w", err)
	}
	rideTpl, err := tpl.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone ride templates: %w", err)
	}
	if _, err := rideTpl.ParseFS(web.FS, "templates/ride.gohtml"); err != nil {
		return nil, fmt.Errorf("parse ride template: %w", err)
	}
	verifyTpl, err := tpl.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone templates: %w", err)
	}
	if _, err := verifyTpl.ParseFS(web.FS, "templates/verify.gohtml"); err != nil {
		return nil, fmt.Errorf("parse verify template: %w", err)
	}
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, fmt.Errorf("static files: %w", err)
	}
	// The system mime table does not know the manifest extension everywhere.
	if err := mime.AddExtensionType(".webmanifest", "application/manifest+json"); err != nil {
		return nil, fmt.Errorf("manifest mime type: %w", err)
	}

	bearing := cfg.SuggestBearing
	if bearing == nil {
		//nolint:gosec // A loop bearing is not security-sensitive.
		bearing = func() float64 { return float64(rand.Intn(360)) }
	}
	allowed := newHostAllowlist(cfg.AllowedHosts)
	swBody, err := buildServiceWorker(web.FS)
	if err != nil {
		logger.Printf("service worker: %v", err)
	}
	var loginLimit *rateLimiter
	if cfg.AuthToken != "" {
		loginLimit = newRateLimiter(loginPerMinute, loginBurst)
	}
	s := &Server{
		cfg:            cfg,
		tpl:            tpl,
		historyTpl:     historyTpl,
		rideTpl:        rideTpl,
		verifyTpl:      verifyTpl,
		routes:         routeStore,
		rides:          rideStore,
		settings:       settings.NewStore(filepath.Join(cfg.DataDir, "settings.json")),
		favourites:     favourites.NewStore(filepath.Join(cfg.DataDir, "favourites.json")),
		workouts:       workoutStore,
		suggestions:    suggest.NewStore(20, 30*time.Minute),
		brouter:        &geo.BRouter{Client: cfg.HTTPClient, AllowPrivate: cfg.AllowPrivateBRouter},
		photon:         &geo.Photon{BaseURL: cfg.PhotonURL, Client: cfg.HTTPClient},
		dreeve:         &dreeve.Client{APIKey: cfg.DreeveAPIKey, Client: cfg.HTTPClient},
		bearing:        bearing,
		allowed:        allowed,
		log:            logger,
		serviceWorker:  swBody,
		loginLimit:     loginLimit,
		bleMode:        "browser",
		done:           make(chan struct{}),
		dreeveSweepSem: make(chan struct{}, 4),
	}
	if cfg.Demo {
		s.demoGeocode = newRateLimiter(demoGeocodePerMinute, demoGeocodeBurst)
		s.demoPlan = newRateLimiter(demoPlanPerMinute, demoPlanBurst)
		s.demoSuggest = newRateLimiter(demoSuggestPerMinute, demoSuggestBurst)
	}

	// Resolve the Bluetooth mode. Server mode needs the host's BlueZ
	// adapter to answer; when it does not, the app still starts (route
	// planning works without Bluetooth) and falls back to browser mode
	// with the reason in the boot JSON. Auto mode probes the same way.
	mode := cfg.BLE
	if mode == "" {
		mode = "browser"
	}
	if cfg.Demo {
		mode = "browser"
	}
	if mode == "server" || mode == "auto" {
		central := cfg.BLECentral
		if central == nil {
			central = blelink.New(cfg.BLEAdapter)
		}
		if err := central.Probe(); err != nil {
			logger.Printf("ble: server mode unavailable, using browser mode: %v", err)
			s.bleProbeFailed = true
		} else {
			s.ble = ble.NewSession(central)
			s.bleMode = "server"
			adapter := cfg.BLEAdapter
			if adapter == "" {
				adapter = "hci0"
			}
			logger.Printf("ble: server mode on adapter %s", adapter)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /static/", cacheStatic(http.StripPrefix("/static/", http.FileServerFS(static))))
	mux.HandleFunc("GET /manifest.webmanifest", s.handleManifest)
	mux.HandleFunc("GET /sw.js", s.handleServiceWorker)
	mux.HandleFunc("GET /offline", s.handleOffline)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("GET /geocode", s.handleGeocode)
	mux.HandleFunc("GET /favourites", s.handleFavouritesList)
	mux.HandleFunc("POST /favourites", s.handleFavouriteCreate)
	mux.HandleFunc("DELETE /favourites/{id}", s.handleFavouriteDelete)
	mux.HandleFunc("GET /partials/routes", s.handleRoutesList)
	mux.HandleFunc("GET /partials/route-empty", s.handleRouteEmpty)
	mux.HandleFunc("POST /routes", s.handleRouteCreate)
	mux.HandleFunc("POST /routes/import", s.handleRouteImport)
	mux.HandleFunc("GET /routes/{id}", s.handleRouteGet)
	mux.HandleFunc("PATCH /routes/{id}", s.handleRouteRename)
	mux.HandleFunc("POST /routes/{id}/reverse", s.handleRouteReverse)
	mux.HandleFunc("GET /routes/{id}/gpx", s.handleRouteGPX)
	mux.HandleFunc("DELETE /routes/{id}", s.handleRouteDelete)

	mux.HandleFunc("POST /suggestions", s.handleSuggest)
	mux.HandleFunc("POST /suggestions/{token}/pick/{index}", s.handleSuggestPick)

	mux.HandleFunc("GET /partials/rides", s.handleRidesList)
	mux.HandleFunc("POST /api/rides", s.handleRideCreate)
	mux.HandleFunc("GET /rides/export.zip", s.handleRidesExport)
	mux.HandleFunc("POST /backup/import", s.handleBackupImport)
	mux.HandleFunc("GET /rides/{id}", s.handleRidePage)
	mux.HandleFunc("GET /rides/{id}/card", s.handleRideCard)
	mux.HandleFunc("GET /rides/{id}/fit", s.handleRideFIT)
	mux.HandleFunc("PATCH /rides/{id}", s.handleRideRename)
	mux.HandleFunc("DELETE /rides/{id}", s.handleRideDelete)
	mux.HandleFunc("POST /rides/{id}/dreeve", s.handleRideDreeveUpload)
	mux.HandleFunc("GET /rides/{id}/dreeve/import", s.handleRideDreeveImport)

	mux.HandleFunc("GET /history", s.handleHistory)
	mux.HandleFunc("GET /verify", s.handleVerify)

	if cfg.AuthToken != "" {
		mux.HandleFunc("GET /login", s.handleLoginPage)
		mux.HandleFunc("POST /login", s.handleLoginSubmit)
		mux.HandleFunc("POST /logout", s.handleLogout)
	}

	mux.HandleFunc("GET /settings", s.handleSettings)
	mux.HandleFunc("POST /settings", s.handleSettingsSave)
	mux.HandleFunc("POST /settings/reset", s.handleSettingsReset)

	mux.HandleFunc("GET /workouts", s.handleWorkoutsList)
	mux.HandleFunc("POST /workouts", s.handleWorkoutCreate)
	mux.HandleFunc("DELETE /workouts/{id}", s.handleWorkoutDelete)
	mux.HandleFunc("POST /api/workouts", s.handleWorkoutBuild)
	mux.HandleFunc("PUT /api/workouts/{id}", s.handleWorkoutUpdate)

	// Server-side Bluetooth: the event stream and the command endpoints.
	// In browser mode they answer 409; the page never calls them there.
	mux.HandleFunc("GET /ble/events", s.handleBLEEvents)
	mux.HandleFunc("POST /ble/scan", s.handleBLEScan)
	mux.HandleFunc("POST /ble/connect", s.handleBLEConnect)
	mux.HandleFunc("POST /ble/disconnect", s.handleBLEDisconnect)
	mux.HandleFunc("POST /ble/control", s.handleBLEControl)

	// Map tiles come from a fixed OpenStreetMap URL through the app; its
	// disk cache under data/tiles/osm serves them again without a network.
	tileHandler := tiles.NewHandler(filepath.Join(cfg.DataDir, "tiles"), cfg.HTTPClient, logger)
	mux.Handle("GET /tiles/", tileHandler)

	s.handler = securityHeaders(sameOriginOnly(allowed, s.authGate(mux)))

	// Retry rides left pending a Dreeve upload by a previous process exit.
	s.sweepDreevePending()

	return s, nil
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// --- view models -----------------------------------------------------------

type profileOption struct {
	Value string
	Label string
}

var profileOptions = []profileOption{
	{"trekking", "Trekking: balanced"},
	{"fastbike", "Fast bike: road"},
	{"safety", "Safety: quiet roads"},
	{"shortest", "Shortest"},
}

type routeRow struct {
	routes.Summary
	// Best holds the best efforts of the stored rides on this route. A route
	// never fully ridden leaves Fastest nil, so the row shows no record.
	Best     efforts.Best
	Units    string
	Editing  bool
	EditName string
	Error    string
}

// routeImportData is the GPX import form with the error of a rejected
// upload; the form is rendered again so the rider can pick another file.
type routeImportData struct {
	Error string
}

type rideRow struct {
	ride.Summary
	Units            string
	Editing          bool
	EditName         string
	Error            string
	DreeveState      *dreeveState
	DreeveConfigured bool
}

// rideCardData carries the unit system into the saved-ride card.
type rideCardData struct {
	ride.Summary
	Units            string
	DreeveState      *dreeveState
	DreeveConfigured bool
}

type routesListData struct {
	OOB    bool
	Units  string
	Routes []routeRow
	// Error is shown above the list: set when the directory could not be
	// read, or when a route action (reverse, delete) failed and the error
	// is retargeted here so it sits where the rider clicked.
	Error string
	// Warning names files that could not be read, instead of hiding them.
	Warning string
}

type ridesListData struct {
	OOB              bool
	Units            string
	Rides            []rideRow
	Error            string
	Warning          string
	DreeveConfigured bool
}

type settingsFormData struct {
	Settings settings.Settings
	Errors   map[string]string
	// Error is a form-wide failure that belongs to no single field.
	Error string
	// LoadError is set when the stored settings could not be read; the form
	// shows defaults and only an explicit reset may replace a corrupt file.
	LoadError string
	Corrupt   bool
	Saved     bool
	Boot      string
	// DreeveKeySet tells the settings UI whether an API key is configured,
	// without ever exposing the key itself.
	DreeveKeySet bool
}

// newSettingsFormData builds a settingsFormData with the Dreeve key status
// filled in from the server config.
func (s *Server) newSettingsFormData(set settings.Settings) settingsFormData {
	return settingsFormData{
		Settings:     set,
		Errors:       map[string]string{},
		DreeveKeySet: s.cfg.DreeveAPIKey != "",
	}
}

type historyPageData struct {
	Report       history.Report
	RidesList    ridesListData
	TimeBars     chart.HistoryBars
	DistanceBars chart.HistoryBars
	AscentBars   chart.HistoryBars
	TSSBars      chart.HistoryBars
	PowerLine    chart.HistoryLine
	HRLine       chart.HistoryLine
}

type ridePageData struct {
	Summary          ride.Summary
	Chart            chart.RideChart
	HasTrace         bool
	DreeveState      *dreeveState
	DreeveConfigured bool
}

type pageData struct {
	Boot            string
	Theme           string
	Units           string
	Demo            bool
	DemoRoute       string
	BLEMode         string
	Profiles        []profileOption
	RoutesList      routesListData
	RouteImport     routeImportData
	RidesList       ridesListData
	WorkoutsList    workoutsListData
	SettingsForm    settingsFormData
	SettingsWarning string
	Auth            bool
	History         *historyPageData
	HistoryPage     bool
	Ride            *ridePageData
	RidePage        bool
	VerifyPage      bool
}

type routeCardData struct {
	Route       *routes.Route
	Units       string
	Chart       chart.Chart
	Climbs      []climbs.Climb
	JSON        string
	OOB         bool
	RoutesList  routesListData
	ImportOOB   bool
	RouteImport routeImportData
	Best        efforts.Best
}

// newRouteCardData builds the card for a saved route: the profile feeds both
// the chart and the climb list so bands and entries always agree. mode is the
// display unit system; the stored route stays metric. list is passed by value;
// setting list.Units here only affects the copy stored in the returned struct,
// not the caller's variable.
func newRouteCardData(route *routes.Route, json string, oob bool, list routesListData, mode string, best efforts.Best) routeCardData {
	profile := route.GeoProfile()
	c := chart.NewWithUnits(profile, mode)
	found := climbs.Detect(profile)
	c.SetClimbs(found)
	if list.Units == "" {
		list.Units = mode
	}
	return routeCardData{
		Route:      route,
		Units:      mode,
		Chart:      c,
		Climbs:     found,
		JSON:       json,
		OOB:        oob,
		RoutesList: list,
		Best:       best,
	}
}

type suggestionCard struct {
	Index      int
	ColorIndex int
	Route      *routes.Route
	JSON       string
	Chart      chart.Mini
	LevelLabel string
	LevelClass string
}

type suggestionsListData struct {
	Token          string
	Units          string
	Cards          []suggestionCard
	StartLabel     string
	LengthText     string
	RequestedLabel string
}

type errorData struct {
	Message string
}

type suggestionsData struct {
	Field   string
	Results []geo.Suggestion
	Note    string
}

type favouritesData struct {
	Field string
	Items []favourites.Favourite
	Note  string
}

// favSavedEvent is sent in the HX-Trigger header after a successful save.
type favSavedEvent struct {
	Field   string `json:"field"`
	Name    string `json:"name"`
	Existed bool   `json:"existed"`
}

var templateFuncs = template.FuncMap{
	"version":          func() string { return version.Version },
	"demoPlanLimit":    func() int { return demoPlanPerMinute },
	"demoSuggestLimit": func() int { return demoSuggestPerMinute },
	"demoGeocodeLimit": func() int { return demoGeocodePerMinute },
	"km":               func(m float64, mode string) string { return strconv.FormatFloat(units.Distance(m, mode), 'f', 1, 64) },
	"m":                func(v float64, mode string) string { return strconv.FormatFloat(units.Elevation(v, mode), 'f', 0, 64) },
	"pct":              func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) },
	"ratio":            func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) },
	"num":              func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) },
	"speed":            func(v float64, mode string) string { return strconv.FormatFloat(units.Speed(v, mode), 'f', 1, 64) },
	"distUnit":         units.DistanceUnit,
	"eleUnit":          units.ElevationUnit,
	"speedUnit":        units.SpeedUnit,
	"distWord":         units.DistanceWord,
	"eleWord":          units.ElevationWord,
	"loopLength":       units.FormatLoopLength,
	"duration": func(ms int64) string {
		total := ms / 1000
		if total < 0 {
			total = 0
		}
		h, m, sec := total/3600, (total%3600)/60, total%60
		if h > 0 {
			return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
		}
		return fmt.Sprintf("%d:%02d", m, sec)
	},
	"datetime": func(t time.Time) string { return t.Local().Format("2 Jan 2006, 15:04") },
	"deref": func(p *int) string {
		if p == nil {
			return "–"
		}
		return strconv.Itoa(*p)
	},
	"avg": func(p *float64) string {
		if p == nil {
			return "–"
		}
		return strconv.FormatFloat(*p, 'f', 0, 64)
	},
}

// bootJSON is the settings the browser needs for the simulation, plus the
// Bluetooth mode so the page loads the right client (ble.js or
// serverble.js). It travels in #boot and is swapped back in after settings
// saves, so the mode must be part of it.
func (s *Server) bootJSON(set settings.Settings) string {
	data, err := json.Marshal(struct {
		RiderKG    float64 `json:"riderKg"`
		BikeKG     float64 `json:"bikeKg"`
		MaxGrade   float64 `json:"maxGrade"`
		Crr        float64 `json:"crr"`
		Cw         float64 `json:"cw"`
		EstPowerW  float64 `json:"estPowerW"`
		FTPW       float64 `json:"ftpW"`
		Units      string  `json:"units"`
		AutoPause  bool    `json:"autoPause"`
		PowerAvg3s bool    `json:"powerAvg3s"`
		SoundCues  bool    `json:"soundCues"`
		BLEMode    string  `json:"bleMode"`
	}{set.RiderKG, set.BikeKG, set.MaxGrade, set.Crr, set.Cw(), set.EstPowerW, set.FTPW, unitsMode(set.Units), set.AutoPause, set.PowerAvg3s, set.SoundCues, s.bleMode})
	if err != nil {
		return "{}"
	}
	return string(data)
}

// Close stops the Bluetooth session and the event streams. The HTTP server
// shutdown calls it so long-lived SSE connections end instead of waiting
// out the shutdown timeout.
func (s *Server) Close() error {
	s.closed.Do(func() {
		close(s.done)
		if s.ble != nil {
			s.ble.Close()
		}
	})
	return nil
}

// --- helpers ---------------------------------------------------------------

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	s.renderTpl(w, s.tpl, name, data)
}

func (s *Server) renderTpl(w http.ResponseWriter, tpl *template.Template, name string, data any) {
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Printf("render %s: %v", name, err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := buf.WriteTo(w); err != nil {
		s.log.Printf("write %s: %v", name, err)
	}
}

func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// requireHTMX redirects plain browser requests for fragments to the page.
func requireHTMX(w http.ResponseWriter, r *http.Request) bool {
	if isHTMX(r) {
		return true
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return false
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// errorChain joins the messages of an error and everything it wraps, so
// the log keeps the cause while the interface shows the short message.
// Wrapped errors usually repeat their cause; those repeats are dropped.
func errorChain(err error) string {
	var b strings.Builder
	for e := err; e != nil; e = errors.Unwrap(e) {
		msg := e.Error()
		if b.Len() > 0 {
			if strings.HasSuffix(b.String(), ": "+msg) {
				continue
			}
			b.WriteString(": ")
		}
		b.WriteString(msg)
	}
	return b.String()
}

// sentence upper-cases the first letter and adds a full stop, so internal
// error text reads as a message in the interface.
func sentence(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return "Something went wrong."
	}
	r, size := utf8.DecodeRuneInString(msg)
	if r == utf8.RuneError {
		return msg
	}
	msg = string(unicode.ToUpper(r)) + msg[size:]
	if !strings.HasSuffix(msg, ".") && !strings.HasSuffix(msg, "!") && !strings.HasSuffix(msg, "?") {
		msg += "."
	}
	return msg
}

func (s *Server) loadSettings() (settings.Settings, error) {
	set, err := s.settings.Load()
	if err != nil {
		s.log.Printf("settings: %v", err)
	}
	return set, err
}

// unitsMode returns the display unit system, falling back to metric for an
// unknown or empty value.
func unitsMode(mode string) string {
	if mode == units.Imperial {
		return units.Imperial
	}
	return units.Metric
}

// displayUnits returns the cached display unit system, loading it from
// disk on first use. The cache is invalidated when settings are saved.
func (s *Server) displayUnits() string {
	s.unitsMu.RLock()
	cached := s.unitsCache
	s.unitsMu.RUnlock()
	if cached != "" {
		return cached
	}
	// Double-checked: another goroutine may have populated the cache between
	// the read lock above and this write lock.
	s.unitsMu.Lock()
	defer s.unitsMu.Unlock()
	if s.unitsCache != "" {
		return s.unitsCache
	}
	set, _ := s.loadSettings()
	s.unitsCache = unitsMode(set.Units)
	return s.unitsCache
}

// invalidateUnitsCache clears the cached display unit system so the next
// render reloads it from disk.
func (s *Server) invalidateUnitsCache() {
	s.unitsMu.Lock()
	s.unitsCache = ""
	s.unitsMu.Unlock()
}

// demoRoute returns the sample route ID in demo mode, so the page loads it
// on its first visit, and an empty string otherwise.
func (s *Server) demoRoute() string {
	if !s.cfg.Demo {
		return ""
	}
	return demo.SampleID
}

// --- page ------------------------------------------------------------------

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	set, setErr := s.loadSettings()
	form := s.newSettingsFormData(set)
	var warning string
	if setErr != nil {
		form.LoadError = "The saved settings could not be read. The values below are defaults."
		form.Corrupt = errors.Is(setErr, settings.ErrCorrupt)
		warning = "Saved settings could not be read; defaults are in use. Open Settings to reset them."
	}
	mode := unitsMode(set.Units)
	s.render(w, "layout", pageData{
		Boot:            s.bootJSON(set),
		Theme:           themeFor(r),
		Units:           mode,
		Demo:            s.cfg.Demo,
		DemoRoute:       s.demoRoute(),
		BLEMode:         s.bleMode,
		Profiles:        profileOptions,
		RoutesList:      s.routesList(mode, false),
		RidesList:       s.ridesList(mode, false),
		WorkoutsList:    s.workoutsList("", ""),
		SettingsForm:    form,
		SettingsWarning: warning,
		Auth:            s.cfg.AuthToken != "",
	})
}

type skippedItem struct {
	ID     string
	Reason string
}

func skippedWarning(noun string, skipped []skippedItem) string {
	if len(skipped) == 0 {
		return ""
	}
	plural := "file"
	if len(skipped) != 1 {
		plural = "files"
	}
	shown := skipped
	extra := 0
	if len(shown) > 5 {
		extra = len(shown) - 5
		shown = shown[:5]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d %s %s could not be read: ", len(skipped), noun, plural)
	for i, s := range shown {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(s.ID)
		if s.Reason != "" {
			b.WriteString(" (")
			b.WriteString(s.Reason)
			b.WriteString(")")
		}
	}
	if extra > 0 {
		fmt.Fprintf(&b, " and %d more", extra)
	}
	b.WriteString(".")
	return b.String()
}

// The two list helpers keep a read failure visible instead of rendering an
// empty list that looks like an empty history. Files that were skipped get
// a warning above the usable entries.
func (s *Server) routesList(mode string, oob bool) routesListData {
	mode = unitsMode(mode)
	listing, err := s.routes.ListDetailed()
	if err != nil {
		s.log.Printf("list routes: %v", err)
		return routesListData{OOB: oob, Units: mode, Error: "Saved routes could not be listed."}
	}
	items := make([]skippedItem, len(listing.Skipped))
	for i, sk := range listing.Skipped {
		items[i] = skippedItem{ID: sk.ID, Reason: sk.Reason}
	}
	best := s.bestEfforts(listing.Routes)
	rows := make([]routeRow, len(listing.Routes))
	for i, sum := range listing.Routes {
		rows[i] = routeRow{Summary: sum, Best: best[sum.ID], Units: mode}
	}
	return routesListData{OOB: oob, Units: mode, Routes: rows, Warning: skippedWarning("saved route", items)}
}

// bestEfforts derives the best effort per route from the stored ride
// summaries, one read of the ride store for the whole list. A failed read
// returns nil, so Known stays false and views hide the best-effort line
// instead of claiming there is none.
func (s *Server) bestEfforts(rs []routes.Summary) map[string]efforts.Best {
	if len(rs) == 0 {
		return nil
	}
	summaries, err := s.rides.List()
	if err != nil {
		s.log.Printf("list rides for best efforts: %v", err)
		return nil
	}
	refs := make([]efforts.Route, len(rs))
	for i, r := range rs {
		refs[i] = efforts.Route{ID: r.ID, Length: r.Length}
	}
	return efforts.Build(summaries, refs)
}

// bestFor is bestEfforts for a single route, used where only one card is
// rendered.
func (s *Server) bestFor(id string, length float64) efforts.Best {
	return s.bestEfforts([]routes.Summary{{ID: id, Length: length}})[id]
}

// bestFor returns the best effort for id from a rendered routes list, so a
// card saved next to a list reuses the list's ride-store read.
func (d routesListData) bestFor(id string) efforts.Best {
	for _, row := range d.Routes {
		if row.ID == id {
			return row.Best
		}
	}
	return efforts.Best{}
}

func (s *Server) ridesList(mode string, oob bool) ridesListData {
	mode = unitsMode(mode)
	set, _ := s.loadSettings()
	dreeveOK := s.dreeveConfigured(set)
	listing, err := s.rides.ListDetailed()
	if err != nil {
		s.log.Printf("list rides: %v", err)
		return ridesListData{OOB: oob, Units: mode, Error: "Saved rides could not be listed.", DreeveConfigured: dreeveOK}
	}
	items := make([]skippedItem, len(listing.Skipped))
	for i, sk := range listing.Skipped {
		items[i] = skippedItem{ID: sk.ID, Reason: sk.Reason}
	}
	rows := make([]rideRow, len(listing.Rides))
	for i, sum := range listing.Rides {
		rows[i] = rideRow{Summary: sum, Units: mode, DreeveState: s.loadDreeveState(sum.ID), DreeveConfigured: dreeveOK}
	}
	return ridesListData{OOB: oob, Units: mode, Rides: rows, Warning: skippedWarning("ride summary", items), DreeveConfigured: dreeveOK}
}

// themeCookie holds the colour scheme the rider picked in the header.
const themeCookie = "nl_theme"

// themeFor returns the theme for the request: the saved choice, or the
// dark cockpit.
func themeFor(r *http.Request) string {
	if c, err := r.Cookie(themeCookie); err == nil {
		if c.Value == "light" || c.Value == "dark" {
			return c.Value
		}
	}
	return "dark"
}

// --- routes ----------------------------------------------------------------

func (s *Server) handleRoutesList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "routes_list", s.routesList(s.displayUnits(), false))
}

func (s *Server) handleRouteEmpty(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "route_empty", nil)
}

// routeError reports a failed plan.
func (s *Server) routeError(w http.ResponseWriter, err error) {
	s.log.Printf("plan route: %s", errorChain(err))
	s.render(w, "route_error", errorData{Message: "The route could not be planned. " + sentence(err.Error())})
}

// handleRouteCreate plans a route. In demo mode the request is rate-limited
// per client address before anything reaches the upstream services.
func (s *Server) handleRouteCreate(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	if !allowed(s.demoPlan, r) {
		s.render(w, "route_error", errorData{Message: demoPlanLimitNote()})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.routeError(w, errors.New("the form could not be read"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	profile := r.FormValue("profile")
	if !geo.ValidProfile(profile) {
		profile = "trekking"
	}

	from, err := s.resolvePlace(ctx, r, "from")
	if err != nil {
		s.routeError(w, err)
		return
	}
	var via []geo.Place
	if strings.TrimSpace(r.FormValue("via_label")) != "" {
		v, err := s.resolvePlace(ctx, r, "via")
		if err != nil {
			s.routeError(w, err)
			return
		}
		via = append(via, v)
	}
	to, err := s.resolvePlace(ctx, r, "to")
	if err != nil {
		s.routeError(w, err)
		return
	}

	places := make([]geo.Place, 0, len(via)+2)
	places = append(places, from)
	places = append(places, via...)
	places = append(places, to)

	brouter := *s.brouter
	set, _ := s.loadSettings()
	brouter.BaseURL = set.BRouterURL
	result, err := brouter.Route(ctx, places, profile)
	if err != nil {
		s.routeError(w, err)
		return
	}
	profilePoints, err := geo.BuildProfile(result.Coords)
	if err != nil {
		s.routeError(w, errors.New("the route is too short to ride"))
		return
	}

	route := routes.New(shortLabel(from)+" → "+shortLabel(to), profile, from, to, via, profilePoints)
	if err := s.routes.Save(route); err != nil {
		if !fsutil.Installed(err) {
			s.log.Printf("save route: %v", err)
			s.routeError(w, errors.New("the route could not be saved"))
			return
		}
		s.log.Printf("save route: installed without durable sync: %v", err)
	}
	mode := unitsMode(set.Units)
	list := s.routesList(mode, true)
	s.render(w, "route_card", newRouteCardData(route, route.ClientJSON(), true, list, mode, list.bestFor(route.ID)))
}

// The range of loop lengths the interface offers, in metres. The client
// clamps to the same bounds; this is the server-side validation.
const (
	suggestLengthMin     = 5000.0
	suggestLengthMax     = 100000.0
	suggestLengthStep    = 5000.0
	suggestLengthDefault = 20000.0
)

// parseSuggestLength accepts any length inside the allowed range, snapped to
// 5 km; anything missing, unparsable or outside the range falls back to
// 20 km.
func parseSuggestLength(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < suggestLengthMin || v > suggestLengthMax {
		return suggestLengthDefault
	}
	return math.Round(v/suggestLengthStep) * suggestLengthStep
}

func (s *Server) suggestError(w http.ResponseWriter, message string) {
	s.render(w, "suggestions_error", errorData{Message: message})
}

// handleSuggest generates loops around the start point and renders them as
// cards. Each candidate carries its route JSON, so the browser can draw all
// of them on the map at once. In demo mode the request is rate-limited per
// client address, because each one fans out into several BRouter calls.
func (s *Server) handleSuggest(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	if !allowed(s.demoSuggest, r) {
		s.suggestError(w, demoSuggestLimitNote())
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		s.suggestError(w, "The form could not be read.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()

	if strings.TrimSpace(r.FormValue("from_label")) == "" {
		s.suggestError(w, "Enter a start point for the loops.")
		return
	}
	from, err := s.resolvePlace(ctx, r, "from")
	if err != nil {
		s.suggestError(w, sentence(err.Error()))
		return
	}
	profile := r.FormValue("profile")
	if !geo.ValidProfile(profile) {
		profile = "trekking"
	}
	length := parseSuggestLength(r.FormValue("length"))
	level := suggest.ParseLevel(r.FormValue("intensity"))

	brouter := *s.brouter
	appSettings, _ := s.loadSettings()
	brouter.BaseURL = appSettings.BRouterURL
	candidates, err := suggest.Generate(ctx, &brouter, suggest.Options{
		Start:        from,
		Profile:      profile,
		LengthM:      length,
		Level:        level,
		Name:         shortLabel(from) + " loop",
		StartBearing: s.bearing(),
		Calls:        suggest.Calls,
		CallTimeout:  30 * time.Second,
	})
	if err != nil {
		s.log.Printf("suggest loops: %s", errorChain(err))
		if errors.Is(err, context.DeadlineExceeded) {
			s.suggestError(w, "The loop router took too long. Try again in a moment.")
			return
		}
		s.suggestError(w, "Loops could not be suggested. "+sentence(err.Error()))
		return
	}
	if len(candidates) == 0 {
		// A deadline that expired with every call failing looks the same as
		// "nothing fits"; name the real cause.
		if ctx.Err() != nil {
			s.suggestError(w, "The loop router took too long. Try again in a moment.")
			return
		}
		s.suggestError(w, "No loops matched near "+shortLabel(from)+". Try another length or intensity.")
		return
	}

	set := &suggest.Set{Start: from, Profile: profile, LengthM: length, Level: level, Candidates: candidates}
	token := s.suggestions.Put(set)
	mode := unitsMode(appSettings.Units)
	cards := make([]suggestionCard, len(candidates))
	for i, c := range candidates {
		cards[i] = suggestionCard{
			Index:      i,
			ColorIndex: i % 3,
			Route:      c.Route,
			JSON:       c.Route.ClientJSON(),
			Chart:      chart.MiniProfile(c.Route.GeoProfile()),
			LevelLabel: c.Level.Label(),
			LevelClass: c.Level.Class(),
		}
	}
	s.render(w, "suggestions_list", suggestionsListData{
		Token:          token,
		Units:          mode,
		Cards:          cards,
		StartLabel:     shortLabel(from),
		LengthText:     units.FormatLoopLength(length, mode),
		RequestedLabel: level.Label(),
	})
}

// suggestPickError keeps a failed pick inside the suggestion block. The
// active route card must survive a stale token.
func (s *Server) suggestPickError(w http.ResponseWriter, message string) {
	w.Header().Set("HX-Retarget", "#suggestions")
	s.suggestError(w, message)
}

// handleSuggestPick saves the chosen candidate exactly like a planned
// route, so the normal route card and saved-routes list take over.
func (s *Server) handleSuggestPick(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	set, ok := s.suggestions.Get(r.PathValue("token"))
	if !ok {
		s.suggestPickError(w, "These suggestions have expired. Generate new loops.")
		return
	}
	idx, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || idx < 0 || idx >= len(set.Candidates) {
		s.suggestPickError(w, "These suggestions have expired. Generate new loops.")
		return
	}
	route := set.Candidates[idx].Route
	if err := s.routes.Save(route); err != nil {
		if !fsutil.Installed(err) {
			s.log.Printf("save suggested route: %v", err)
			s.suggestPickError(w, "The route could not be saved.")
			return
		}
		s.log.Printf("save suggested route: installed without durable sync: %v", err)
	}
	mode := s.displayUnits()
	list := s.routesList(mode, true)
	s.render(w, "route_card", newRouteCardData(route, route.ClientJSON(), true, list, mode, list.bestFor(route.ID)))
}

// resolvePlace reads a place from the form: the coordinates of a picked
// suggestion when present, otherwise the typed text is geocoded.
func (s *Server) resolvePlace(ctx context.Context, r *http.Request, field string) (geo.Place, error) {
	label := strings.TrimSpace(r.FormValue(field + "_label"))
	if label == "" {
		return geo.Place{}, errors.New("enter a start and a destination")
	}
	if utf8.RuneCountInString(label) > 200 {
		return geo.Place{}, errors.New("a place name is limited to 200 characters")
	}
	lat, errLat := strconv.ParseFloat(strings.TrimSpace(r.FormValue(field+"_lat")), 64)
	lon, errLon := strconv.ParseFloat(strings.TrimSpace(r.FormValue(field+"_lon")), 64)
	if errLat == nil && errLon == nil && geo.ValidateCoord(lat, lon) == nil {
		return geo.Place{Label: label, Lat: lat, Lon: lon}, nil
	}
	lang := geo.LangFromAcceptLanguage(r.Header.Get("Accept-Language"))
	results, err := s.photon.Search(ctx, label, lang, 1)
	if err != nil {
		return geo.Place{}, fmt.Errorf("could not look up %q: %w", label, err)
	}
	if len(results) == 0 {
		return geo.Place{}, fmt.Errorf("could not find %q", label)
	}
	return geo.Place{Label: results[0].Label, Lat: results[0].Lat, Lon: results[0].Lon}, nil
}

// shortLabel keeps the part of a place label before the first comma.
func shortLabel(p geo.Place) string {
	label := p.Label
	if i := strings.IndexByte(label, ','); i >= 0 {
		label = label[:i]
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "Unnamed place"
	}
	if utf8.RuneCountInString(label) > 60 {
		runes := []rune(label)
		label = string(runes[:60]) + "…"
	}
	return label
}

func (s *Server) handleRouteGet(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	route, err := s.routes.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, routes.ErrNotFound) {
			s.log.Printf("get route: %v", err)
		}
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "route_error", errorData{Message: "That route no longer exists."})
		return
	}
	mode := s.displayUnits()
	s.render(w, "route_card", newRouteCardData(route, route.ClientJSON(), false, routesListData{}, mode, s.bestFor(route.ID, route.Length)))
}

func (s *Server) handleRouteRename(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	raw := r.FormValue("name")
	route, err := s.routes.Get(id)
	if err != nil {
		if !errors.Is(err, routes.ErrNotFound) {
			s.log.Printf("rename route: %v", err)
		}
		http.Error(w, "route not found", http.StatusNotFound)
		return
	}
	mode := s.displayUnits()
	sum := route.Summary()
	name, cerr := fsutil.CleanName(raw)
	if cerr != nil {
		s.render(w, "route_row", routeRow{Summary: sum, Best: s.bestFor(sum.ID, sum.Length), Units: mode, Editing: true, EditName: raw, Error: sentence(cerr.Error())})
		return
	}
	updated, err := s.routes.Rename(id, name)
	if err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("rename route: installed without durable sync: %v", err)
		} else {
			s.log.Printf("rename route: %v", err)
			s.render(w, "route_row", routeRow{Summary: sum, Best: s.bestFor(sum.ID, sum.Length), Units: mode, Editing: true, EditName: raw, Error: "The route could not be renamed."})
			return
		}
	}
	s.render(w, "route_row", routeRow{Summary: updated, Best: s.bestFor(updated.ID, updated.Length), Units: mode})
}

func (s *Server) handleRouteGPX(w http.ResponseWriter, r *http.Request) {
	route, err := s.routes.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, routes.ErrNotFound) {
			s.log.Printf("gpx route: %v", err)
		}
		http.Error(w, "route not found", http.StatusNotFound)
		return
	}
	data, err := route.GPX()
	if err != nil {
		s.log.Printf("gpx route: %v", err)
		http.Error(w, "the GPX file could not be built", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/gpx+xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="niemandsland-route-`+route.ID+`.gpx"`)
	if _, err := w.Write(data); err != nil { //nolint:gosec // GPX is XML-escaped by Route.GPX.
		s.log.Printf("gpx route: write: %v", err)
	}
}

func (s *Server) handleRouteDelete(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	if err := s.routes.Delete(r.PathValue("id")); err != nil {
		if !errors.Is(err, routes.ErrNotFound) {
			s.log.Printf("delete route: %v", err)
		}
		http.Error(w, "route not found", http.StatusNotFound)
		return
	}
	s.render(w, "routes_list", s.routesList(s.displayUnits(), false))
}

// handleRouteImport accepts a GPX upload, resamples it locally (no routing
// service is contacted) and saves the result as a new route. A rejected
// upload re-renders the import form in place with a message, so the file
// picker stays usable.
func (s *Server) handleRouteImport(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	reject := func(message string) {
		w.Header().Set("HX-Retarget", "#route-import")
		s.render(w, "route_import", routeImportData{Error: message})
	}
	r.Body = http.MaxBytesReader(w, r.Body, routes.MaxGPXBytes+64<<10)
	//nolint:gosec // G120: the body is capped by MaxBytesReader above and the memory limit is set.
	// Memory limit matches the body cap so uploads never spill to temp files.
	if err := r.ParseMultipartForm(routes.MaxGPXBytes + 64<<10); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			reject("The GPX file is too large.")
			return
		}
		reject("The upload could not be read. Pick a GPX file and try again.")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	file, _, err := r.FormFile("gpx")
	if err != nil {
		reject("Pick a GPX file to import.")
		return
	}
	defer func() { _ = file.Close() }()

	parsed, err := routes.ParseGPX(file)
	if err != nil {
		s.log.Printf("import GPX: %v", err)
		if errors.Is(err, routes.ErrNotGPX) {
			reject("That file is not a GPX track.")
			return
		}
		if errors.Is(err, routes.ErrTooLarge) {
			reject("The GPX file is too large.")
			return
		}
		reject("The GPX file could not be used. " + sentence(err.Error()))
		return
	}
	prof, err := geo.BuildProfile(parsed.Coords)
	if err != nil {
		s.log.Printf("import GPX: build profile: %v", err)
		reject("The GPX track is too short to ride.")
		return
	}
	first := parsed.Coords[0]
	last := parsed.Coords[len(parsed.Coords)-1]
	route := routes.New(parsed.Name, "trekking",
		geo.Place{Label: "Start", Lat: first.Lat, Lon: first.Lon},
		geo.Place{Label: "Finish", Lat: last.Lat, Lon: last.Lon},
		nil, prof)
	if err := s.routes.Save(route); err != nil {
		if !fsutil.Installed(err) {
			s.log.Printf("save imported route: %v", err)
			reject("The route could not be saved.")
			return
		}
		s.log.Printf("save imported route: installed without durable sync: %v", err)
	}
	mode := s.displayUnits()
	list := s.routesList(mode, true)
	card := newRouteCardData(route, route.ClientJSON(), true, list, mode, list.bestFor(route.ID))
	card.ImportOOB = true
	s.render(w, "route_card", card)
}

// handleRouteReverse saves a reversed copy of a stored route and returns
// it as the active card. The original route is not touched.
func (s *Server) handleRouteReverse(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	mode := s.displayUnits()
	route, err := s.routes.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, routes.ErrNotFound) {
			s.log.Printf("reverse route: %v", err)
		}
		// Retarget to the routes list so the error sits where the rider
		// clicked and the stale entry disappears from the fresh render.
		// outerHTML swap replaces the whole div; innerHTML would nest a
		// duplicate #routes-list inside the existing one. Headers must be
		// set before WriteHeader.
		w.Header().Set("HX-Retarget", "#routes-list")
		w.Header().Set("HX-Reswap", "outerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		list := s.routesList(mode, false)
		list.Error = "That route no longer exists."
		s.render(w, "routes_list", list)
		return
	}
	rev, err := route.Reversed()
	if err != nil {
		s.log.Printf("reverse route %s: %v", route.ID, err)
		w.Header().Set("HX-Retarget", "#routes-list")
		w.Header().Set("HX-Reswap", "outerHTML")
		list := s.routesList(mode, false)
		list.Error = "The route could not be reversed."
		s.render(w, "routes_list", list)
		return
	}
	if err := s.routes.Save(rev); err != nil {
		if !fsutil.Installed(err) {
			s.log.Printf("save reversed route: %v", err)
			w.Header().Set("HX-Retarget", "#routes-list")
			w.Header().Set("HX-Reswap", "outerHTML")
			list := s.routesList(mode, false)
			list.Error = "The reversed route could not be saved."
			s.render(w, "routes_list", list)
			return
		}
		s.log.Printf("save reversed route: installed without durable sync: %v", err)
	}
	list := s.routesList(mode, true)
	s.render(w, "route_card", newRouteCardData(rev, rev.ClientJSON(), true, list, mode, list.bestFor(rev.ID)))
}

func (s *Server) handleGeocode(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	field := r.URL.Query().Get("field")
	if !validPlaceField(field) {
		http.Error(w, "unknown field", http.StatusBadRequest)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get(field + "_label"))
	data := suggestionsData{Field: field}
	if utf8.RuneCountInString(query) < 2 {
		s.render(w, "suggestions", data)
		return
	}
	if !allowed(s.demoGeocode, r) {
		data.Note = demoGeocodeLimitNote()
		s.render(w, "suggestions", data)
		return
	}
	lang := geo.LangFromAcceptLanguage(r.Header.Get("Accept-Language"))
	results, err := s.photon.Search(r.Context(), query, lang, 5)
	if err != nil {
		s.log.Printf("geocode %q: %v", query, err)
		data.Note = "Places could not be looked up right now."
	} else if len(results) == 0 {
		data.Note = "No matches."
	} else {
		data.Results = results
	}
	s.render(w, "suggestions", data)
}

// validPlaceField reports whether field names one of the three place
// inputs of the route form.
func validPlaceField(field string) bool {
	return field == "from" || field == "via" || field == "to"
}

// --- favourites ------------------------------------------------------------

// renderFavourites answers with the favourites dropdown of one field. The
// current list is shown together with note, so a failed save never hides
// what is already stored.
func (s *Server) renderFavourites(w http.ResponseWriter, field, note string, list []favourites.Favourite) {
	if list == nil {
		var err error
		list, err = s.favourites.Load()
		if err != nil {
			s.log.Printf("list favourites: %v", err)
			list = nil
			if note == "" {
				note = "Favourites could not be read."
			}
		}
	}
	s.render(w, "favourites_list", favouritesData{Field: field, Items: list, Note: note})
}

func (s *Server) handleFavouritesList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	field := r.URL.Query().Get("field")
	if !validPlaceField(field) {
		http.Error(w, "unknown field", http.StatusBadRequest)
		return
	}
	s.renderFavourites(w, field, "", nil)
}

// handleFavouriteCreate saves what the field holds right now: the picked
// coordinates when there are any, otherwise the typed text is geocoded.
func (s *Server) handleFavouriteCreate(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	field := r.FormValue("field")
	if !validPlaceField(field) {
		http.Error(w, "unknown field", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(r.FormValue(field+"_label")) == "" {
		s.renderFavourites(w, field, "Enter a place first.", nil)
		return
	}
	// Saving a typed place resolves it through Photon, so it shares the
	// demo's place search limit.
	if !allowed(s.demoGeocode, r) {
		s.renderFavourites(w, field, demoGeocodeLimitNote(), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	place, err := s.resolvePlace(ctx, r, field)
	if err != nil {
		s.log.Printf("resolve favourite: %s", errorChain(err))
		s.renderFavourites(w, field, sentence(err.Error()), nil)
		return
	}
	name := strings.TrimSpace(r.FormValue("fav_name"))
	if name == "" {
		name = shortLabel(place)
	}
	list, existed, err := s.favourites.Add(favourites.Favourite{Name: name, Label: place.Label, Lat: place.Lat, Lon: place.Lon})
	if err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("save favourite: installed without durable sync: %v", err)
		} else {
			s.log.Printf("save favourite: %v", err)
			if errors.Is(err, favourites.ErrFull) {
				s.renderFavourites(w, field, fmt.Sprintf("The list is full (%d). Delete one first.", favourites.MaxFavourites), nil)
				return
			}
			if errors.Is(err, favourites.ErrCorrupt) {
				s.renderFavourites(w, field, "The favourites file could not be read. Fix or delete data/favourites.json.", nil)
				return
			}
			s.renderFavourites(w, field, sentence(err.Error()), nil)
			return
		}
	}
	note := "Saved as " + name + "."
	if existed {
		// The stored entry keeps its own name; tell the rider which one.
		note = "Already saved as " + name + "."
		for _, f := range list {
			if f.SamePlace(favourites.Favourite{Lat: place.Lat, Lon: place.Lon}) {
				note = "Already saved as " + f.Name + "."
				break
			}
		}
	}
	// The browser fills the star of the field from this event.
	if payload, err := json.Marshal(map[string]favSavedEvent{
		"fav-saved": {Field: field, Name: name, Existed: existed},
	}); err == nil {
		w.Header().Set("HX-Trigger", string(payload))
	}
	s.render(w, "favourites_list", favouritesData{Field: field, Items: list, Note: note})
}

func (s *Server) handleFavouriteDelete(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	field := r.URL.Query().Get("field")
	if !validPlaceField(field) {
		http.Error(w, "unknown field", http.StatusBadRequest)
		return
	}
	list, err := s.favourites.Remove(r.PathValue("id"))
	if err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("delete favourite: installed without durable sync: %v", err)
		} else {
			if !errors.Is(err, favourites.ErrNotFound) {
				s.log.Printf("delete favourite: %v", err)
			}
			s.renderFavourites(w, field, "That favourite no longer exists.", nil)
			return
		}
	}
	s.render(w, "favourites_list", favouritesData{Field: field, Items: list})
}

// --- rides -----------------------------------------------------------------

func (s *Server) handleRidesList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "rides_list", s.ridesList(s.displayUnits(), false))
}

func (s *Server) handleRideCreate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
	var payload ride.Ride
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "The ride data could not be read.")
		return
	}
	if err := ride.Validate(&payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, sentence(err.Error()))
		return
	}
	set, _ := s.loadSettings()
	sum, err := s.rides.SaveWithFTP(&payload, set.FTPW)
	if errors.Is(err, ride.ErrExists) {
		// The browser chose the ID and is retrying a save that already
		// succeeded. Answer with the stored ride, so a lost response costs
		// nothing. An ID reused by a different ride is not the same ride:
		// that one is stored under a fresh ID.
		existing, getErr := s.rides.GetSummary(payload.ID)
		if getErr == nil && existing.StartedAt.Equal(time.UnixMilli(payload.Samples[0].TS)) {
			writeRideSaved(w, http.StatusOK, existing)
			return
		}
		payload.ID = ""
		sum, err = s.rides.SaveWithFTP(&payload, set.FTPW)
	}
	if err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("save ride: installed without durable sync: %v", err)
		} else {
			s.log.Printf("save ride: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "The ride could not be stored.")
			return
		}
	}
	// Auto-upload to Dreeve in the background when the mode is "auto". The
	// save has already succeeded; a Dreeve failure never affects it.
	if set.DreeveUpload == settings.DreeveUploadAuto && s.dreeveConfigured(set) {
		go s.uploadRideToDreeve(sum.ID)
	}
	writeRideSaved(w, http.StatusCreated, sum)
}

func writeRideSaved(w http.ResponseWriter, status int, sum ride.Summary) {
	writeJSON(w, status, map[string]string{
		"id":      sum.ID,
		"fitUrl":  "/rides/" + sum.ID + "/fit",
		"cardUrl": "/rides/" + sum.ID + "/card",
	})
}

// handleRidesExport streams a backup of all data as a ZIP: every ride's FIT
// file, summary and trace at the root, every route under routes/, every
// workout under workouts/, the favourites list and the settings file. The
// original ride-only layout is still there, so an archive from an earlier
// version still imports.
func (s *Server) handleRidesExport(w http.ResponseWriter, r *http.Request) {
	listing, err := s.rides.ListDetailed()
	if err != nil {
		s.log.Printf("export rides: %v", err)
		http.Error(w, "rides could not be listed", http.StatusInternalServerError)
		return
	}
	workoutListing, err := s.workouts.ListDetailed()
	if err != nil {
		s.log.Printf("export workouts: %v", err)
		http.Error(w, "workouts could not be listed", http.StatusInternalServerError)
		return
	}
	manifest, err := json.Marshal(backupManifest{
		Format:     backupFormat,
		Version:    backupVersion,
		App:        version.Version,
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		s.log.Printf("export backup: manifest: %v", err)
		http.Error(w, "the backup could not be written", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="niemandsland-backup.zip"`)
	zw := zip.NewWriter(w)
	defer func() {
		if err := zw.Close(); err != nil {
			s.log.Printf("export backup: close: %v", err)
		}
	}()
	if err := s.writeZipEntry(zw, manifestName, manifest); err != nil {
		s.log.Printf("export %s: %v", manifestName, err)
		return
	}
	if len(listing.Skipped) > 0 || len(workoutListing.Skipped) > 0 {
		buf := &strings.Builder{}
		buf.WriteString("These files were skipped because they could not be used:\n")
		for _, sk := range listing.Skipped {
			fmt.Fprintf(buf, "%s: %s\n", sk.ID, sk.Reason)
		}
		for _, sk := range workoutListing.Skipped {
			fmt.Fprintf(buf, "workout %s: %s\n", sk.ID, sk.Reason)
		}
		dst, err := zw.Create("skipped.txt")
		if err != nil {
			s.log.Printf("export skipped.txt: %v", err)
			return
		}
		if _, err := io.WriteString(dst, buf.String()); err != nil {
			s.log.Printf("export skipped.txt: %v", err)
			return
		}
	}
	for _, sum := range listing.Rides {
		// FIT and summary are required; a missing one means the ride is
		// incomplete and the archive would fail import validation.
		for _, f := range []struct {
			ext  string
			path func(string) (string, error)
		}{
			{".fit", s.rides.FITPath},
			{".json", s.rides.MetaPath},
		} {
			name := sum.ID + f.ext
			path, err := f.path(sum.ID)
			if err != nil {
				s.log.Printf("export %s: %v", name, err)
				s.exportIncomplete(zw, exportFail("ride "+sum.ID+" "+f.ext, "read"))
				return
			}
			if err := zipFile(zw, name, path); err != nil {
				s.log.Printf("export %s: %v", name, err)
				s.exportIncomplete(zw, exportFail("ride "+sum.ID+" "+f.ext, "written"))
				return
			}
		}
		// Trace sidecar is optional; rides saved before it existed don't
		// have one and the import falls back to decoding the FIT file.
		if path, err := s.rides.TracePath(sum.ID); err == nil {
			name := sum.ID + ".trace.json"
			if err := zipFile(zw, name, path); err != nil {
				s.log.Printf("export %s: %v", name, err)
				s.exportIncomplete(zw, exportFail("ride "+sum.ID+" trace", "written"))
				return
			}
		} else if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("export %s.trace.json: %v", sum.ID, err)
			s.exportIncomplete(zw, exportFail("ride "+sum.ID+" trace", "read"))
			return
		}
	}
	// Routes, workouts, favourites and settings: the files that complete a
	// backup so moving machines does not lose the saved places, the workout
	// library and the profile.
	routeListing, err := s.routes.ListDetailed()
	if err != nil {
		s.log.Printf("export backup: list routes: %v", err)
		s.exportIncomplete(zw, exportFail("routes", "listed"))
		return
	}
	for _, sum := range routeListing.Routes {
		path, err := s.routes.Path(sum.ID)
		if err != nil {
			s.log.Printf("export routes/%s.json: %v", sum.ID, err)
			s.exportIncomplete(zw, exportFail("route "+sum.ID, "read"))
			return
		}
		if err := zipFile(zw, "routes/"+sum.ID+".json", path); err != nil {
			s.log.Printf("export routes/%s.json: %v", sum.ID, err)
			s.exportIncomplete(zw, exportFail("route "+sum.ID, "written"))
			return
		}
	}
	for _, sum := range workoutListing.Workouts {
		path, err := s.workouts.Path(sum.ID)
		if err != nil {
			s.log.Printf("export workouts/%s.json: %v", sum.ID, err)
			s.exportIncomplete(zw, exportFail("workout "+sum.ID, "read"))
			return
		}
		if err := zipFile(zw, "workouts/"+sum.ID+".json", path); err != nil {
			s.log.Printf("export workouts/%s.json: %v", sum.ID, err)
			s.exportIncomplete(zw, exportFail("workout "+sum.ID, "written"))
			return
		}
	}
	if data, err := s.readBackupFile("favourites.json"); err == nil {
		if err := s.writeZipEntry(zw, "favourites.json", data); err != nil {
			s.log.Printf("export favourites.json: %v", err)
			s.exportIncomplete(zw, exportFail("favourites.json", "written"))
			return
		}
	} else if !os.IsNotExist(err) {
		s.log.Printf("export backup: favourites: %v", err)
		s.exportIncomplete(zw, exportFail("favourites.json", "read"))
		return
	}
	if data, err := s.readBackupFile("settings.json"); err == nil {
		if err := s.writeZipEntry(zw, "settings.json", data); err != nil {
			s.log.Printf("export settings.json: %v", err)
			s.exportIncomplete(zw, exportFail("settings.json", "written"))
			return
		}
	} else if !os.IsNotExist(err) {
		s.log.Printf("export backup: settings: %v", err)
		s.exportIncomplete(zw, exportFail("settings.json", "read"))
		return
	}
}

// exportIncomplete writes a marker entry into the archive before the export
// stops mid-stream, so a partial download still documents what went wrong.
// Best effort: if the ZIP writer already failed (e.g., the response stream
// is broken), the marker won't land either — the log line is the only record.
func (s *Server) exportIncomplete(zw *zip.Writer, reason string) {
	data := "EXPORT INCOMPLETE: " + reason + ".\nThe archive is partial; some data is missing.\n"
	if err := s.writeZipEntry(zw, exportIncompleteName, []byte(data)); err != nil {
		s.log.Printf("export incomplete marker: %v", err)
	}
}

// exportFail formats a consistent reason string for exportIncomplete.
func exportFail(subject, action string) string {
	return subject + " could not be " + action
}

// readBackupFile reads a file directly under the data directory.
func (s *Server) readBackupFile(name string) ([]byte, error) {
	//nolint:gosec // name is one of the fixed backup file names.
	return os.ReadFile(filepath.Join(s.cfg.DataDir, name))
}

// writeZipEntry adds name with contents data to zw.
func (s *Server) writeZipEntry(zw *zip.Writer, name string, data []byte) error {
	dst, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = dst.Write(data)
	return err
}

func zipFile(zw *zip.Writer, name, path string) error {
	src, err := os.Open(path) //nolint:gosec // path is resolved by the ride store's validated ID.
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return err
}

func (s *Server) handleRideCard(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	sum, err := s.rides.GetSummary(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("get ride: %v", err)
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	set, _ := s.loadSettings()
	s.render(w, "ride_card", rideCardData{Summary: sum, Units: s.displayUnits(), DreeveState: s.loadDreeveState(sum.ID), DreeveConfigured: s.dreeveConfigured(set)})
}

// handleRidePage renders the saved-ride detail page with its recorded trace.
func (s *Server) handleRidePage(w http.ResponseWriter, r *http.Request) {
	sum, err := s.rides.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("get ride: %v", err)
			http.Error(w, "ride could not be read", http.StatusInternalServerError)
			return
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	set, setErr := s.loadSettings()
	mode := unitsMode(set.Units)
	var c chart.RideChart
	if sum.Trace != nil {
		c = chart.NewRideChartWithUnits(*sum.Trace, mode)
	} else {
		c.Empty = true
	}
	form := s.newSettingsFormData(set)
	var warning string
	if setErr != nil {
		form.LoadError = "The saved settings could not be read. The values below are defaults."
		form.Corrupt = errors.Is(setErr, settings.ErrCorrupt)
		warning = "Saved settings could not be read; defaults are in use. Open Settings to reset them."
	}
	s.renderTpl(w, s.rideTpl, "layout", pageData{
		Boot:            s.bootJSON(set),
		Theme:           themeFor(r),
		Units:           mode,
		Demo:            s.cfg.Demo,
		BLEMode:         s.bleMode,
		Profiles:        profileOptions,
		RoutesList:      routesListData{},
		RidesList:       ridesListData{},
		SettingsForm:    form,
		SettingsWarning: warning,
		Auth:            s.cfg.AuthToken != "",
		Ride:            &ridePageData{Summary: sum, Chart: c, HasTrace: !c.Empty, DreeveState: s.loadDreeveState(sum.ID), DreeveConfigured: s.dreeveConfigured(set)},
		RidePage:        true,
	})
}

func (s *Server) handleRideFIT(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path, err := s.rides.FITPath(id)
	if err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("fit file: %v", err)
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="niemandsland-`+id+`.fit"`)
	//nolint:gosec // FITPath validates the ride ID before resolving path.
	http.ServeFile(w, r, path)
}

func (s *Server) handleRideRename(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	id := r.PathValue("id")
	raw := r.FormValue("name")
	sum, err := s.rides.GetSummary(id)
	if err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("rename ride: %v", err)
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	mode := s.displayUnits()
	name, cerr := fsutil.CleanName(raw)
	if cerr != nil {
		s.render(w, "ride_row", rideRow{Summary: sum, Units: mode, Editing: true, EditName: raw, Error: sentence(cerr.Error())})
		return
	}
	updated, err := s.rides.Rename(id, name)
	if err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("rename ride: installed without durable sync: %v", err)
		} else {
			s.log.Printf("rename ride: %v", err)
			s.render(w, "ride_row", rideRow{Summary: sum, Units: mode, Editing: true, EditName: raw, Error: "The ride could not be renamed."})
			return
		}
	}
	s.render(w, "ride_row", rideRow{Summary: updated, Units: mode})
}

func (s *Server) handleRideDelete(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	if err := s.rides.Delete(r.PathValue("id")); err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("delete ride: %v", err)
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	// Also remove the Dreeve upload state file, if any.
	if path := s.dreeveStatePath(r.PathValue("id")); path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			s.log.Printf("delete ride dreeve state: %v", err)
		}
	}
	s.render(w, "rides_list", s.ridesList(s.displayUnits(), false))
}

// --- dreeve ----------------------------------------------------------------

// dreeveState is the per-ride Dreeve upload outcome, persisted beside the
// ride files as <id>.dreeve.json.
type dreeveState struct {
	Status  string `json:"status"`  // queued, success, skipped, failed, pending
	Message string `json:"message"` // Dreeve's message or error detail
}

// dreeveStatePath returns the path of a ride's Dreeve state file.
// Returns an empty string for an invalid ride ID so callers cannot
// construct paths outside the rides directory.
func (s *Server) dreeveStatePath(id string) string {
	if !ride.ValidID(id) {
		return ""
	}
	return filepath.Join(s.cfg.DataDir, "rides", id+".dreeve.json")
}

// loadDreeveState reads the stored Dreeve state of a ride. A missing file
// or an invalid ride ID means the ride was never uploaded.
func (s *Server) loadDreeveState(id string) *dreeveState {
	path := s.dreeveStatePath(id)
	if path == "" {
		return nil
	}
	//nolint:gosec // path is constructed from a validated ride ID by dreeveStatePath.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var st dreeveState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil
	}
	return &st
}

// saveDreeveState persists the Dreeve state of a ride beside its files.
// Invalid ride IDs are rejected silently; callers must validate first.
func (s *Server) saveDreeveState(id string, st *dreeveState) {
	path := s.dreeveStatePath(id)
	if path == "" {
		s.log.Printf("dreeve state: refusing to save for invalid ride ID %q", id)
		return
	}
	data, err := json.Marshal(st)
	if err != nil {
		s.log.Printf("dreeve state: encode: %v", err)
		return
	}
	if err := fsutil.WriteAtomic(path, data); err != nil {
		s.log.Printf("dreeve state: write: %v", err)
	}
}

// dreeveConfigured reports whether Dreeve uploads are usable: a URL is set,
// the mode is not off, and an API key is configured.
func (s *Server) dreeveConfigured(set settings.Settings) bool {
	return set.DreeveURL != "" && set.DreeveUpload != settings.DreeveUploadOff && s.cfg.DreeveAPIKey != ""
}

// dreeveClient returns a client bound to the current settings URL.
func (s *Server) dreeveClient(set settings.Settings) *dreeve.Client {
	return s.dreeve.WithBaseURL(set.DreeveURL)
}

// handleRideDreeveUpload handles POST /rides/{id}/dreeve: an on-demand upload
// of the stored FIT file to the configured Dreeve instance. The ?context=
// query parameter (row, card, detail) selects which template to re-render so
// the htmx swap target matches the calling context. Dreeve API errors are
// saved as the ride's Dreeve state and shown in the re-rendered context;
// the response is always 200 so htmx swaps it.
func (s *Server) handleRideDreeveUpload(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	id := r.PathValue("id")
	if !ride.ValidID(id) {
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	ctx := r.URL.Query().Get("context")
	set, _ := s.loadSettings()
	if !s.dreeveConfigured(set) {
		http.Error(w, "Dreeve is not configured", http.StatusBadRequest)
		return
	}
	if err := settings.CheckDreeveDestination(set.DreeveURL, s.cfg.AllowPrivateDreeve); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	fitPath, err := s.rides.FITPath(id)
	if err != nil {
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	//nolint:gosec // FITPath validates the ride ID before resolving path.
	fit, err := os.ReadFile(fitPath)
	if err != nil {
		s.log.Printf("dreeve upload: read FIT: %v", err)
		s.saveDreeveState(id, &dreeveState{Status: "failed", Message: "FIT file could not be read."})
		s.renderDreeveContext(w, id, set, ctx, nil)
		return
	}

	uploadCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	client := s.dreeveClient(set)
	filename := id + ".fit"
	if err := client.Upload(uploadCtx, filename, fit); err != nil {
		s.log.Printf("dreeve upload %s: %v", id, err)
		s.saveDreeveState(id, &dreeveState{Status: "failed", Message: err.Error()})
	} else {
		s.saveDreeveState(id, &dreeveState{Status: "queued", Message: "File queued for import."})
	}
	s.renderDreeveContext(w, id, set, ctx, nil)
}

// handleRideDreeveImport handles GET /rides/{id}/dreeve/import: queries the
// Dreeve import status of a previously uploaded ride and re-renders the
// calling context with the updated status. Errors are saved as the ride's
// Dreeve state and shown in the re-rendered context.
func (s *Server) handleRideDreeveImport(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	id := r.PathValue("id")
	if !ride.ValidID(id) {
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	sum, err := s.rides.GetSummary(id)
	if err != nil {
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	ctx := r.URL.Query().Get("context")
	set, _ := s.loadSettings()
	if !s.dreeveConfigured(set) {
		http.Error(w, "Dreeve is not configured", http.StatusBadRequest)
		return
	}
	if err := settings.CheckDreeveDestination(set.DreeveURL, s.cfg.AllowPrivateDreeve); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	filename := id + ".fit"
	importCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := s.dreeveClient(set)
	st, err := client.ImportStatus(importCtx, filename)
	if err != nil {
		s.log.Printf("dreeve import status %s: %v", id, err)
		s.saveDreeveState(id, &dreeveState{Status: "failed", Message: err.Error()})
		s.renderDreeveContext(w, id, set, ctx, &sum)
		return
	}
	state := &dreeveState{Status: st.Status, Message: st.ErrorMessage}
	if st.Status == "success" && st.ActivityID != 0 {
		state.Message = fmt.Sprintf("Imported as activity %d", st.ActivityID)
	}
	s.saveDreeveState(id, state)
	s.renderDreeveContext(w, id, set, ctx, &sum)
}

// rideDreeveDetailData carries everything the detail-page Dreeve fragment
// needs to render the full .ride-detail-actions div.
type rideDreeveDetailData struct {
	Summary    ride.Summary
	State      *dreeveState
	Configured bool
}

// renderDreeveContext re-renders the calling context (row, card, or detail)
// with the ride's current Dreeve state. An unknown context falls back to the
// ride row. Always answers 200 so htmx swaps the result. When sum is nil the
// summary is loaded from disk; callers that already loaded it can pass it to
// avoid a second read.
func (s *Server) renderDreeveContext(w http.ResponseWriter, id string, set settings.Settings, ctx string, sum *ride.Summary) {
	if sum == nil {
		loaded, err := s.rides.GetSummary(id)
		if err != nil {
			http.Error(w, "ride not found", http.StatusNotFound)
			return
		}
		sum = &loaded
	}
	mode := unitsMode(set.Units)
	state := s.loadDreeveState(id)
	configured := s.dreeveConfigured(set)

	switch ctx {
	case "card":
		s.render(w, "ride_card", rideCardData{
			Summary:          *sum,
			Units:            mode,
			DreeveState:      state,
			DreeveConfigured: configured,
		})
	case "detail":
		s.render(w, "ride_dreeve_detail", rideDreeveDetailData{
			Summary:    *sum,
			State:      state,
			Configured: configured,
		})
	default:
		s.render(w, "ride_row", rideRow{
			Summary:          *sum,
			Units:            mode,
			DreeveState:      state,
			DreeveConfigured: configured,
		})
	}
}

// uploadRideToDreeve uploads a ride's FIT file to Dreeve in the background.
// It runs with its own context, serialised through dreeveMu so one slow
// instance cannot stack goroutines. The outcome is persisted on the ride.
func (s *Server) uploadRideToDreeve(id string) {
	set, _ := s.loadSettings()
	if !s.dreeveConfigured(set) {
		return
	}
	if err := settings.CheckDreeveDestination(set.DreeveURL, s.cfg.AllowPrivateDreeve); err != nil {
		s.log.Printf("dreeve auto-upload %s: %v", id, err)
		return
	}

	s.dreeveMu.Lock()
	defer s.dreeveMu.Unlock()

	fitPath, err := s.rides.FITPath(id)
	if err != nil {
		s.log.Printf("dreeve auto-upload %s: %v", id, err)
		return
	}
	//nolint:gosec // FITPath validates the ride ID before resolving path.
	fit, err := os.ReadFile(fitPath)
	if err != nil {
		s.log.Printf("dreeve auto-upload %s: read FIT: %v", id, err)
		return
	}

	// Mark as pending before the network call so a crash mid-upload is
	// picked up by the startup sweep.
	s.saveDreeveState(id, &dreeveState{Status: "pending"})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client := s.dreeveClient(set)
	filename := id + ".fit"
	if err := client.Upload(ctx, filename, fit); err != nil {
		s.log.Printf("dreeve auto-upload %s: %v", id, err)
		s.saveDreeveState(id, &dreeveState{Status: "failed", Message: err.Error()})
		return
	}
	s.saveDreeveState(id, &dreeveState{Status: "queued", Message: "File queued for import."})
}

// sweepDreevePending retries rides left in a pending Dreeve state at startup.
func (s *Server) sweepDreevePending() {
	set, _ := s.loadSettings()
	if !s.dreeveConfigured(set) || set.DreeveUpload != settings.DreeveUploadAuto {
		return
	}
	listing, err := s.rides.List()
	if err != nil {
		s.log.Printf("dreeve sweep: list rides: %v", err)
		return
	}
	for _, sum := range listing {
		st := s.loadDreeveState(sum.ID)
		if st != nil && st.Status == "pending" {
			s.log.Printf("dreeve sweep: retrying pending upload for ride %s", sum.ID)
			s.dreeveSweepSem <- struct{}{}
			go func(id string) {
				defer func() { <-s.dreeveSweepSem }()
				s.uploadRideToDreeve(id)
			}(sum.ID)
		}
	}
}

// --- history ---------------------------------------------------------------

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	set, setErr := s.loadSettings()
	form := s.newSettingsFormData(set)
	var warning string
	if setErr != nil {
		form.LoadError = "The saved settings could not be read. The values below are defaults."
		form.Corrupt = errors.Is(setErr, settings.ErrCorrupt)
		warning = "Saved settings could not be read; defaults are in use. Open Settings to reset them."
	}

	listing, listErr := s.rides.ListDetailed()
	var ridesList ridesListData
	if listErr != nil {
		s.log.Printf("history: %v", listErr)
		ridesList = ridesListData{Error: "Saved rides could not be listed."}
	} else {
		items := make([]skippedItem, len(listing.Skipped))
		for i, sk := range listing.Skipped {
			items[i] = skippedItem{ID: sk.ID, Reason: sk.Reason}
		}
		rows := make([]rideRow, len(listing.Rides))
		for i, sum := range listing.Rides {
			rows[i] = rideRow{Summary: sum}
		}
		ridesList = ridesListData{Rides: rows, Warning: skippedWarning("ride summary", items)}
	}

	mode := unitsMode(set.Units)
	rep := history.Build(listing.Rides, time.Now(), time.Local)
	data := &historyPageData{Report: rep, RidesList: ridesList}
	n := len(rep.Weeks)
	labels := make([]string, n)
	times := make([]float64, n)
	distances := make([]float64, n)
	ascents := make([]float64, n)
	tss := make([]float64, n)
	for i, wk := range rep.Weeks {
		labels[i] = wk.Label
		times[i] = float64(wk.TimeMS) / 60000
		distances[i] = units.Distance(wk.Distance, mode)
		ascents[i] = units.Elevation(wk.Ascent, mode)
		if wk.TSS != nil {
			tss[i] = *wk.TSS
		}
	}
	// The rides list of the history page uses the same unit system.
	data.RidesList.Units = mode
	for i := range data.RidesList.Rides {
		data.RidesList.Rides[i].Units = mode
	}
	format0 := func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
	format1 := func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
	distLabel := format1
	ascentLabel := format0
	if mode == units.Imperial {
		distLabel = format0
	}
	data.TimeBars = chart.Bars(times, labels, format0)
	data.DistanceBars = chart.Bars(distances, labels, distLabel)
	data.AscentBars = chart.Bars(ascents, labels, ascentLabel)
	// TSS has no unit suffix and the values table shows whole numbers, so the
	// bars use the same 0-decimal format as the table. A week without a load
	// has no title: the table shows a dash, not a measured zero.
	data.TSSBars = chart.Bars(tss, labels, format0)
	for i, wk := range rep.Weeks {
		if wk.TSS == nil {
			data.TSSBars.Bars[i].Title = ""
		}
	}

	rn := len(rep.Recent)
	recentLabels := make([]string, rn)
	power := make([]*float64, rn)
	hr := make([]*float64, rn)
	for i, wk := range rep.Recent {
		recentLabels[i] = wk.Label
		power[i] = wk.AvgPower
		hr[i] = wk.AvgHR
	}
	data.PowerLine = chart.Lines(power, recentLabels, format0)
	data.HRLine = chart.Lines(hr, recentLabels, format0)

	s.renderTpl(w, s.historyTpl, "layout", pageData{
		Boot:            s.bootJSON(set),
		Theme:           themeFor(r),
		Units:           mode,
		Demo:            s.cfg.Demo,
		BLEMode:         s.bleMode,
		Profiles:        profileOptions,
		RoutesList:      routesListData{},
		RidesList:       ridesList,
		SettingsForm:    form,
		SettingsWarning: warning,
		Auth:            s.cfg.AuthToken != "",
		History:         data,
		HistoryPage:     true,
	})
}

// handleVerify renders the guided trainer verification wizard. It applies to
// any trainer that speaks the standard Fitness Machine Service. The page
// talks over Web Bluetooth, so it needs the Bluetooth layer and the debug
// log; the ride engine stays out.
func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	set, setErr := s.loadSettings()
	form := s.newSettingsFormData(set)
	var warning string
	if setErr != nil {
		form.LoadError = "The saved settings could not be read. The values below are defaults."
		form.Corrupt = errors.Is(setErr, settings.ErrCorrupt)
		warning = "Saved settings could not be read; defaults are in use. Open Settings to reset them."
	}
	s.renderTpl(w, s.verifyTpl, "layout", pageData{
		Boot:            s.bootJSON(set),
		Theme:           themeFor(r),
		Units:           unitsMode(set.Units),
		BLEMode:         s.bleMode,
		Profiles:        profileOptions,
		RoutesList:      routesListData{},
		RidesList:       ridesListData{},
		SettingsForm:    form,
		SettingsWarning: warning,
		Auth:            s.cfg.AuthToken != "",
		VerifyPage:      true,
	})
}

// --- settings --------------------------------------------------------------

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	set, loadErr := s.loadSettings()
	form := s.newSettingsFormData(set)
	if loadErr != nil {
		form.LoadError = "The saved settings could not be read. The values below are defaults."
		form.Corrupt = errors.Is(loadErr, settings.ErrCorrupt)
	}
	s.render(w, "settings_form", form)
}

const settingsCorruptMessage = "Saved settings could not be read. Reset them to defaults before saving."

func (s *Server) handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "the form could not be read", http.StatusBadRequest)
		return
	}
	set, problems := settings.ParseForm(r.FormValue)
	if _, bad := problems[settings.FieldBRouterURL]; !bad {
		if err := settings.CheckDestination(set.BRouterURL, s.cfg.AllowPrivateBRouter); err != nil {
			problems[settings.FieldBRouterURL] = err.Error()
		}
	}
	if _, bad := problems[settings.FieldDreeveURL]; !bad && set.DreeveURL != "" {
		if err := settings.CheckDreeveDestination(set.DreeveURL, s.cfg.AllowPrivateDreeve); err != nil {
			problems[settings.FieldDreeveURL] = err.Error()
		}
	}
	// When Dreeve upload is enabled, the API key must be configured and the
	// instance must answer canUpload:true on GET /api/v1/status.
	if set.DreeveUpload != settings.DreeveUploadOff && set.DreeveURL != "" {
		if s.cfg.DreeveAPIKey == "" {
			problems[settings.FieldDreeveUpload] = "a Dreeve API key must be set via NL_DREEVE_API_KEY before enabling uploads."
		} else if _, bad := problems[settings.FieldDreeveURL]; !bad {
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			client := s.dreeveClient(set)
			st, err := client.Status(ctx)
			if err != nil {
				problems[settings.FieldDreeveURL] = "Could not reach dreeve: " + err.Error()
			} else if !st.CanUpload {
				problems[settings.FieldDreeveURL] = "This dreeve instance does not accept file uploads (canUpload is false)."
			}
		}
	}
	if _, loadErr := s.settings.Load(); errors.Is(loadErr, settings.ErrCorrupt) {
		s.log.Printf("settings: %v", loadErr)
		s.render(w, "settings_form", settingsFormData{
			Settings:     set,
			Errors:       problems,
			Error:        settingsCorruptMessage,
			LoadError:    "The saved settings could not be read. The values below are defaults.",
			Corrupt:      true,
			DreeveKeySet: s.cfg.DreeveAPIKey != "",
		})
		return
	}
	if len(problems) > 0 {
		s.render(w, "settings_form", settingsFormData{Settings: set, Errors: problems, DreeveKeySet: s.cfg.DreeveAPIKey != ""})
		return
	}
	if err := s.settings.Save(set); err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("save settings: installed without durable sync: %v", err)
		} else {
			s.log.Printf("save settings: %v", err)
			s.render(w, "settings_form", settingsFormData{
				Settings:     set,
				Errors:       map[string]string{},
				Error:        "The settings could not be saved. Check that the data directory is writable.",
				DreeveKeySet: s.cfg.DreeveAPIKey != "",
			})
			return
		}
	}
	s.invalidateUnitsCache()
	s.render(w, "settings_form", settingsFormData{Settings: set, Errors: map[string]string{}, Saved: true, Boot: s.bootJSON(set), DreeveKeySet: s.cfg.DreeveAPIKey != ""})
}

// handleSettingsReset is the only way to replace an unreadable settings
// file; a normal save refuses while the old file is corrupt.
func (s *Server) handleSettingsReset(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	set := settings.Defaults()
	if err := s.settings.Save(set); err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("reset settings: installed without durable sync: %v", err)
		} else {
			s.log.Printf("reset settings: %v", err)
			s.render(w, "settings_form", settingsFormData{
				Settings:     set,
				Errors:       map[string]string{},
				LoadError:    "The saved settings could not be read. The values below are defaults.",
				Corrupt:      true,
				Error:        "The settings could not be reset. Check that the data directory is writable.",
				DreeveKeySet: s.cfg.DreeveAPIKey != "",
			})
			return
		}
	}
	s.invalidateUnitsCache()
	s.render(w, "settings_form", settingsFormData{Settings: set, Errors: map[string]string{}, Saved: true, Boot: s.bootJSON(set), DreeveKeySet: s.cfg.DreeveAPIKey != ""})
}

const manifestPath = "static/manifest.webmanifest"
const serviceWorkerPath = "static/sw.js"
const offlinePath = "static/offline.html"

// serveEmbeddedFile reads a file from the embedded static tree and writes it
// with the given content type and extra headers. All three PWA endpoints
// (manifest, service worker, offline page) follow this pattern.
func (s *Server) serveEmbeddedFile(w http.ResponseWriter, path, contentType, notFoundMsg string, extraHeaders map[string]string) {
	data, err := web.FS.ReadFile(path)
	if err != nil {
		writeErrorPage(w, http.StatusNotFound, notFoundMsg)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-cache")
	for k, v := range extraHeaders {
		w.Header().Set(k, v)
	}
	if _, err := w.Write(data); err != nil {
		s.log.Printf("write %s: %v", path, err)
	}
}

// handleManifest serves the web app manifest. The file lives in the static
// tree, but it is answered from the root, so the scope and the start URL
// match the app. The content type is set by hand: the Go mime table does
// not know the extension on every system.
func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	s.serveEmbeddedFile(w, manifestPath, "application/manifest+json", "manifest not found", nil)
}

// handleServiceWorker serves the service worker from the root so its scope
// covers the whole app. The Service-Worker-Allowed header is required because
// the script lives under /static/ but must control pages at /. The response is
// the embedded worker with the asset hash in its cache name; a changed shell
// asset changes these bytes, which is what makes the browser install the new
// worker and drop the old cache.
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	if s.serviceWorker == nil {
		writeErrorPage(w, http.StatusInternalServerError, "service worker unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Service-Worker-Allowed", "/")
	if _, err := w.Write(s.serviceWorker); err != nil {
		s.log.Printf("write service worker: %v", err)
	}
}

// handleOffline serves the offline fallback page. The service worker caches
// this page during install and serves it when a navigation fails because the
// server is unreachable. It is a self-contained static file so it renders
// without any server round-trip.
func (s *Server) handleOffline(w http.ResponseWriter, r *http.Request) {
	s.serveEmbeddedFile(w, offlinePath, "text/html; charset=utf-8", "offline page not found", nil)
}

// --- middleware ------------------------------------------------------------

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// permissionsPolicy denies the browser features the app never uses. The ones
// it does use stay out of the list: geolocation (start point), fullscreen
// (cockpit), screen wake lock (ride) and the clipboard (copy buttons).
const permissionsPolicy = "camera=(), microphone=(), payment=(), usb=(), midi=(), " +
	"magnetometer=(), gyroscope=(), accelerometer=(), picture-in-picture=()"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// cacheStatic marks the static assets. It runs inside the mux, so the host
// and origin guard has already passed: a 403 from the guard must not carry
// a public cache header a shared cache could pin for the real asset.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/vendor/") && r.Method == http.MethodGet {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else if r.Method == http.MethodGet {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginOnly is defined in guard.go; it checks both the Host allowlist
// and, for state-changing requests, the Origin.
