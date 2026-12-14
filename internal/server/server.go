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
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/chart"
	"niemandsland/internal/favourites"
	"niemandsland/internal/geo"
	"niemandsland/internal/ride"
	"niemandsland/internal/routes"
	"niemandsland/internal/settings"
	"niemandsland/internal/suggest"
	"niemandsland/internal/tiles"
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
}

// Server wires the stores, the upstream services and the templates.
type Server struct {
	cfg         Config
	tpl         *template.Template
	routes      *routes.Store
	rides       *ride.Store
	settings    *settings.Store
	favourites  *favourites.Store
	suggestions *suggest.Store
	brouter     *geo.BRouter
	photon      *geo.Photon
	bearing     func() float64
	handler     http.Handler
	log         *log.Logger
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
	rideStore, err := ride.NewStore(filepath.Join(cfg.DataDir, "rides"))
	if err != nil {
		return nil, err
	}
	tpl, err := template.New("").Funcs(templateFuncs).ParseFS(web.FS, "templates/*.gohtml", "templates/partials/*.gohtml")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, fmt.Errorf("static files: %w", err)
	}

	bearing := cfg.SuggestBearing
	if bearing == nil {
		bearing = func() float64 { return float64(rand.Intn(360)) }
	}
	s := &Server{
		cfg:         cfg,
		tpl:         tpl,
		routes:      routeStore,
		rides:       rideStore,
		settings:    settings.NewStore(filepath.Join(cfg.DataDir, "settings.json")),
		favourites:  favourites.NewStore(filepath.Join(cfg.DataDir, "favourites.json")),
		suggestions: suggest.NewStore(20, 30*time.Minute),
		brouter:     &geo.BRouter{Client: cfg.HTTPClient},
		photon:      &geo.Photon{BaseURL: cfg.PhotonURL, Client: cfg.HTTPClient},
		bearing:     bearing,
		log:         logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("GET /geocode", s.handleGeocode)
	mux.HandleFunc("GET /favourites", s.handleFavouritesList)
	mux.HandleFunc("POST /favourites", s.handleFavouriteCreate)
	mux.HandleFunc("DELETE /favourites/{id}", s.handleFavouriteDelete)
	mux.HandleFunc("GET /partials/routes", s.handleRoutesList)
	mux.HandleFunc("GET /partials/route-empty", s.handleRouteEmpty)
	mux.HandleFunc("POST /routes", s.handleRouteCreate)
	mux.HandleFunc("GET /routes/{id}", s.handleRouteGet)
	mux.HandleFunc("DELETE /routes/{id}", s.handleRouteDelete)

	mux.HandleFunc("POST /suggestions", s.handleSuggest)
	mux.HandleFunc("POST /suggestions/{token}/pick/{index}", s.handleSuggestPick)

	mux.HandleFunc("GET /partials/rides", s.handleRidesList)
	mux.HandleFunc("POST /api/rides", s.handleRideCreate)
	mux.HandleFunc("GET /rides/export.zip", s.handleRidesExport)
	mux.HandleFunc("GET /rides/{id}/card", s.handleRideCard)
	mux.HandleFunc("GET /rides/{id}/fit", s.handleRideFIT)
	mux.HandleFunc("DELETE /rides/{id}", s.handleRideDelete)

	mux.HandleFunc("GET /settings", s.handleSettings)
	mux.HandleFunc("POST /settings", s.handleSettingsSave)

	// Map tiles come from a fixed OpenStreetMap URL through the app; its
	// disk cache under data/tiles/osm serves them again without a network.
	tileHandler := tiles.NewHandler(filepath.Join(cfg.DataDir, "tiles"), cfg.HTTPClient, logger)
	mux.Handle("GET /tiles/", tileHandler)

	s.handler = securityHeaders(sameOriginOnly(mux))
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

type routesListData struct {
	OOB    bool
	Routes []routes.Summary
	// Error is set when the directory could not be read; the list then says
	// so instead of claiming there are no saved routes.
	Error string
}

type ridesListData struct {
	OOB   bool
	Rides []ride.Summary
	Error string
}

type settingsFormData struct {
	Settings settings.Settings
	Errors   map[string]string
	// Error is a form-wide failure that belongs to no single field.
	Error string
	Saved bool
	Boot  string
}

type pageData struct {
	Boot         string
	Theme        string
	Profiles     []profileOption
	RoutesList   routesListData
	RidesList    ridesListData
	SettingsForm settingsFormData
}

type routeCardData struct {
	Route      *routes.Route
	Chart      chart.Chart
	JSON       string
	OOB        bool
	RoutesList routesListData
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
	Cards          []suggestionCard
	StartLabel     string
	LengthKM       string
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
	"km":  func(m float64) string { return strconv.FormatFloat(m/1000, 'f', 1, 64) },
	"m":   func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) },
	"pct": func(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) },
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
}

