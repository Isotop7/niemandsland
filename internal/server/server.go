// Package server serves the web interface: full pages for the browser and
// HTML fragments for htmx.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"niemandsland/internal/chart"
	"niemandsland/internal/geo"
	"niemandsland/internal/ride"
	"niemandsland/internal/routes"
	"niemandsland/internal/settings"
	"niemandsland/internal/tiles"
	"niemandsland/web"
)

// Config configures a Server.
type Config struct {
	// DataDir holds routes, rides and the settings file.
	DataDir string
	// PhotonURL is the geocoder base URL; empty means the public instance.
	PhotonURL string
	// HTTPClient is used for the routing and geocoding services.
	HTTPClient *http.Client
	Logger     *log.Logger
}

// Server wires the stores, the upstream services and the templates.
type Server struct {
	cfg      Config
	tpl      *template.Template
	routes   *routes.Store
	rides    *ride.Store
	settings *settings.Store
	brouter  *geo.BRouter
	photon   *geo.Photon
	handler  http.Handler
	log      *log.Logger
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

	s := &Server{
		cfg:      cfg,
		tpl:      tpl,
		routes:   routeStore,
		rides:    rideStore,
		settings: settings.NewStore(filepath.Join(cfg.DataDir, "settings.json")),
		brouter:  &geo.BRouter{Client: cfg.HTTPClient},
		photon:   &geo.Photon{BaseURL: cfg.PhotonURL, Client: cfg.HTTPClient},
		log:      logger,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("GET /geocode", s.handleGeocode)
	mux.HandleFunc("GET /partials/routes", s.handleRoutesList)
	mux.HandleFunc("GET /partials/route-empty", s.handleRouteEmpty)
	mux.HandleFunc("POST /routes", s.handleRouteCreate)
	mux.HandleFunc("GET /routes/{id}", s.handleRouteGet)
	mux.HandleFunc("DELETE /routes/{id}", s.handleRouteDelete)

	mux.HandleFunc("GET /partials/rides", s.handleRidesList)
	mux.HandleFunc("POST /api/rides", s.handleRideCreate)
	mux.HandleFunc("GET /rides/{id}/card", s.handleRideCard)
	mux.HandleFunc("GET /rides/{id}/fit", s.handleRideFIT)
	mux.HandleFunc("DELETE /rides/{id}", s.handleRideDelete)

	mux.HandleFunc("GET /settings", s.handleSettings)
	mux.HandleFunc("POST /settings", s.handleSettingsSave)

	// Map tiles come through the app: the key stays on the server, and the
	// disk cache serves them again without a network.
	tileHandler := tiles.NewHandler(
		filepath.Join(cfg.DataDir, "tiles"),
		cfg.HTTPClient,
		func() (settings.Settings, error) { return s.loadSettings(), nil },
		logger,
	)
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
}

type ridesListData struct {
	OOB   bool
	Rides []ride.Summary
}

type settingsFormData struct {
	Settings settings.Settings
	Errors   map[string]string
	Saved    bool
	Boot     string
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

type errorData struct {
	Message string
}

type suggestionsData struct {
	Field   string
	Results []geo.Suggestion
	Note    string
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
		RiderKG    float64 `json:"riderKg"`
		BikeKG     float64 `json:"bikeKg"`
		MaxGrade   float64 `json:"maxGrade"`
		Crr        float64 `json:"crr"`
		Cw         float64 `json:"cw"`
		EstPowerW  float64 `json:"estPowerW"`
		MapCredit  string  `json:"mapAttribution"`
		MapVersion string  `json:"mapVersion"`
	}{set.RiderKG, set.BikeKG, set.MaxGrade, set.Crr, set.Cw(), set.EstPowerW, set.MapCredit,
		tiles.Version(set.MapTileURL, set.MapAPIKey)})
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
	routeList, err := s.routes.List()
	if err != nil {
		s.log.Printf("list routes: %v", err)
	}
	rideList, err := s.rides.List()
	if err != nil {
		s.log.Printf("list rides: %v", err)
	}
	if len(rideList) > 10 {
		rideList = rideList[:10]
	}
	set := s.loadSettings()
	s.render(w, "layout", pageData{
		Boot:         bootJSON(set),
		Theme:        themeFor(r),
		Profiles:     profileOptions,
		RoutesList:   routesListData{Routes: routeList},
		RidesList:    ridesListData{Rides: rideList},
		SettingsForm: settingsFormData{Settings: set, Errors: map[string]string{}},
	})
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
	list, err := s.routes.List()
	if err != nil {
		s.log.Printf("list routes: %v", err)
		http.Error(w, "routes could not be listed", http.StatusInternalServerError)
		return
	}
	s.render(w, "routes_list", routesListData{Routes: list})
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
	list, err := s.routes.List()
	if err != nil {
		s.log.Printf("list routes: %v", err)
	}
	s.render(w, "route_card", routeCardData{
		Route:      route,
		Chart:      chart.New(profilePoints),
		JSON:       route.ClientJSON(),
		OOB:        true,
		RoutesList: routesListData{OOB: true, Routes: list},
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
	list, err := s.routes.List()
	if err != nil {
		s.log.Printf("list routes: %v", err)
		http.Error(w, "routes could not be listed", http.StatusInternalServerError)
		return
	}
	s.render(w, "routes_list", routesListData{Routes: list})
}

func (s *Server) handleGeocode(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	field := r.URL.Query().Get("field")
	if field != "from" && field != "via" && field != "to" {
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

// --- rides -----------------------------------------------------------------

func (s *Server) handleRidesList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	list, err := s.rides.List()
	if err != nil {
		s.log.Printf("list rides: %v", err)
		http.Error(w, "rides could not be listed", http.StatusInternalServerError)
		return
	}
	if len(list) > 10 {
		list = list[:10]
	}
	s.render(w, "rides_list", ridesListData{Rides: list})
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
	if err != nil {
		s.log.Printf("save ride: %v", err)
		writeJSONError(w, http.StatusInternalServerError, "The ride could not be stored.")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"id":      sum.ID,
		"fitUrl":  "/rides/" + sum.ID + "/fit",
		"cardUrl": "/rides/" + sum.ID + "/card",
	})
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
	list, err := s.rides.List()
	if err != nil {
		s.log.Printf("list rides: %v", err)
		http.Error(w, "rides could not be listed", http.StatusInternalServerError)
		return
	}
	if len(list) > 10 {
		list = list[:10]
	}
	s.render(w, "rides_list", ridesListData{Rides: list})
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
			Errors:   map[string]string{settings.FieldBRouterURL: "The settings could not be saved."},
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