// bootJSON is the settings the browser needs for the simulation.
func bootJSON(set settings.Settings) string {
	data, err := json.Marshal(struct {
		RiderKG   float64 `json:"riderKg"`
		BikeKG    float64 `json:"bikeKg"`
		MaxGrade  float64 `json:"maxGrade"`
		Crr       float64 `json:"crr"`
		Cw        float64 `json:"cw"`
		EstPowerW float64 `json:"estPowerW"`
	}{set.RiderKG, set.BikeKG, set.MaxGrade, set.Crr, set.Cw(), set.EstPowerW})
	if err != nil {
		return "{}"
	}
	return string(data)
}

// --- helpers ---------------------------------------------------------------

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	var buf bytes.Buffer
	if err := s.tpl.ExecuteTemplate(&buf, name, data); err != nil {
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

func (s *Server) loadSettings() settings.Settings {
	set, err := s.settings.Load()
	if err != nil {
		s.log.Printf("settings: %v", err)
	}
	return set
}

// --- page ------------------------------------------------------------------

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	set := s.loadSettings()
	s.render(w, "layout", pageData{
		Boot:         bootJSON(set),
		Theme:        themeFor(r),
		Profiles:     profileOptions,
		RoutesList:   s.routesList(false),
		RidesList:    s.ridesList(false),
		SettingsForm: settingsFormData{Settings: set, Errors: map[string]string{}},
	})
}

// The two list helpers keep a read failure visible instead of rendering an
// empty list that looks like an empty history.
func (s *Server) routesList(oob bool) routesListData {
	list, err := s.routes.List()
	if err != nil {
		s.log.Printf("list routes: %v", err)
		return routesListData{OOB: oob, Error: "Saved routes could not be listed."}
	}
	return routesListData{OOB: oob, Routes: list}
}

func (s *Server) ridesList(oob bool) ridesListData {
	list, err := s.rides.List()
	if err != nil {
		s.log.Printf("list rides: %v", err)
		return ridesListData{OOB: oob, Error: "Saved rides could not be listed."}
	}
	return ridesListData{OOB: oob, Rides: list}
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
	s.render(w, "routes_list", s.routesList(false))
}

func (s *Server) handleRouteEmpty(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "route_empty", nil)
}

func (s *Server) routeError(w http.ResponseWriter, err error) {
	s.log.Printf("plan route: %s", errorChain(err))
	s.render(w, "route_error", errorData{Message: "The route could not be planned. " + sentence(err.Error())})
}

func (s *Server) handleRouteCreate(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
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
	brouter.BaseURL = s.loadSettings().BRouterURL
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
		s.log.Printf("save route: %v", err)
		s.routeError(w, errors.New("the route could not be saved"))
		return
	}
	s.render(w, "route_card", routeCardData{
		Route:      route,
		Chart:      chart.New(profilePoints),
		JSON:       route.ClientJSON(),
		OOB:        true,
		RoutesList: s.routesList(true),
	})
}

// suggestLengths are the loop lengths the interface offers, in metres.
var suggestLengths = []float64{10000, 20000, 40000, 60000}

// parseSuggestLength accepts one of the offered lengths; anything else
// falls back to 20 km.
func parseSuggestLength(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err == nil {
		for _, l := range suggestLengths {
			if v == l {
				return l
			}
		}
	}
	return 20000
}

func (s *Server) suggestError(w http.ResponseWriter, message string) {
	s.render(w, "suggestions_error", errorData{Message: message})
}

// handleSuggest generates loops around the start point and renders them as
// cards. Each candidate carries its route JSON, so the browser can draw all
// of them on the map at once.
func (s *Server) handleSuggest(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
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
	brouter.BaseURL = s.loadSettings().BRouterURL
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
		Cards:          cards,
		StartLabel:     shortLabel(from),
		LengthKM:       strconv.FormatFloat(length/1000, 'f', 0, 64),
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
		s.log.Printf("save suggested route: %v", err)
		s.suggestPickError(w, "The route could not be saved.")
		return
	}
	s.render(w, "route_card", routeCardData{
		Route:      route,
		Chart:      chart.New(route.GeoProfile()),
		JSON:       route.ClientJSON(),
		OOB:        true,
		RoutesList: s.routesList(true),
	})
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
	s.render(w, "route_card", routeCardData{
		Route: route,
		Chart: chart.New(route.GeoProfile()),
		JSON:  route.ClientJSON(),
	})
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
	s.render(w, "routes_list", s.routesList(false))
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
		if !errors.Is(err, favourites.ErrNotFound) {
			s.log.Printf("delete favourite: %v", err)
		}
		s.renderFavourites(w, field, "That favourite no longer exists.", nil)
		return
	}
	s.render(w, "favourites_list", favouritesData{Field: field, Items: list})
}

// --- rides -----------------------------------------------------------------

func (s *Server) handleRidesList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "rides_list", s.ridesList(false))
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
	sum, err := s.rides.Save(&payload)
	if errors.Is(err, ride.ErrExists) {
		// The browser chose the ID and is retrying a save that already
		// succeeded. Answer with the stored ride, so a lost response costs
		// nothing. An ID reused by a different ride is not the same ride:
		// that one is stored under a fresh ID.
		existing, getErr := s.rides.Get(payload.ID)
		if getErr == nil && existing.StartedAt.Equal(time.UnixMilli(payload.Samples[0].TS)) {
			writeRideSaved(w, http.StatusOK, existing)
			return
		}
		payload.ID = ""
		sum, err = s.rides.Save(&payload)
	}
	if err != nil {
		s.log.Printf("save ride: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "The ride could not be stored.")
		return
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

// handleRidesExport streams every stored ride as a ZIP of its FIT file and
// summary JSON, the two files a backup needs.
func (s *Server) handleRidesExport(w http.ResponseWriter, r *http.Request) {
	list, err := s.rides.List()
	if err != nil {
		s.log.Printf("export rides: %v", err)
		http.Error(w, "rides could not be listed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="niemandsland-rides.zip"`)
	zw := zip.NewWriter(w)
	defer zw.Close()
	for _, sum := range list {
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
				continue
			}
			if err := zipFile(zw, name, path); err != nil {
				// The headers are already sent, so the only honest move is
				// to stop and leave the partial archive to the client.
				s.log.Printf("export %s: %v", name, err)
				return
			}
		}
	}
}

func zipFile(zw *zip.Writer, name, path string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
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
	sum, err := s.rides.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, ride.ErrNotFound) {
			s.log.Printf("get ride: %v", err)
		}
		http.Error(w, "ride not found", http.StatusNotFound)
		return
	}
	s.render(w, "ride_card", sum)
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
	http.ServeFile(w, r, path)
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
	s.render(w, "rides_list", s.ridesList(false))
}

// --- settings --------------------------------------------------------------

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.render(w, "settings_form", settingsFormData{Settings: s.loadSettings(), Errors: map[string]string{}})
}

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
	if len(problems) > 0 {
		s.render(w, "settings_form", settingsFormData{Settings: set, Errors: problems})
		return
	}
	if err := s.settings.Save(set); err != nil {
		s.log.Printf("save settings: %v", err)
		s.render(w, "settings_form", settingsFormData{
			Settings: set,
			Errors:   map[string]string{},
			Error:    "The settings could not be saved. Check that the data directory is writable.",
		})
		return
	}
	s.render(w, "settings_form", settingsFormData{Settings: set, Errors: map[string]string{}, Saved: true, Boot: bootJSON(set)})
}

// --- middleware ------------------------------------------------------------

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		switch {
		case strings.HasPrefix(r.URL.Path, "/static/vendor/"):
			h.Set("Cache-Control", "public, max-age=86400")
		case strings.HasPrefix(r.URL.Path, "/static/"):
			h.Set("Cache-Control", "no-cache")
		default:
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginOnly refuses state-changing requests that another site
// initiated. A local app with no login would otherwise be open to
// cross-site requests from any page in the browser.
func sameOriginOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "same-origin", "none":
		default:
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
