// Package settings holds the rider and trainer preferences that the
// browser needs for the simulation.
package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
)

// Settings are the user preferences.
type Settings struct {
	RiderKG    float64 `json:"riderKg"`
	BikeKG     float64 `json:"bikeKg"`
	MaxGrade   float64 `json:"maxGrade"`  // percent, clamps the route grade
	Crr        float64 `json:"crr"`       // coefficient of rolling resistance
	EstPowerW  float64 `json:"estPowerW"` // watts, for route time estimates only
	BRouterURL string  `json:"brouterUrl"`
	MapTileURL string  `json:"mapTileUrl"` // tile URL template, {key} is replaced by the key
	MapAPIKey  string  `json:"mapApiKey"`
	MapCredit  string  `json:"mapAttribution"`
}

// Limits for user input.
const (
	MinWeight = 20.0
	MaxWeight = 250.0
	MinGrade  = 0.0
	MaxGrade  = 40.0
	MinCrr    = 0.0
	MaxCrr    = 0.0255 // largest value the FTMS field can carry
	MinPower  = 20.0
	MaxPower  = 1000.0

	// DefaultMapTileURL is the dark Stadia map. Stadia serves it without a
	// key as long as the request comes from a local address, which is where
	// this app runs.
	DefaultMapTileURL = "https://tiles.stadiamaps.com/tiles/alidade_smooth_dark/{z}/{x}/{y}{r}.png"
	DefaultMapCredit  = "© Stadia Maps, © OpenStreetMap contributors"

	// dragPerKg is the wind resistance coefficient per kilogram of rider
	// and bike, in kg/m.
	dragPerKg  = 0.0044
	maxURLLen  = 300
	maxTextLen = 200
)

// Field names used as keys in the problem map.
const (
	FieldRider      = "riderKg"
	FieldBike       = "bikeKg"
	FieldMaxGrade   = "maxGrade"
	FieldCrr        = "crr"
	FieldEstPower   = "estPowerW"
	FieldMapTileURL = "mapTileUrl"
	FieldMapAPIKey  = "mapApiKey"
	FieldMapCredit  = "mapAttribution"
	FieldBRouterURL = "brouterUrl"
)

// Defaults returns the settings of a fresh installation.
func Defaults() Settings {
	return Settings{
		RiderKG:    75,
		BikeKG:     10,
		MaxGrade:   10,
		Crr:        0.004,
		EstPowerW:  150,
		BRouterURL: geo.DefaultBRouterURL,
		MapTileURL: DefaultMapTileURL,
		MapCredit:  DefaultMapCredit,
	}
}

// Cw is the wind resistance coefficient sent to the trainer. It scales
// with the combined mass of rider and bike.
func (s Settings) Cw() float64 {
	return dragPerKg * (s.RiderKG + s.BikeKG)
}

// Check returns the problems with the settings, keyed by form field.
// An empty map means the settings are valid.
func (s Settings) Check() map[string]string {
	errs := map[string]string{}
	if !inRange(s.RiderKG, MinWeight, MaxWeight) {
		errs[FieldRider] = fmt.Sprintf("Rider weight must be between %.0f and %.0f kg.", MinWeight, MaxWeight)
	}
	if !inRange(s.BikeKG, 0, MaxWeight) {
		errs[FieldBike] = fmt.Sprintf("Bike weight must be between 0 and %.0f kg.", MaxWeight)
	}
	if !inRange(s.MaxGrade, MinGrade, MaxGrade) {
		errs[FieldMaxGrade] = fmt.Sprintf("Maximum grade must be between %.0f and %.0f %%.", MinGrade, MaxGrade)
	}
	if !inRange(s.Crr, MinCrr, MaxCrr) {
		errs[FieldCrr] = fmt.Sprintf("Rolling resistance must be between %.4f and %.4f.", MinCrr, MaxCrr)
	}
	if !inRange(s.EstPowerW, MinPower, MaxPower) {
		errs[FieldEstPower] = fmt.Sprintf("Power for time estimates must be between %.0f and %.0f W.", MinPower, MaxPower)
	}
	if err := checkBRouterURL(s.BRouterURL); err != nil {
		errs[FieldBRouterURL] = err.Error()
	}
	if err := checkMapTileURL(s.MapTileURL); err != nil {
		errs[FieldMapTileURL] = err.Error()
	}
	if err := checkText(s.MapAPIKey, "Map API key", false); err != nil {
		errs[FieldMapAPIKey] = err.Error()
	}
	if err := checkText(s.MapCredit, "Map attribution", true); err != nil {
		errs[FieldMapCredit] = err.Error()
	}
	return errs
}

// Validate returns the first problem with the settings.
func (s Settings) Validate() error {
	errs := s.Check()
	for _, field := range []string{FieldRider, FieldBike, FieldMaxGrade, FieldCrr, FieldEstPower, FieldBRouterURL, FieldMapTileURL, FieldMapAPIKey, FieldMapCredit} {
		if msg, ok := errs[field]; ok {
			return errors.New(msg)
		}
	}
	return nil
}

func checkBRouterURL(raw string) error {
	switch {
	case raw == "":
		return errors.New("BRouter URL is required.")
	case len(raw) > maxURLLen:
		return errors.New("BRouter URL is too long.")
	case strings.ContainsAny(raw, " \t\r\n"):
		return errors.New("BRouter URL must not contain spaces.")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("BRouter URL is not valid.")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("BRouter URL must start with http:// or https://.")
	}
	if u.Host == "" {
		return errors.New("BRouter URL needs a host.")
	}
	return nil
}

// checkMapTileURL checks a slippy-map tile URL template. Only HTTPS is
// accepted: a page served over HTTPS cannot load plain HTTP tiles.
func checkMapTileURL(raw string) error {
	switch {
	case raw == "":
		return errors.New("Map tile URL is required.")
	case len(raw) > maxURLLen:
		return errors.New("Map tile URL is too long.")
	case strings.ContainsAny(raw, " \t\r\n"):
		return errors.New("Map tile URL must not contain spaces.")
	case !strings.HasPrefix(raw, "https://"):
		return errors.New("Map tile URL must start with https://.")
	}
	host := raw[len("https://"):]
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	if host == "" {
		return errors.New("Map tile URL needs a host.")
	}
	for _, part := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(raw, part) {
			return fmt.Errorf("Map tile URL must contain %s.", part)
		}
	}
	return nil
}

func checkText(raw, label string, required bool) error {
	switch {
	case raw == "" && required:
		return fmt.Errorf("%s is required.", label)
	case len(raw) > maxTextLen:
		return fmt.Errorf("%s is too long.", label)
	case strings.ContainsAny(raw, "\t\r\n"):
		return fmt.Errorf("%s must be a single line.", label)
	}
	return nil
}

func inRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

// Store keeps the settings in a JSON file.
type Store struct {
	path string
}

// NewStore returns a store backed by path.
func NewStore(path string) *Store { return &Store{path: path} }

// Load reads the settings. A missing file yields the defaults. An
// unreadable file also yields the defaults, together with an error.
func (st *Store) Load() (Settings, error) {
	data, err := os.ReadFile(st.path)
	if err != nil {
		if os.IsNotExist(err) {
			return Defaults(), nil
		}
		return Defaults(), fmt.Errorf("read settings: %w", err)
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Defaults(), fmt.Errorf("settings file is corrupt: %w", err)
	}
	// Fill in defaults for fields an older or hand-edited file may lack.
	if s.BRouterURL == "" {
		s.BRouterURL = geo.DefaultBRouterURL
	}
	if s.RiderKG == 0 {
		s.RiderKG = Defaults().RiderKG
	}
	if s.Crr == 0 {
		s.Crr = Defaults().Crr
	}
	if s.MaxGrade == 0 {
		s.MaxGrade = Defaults().MaxGrade
	}
	if s.EstPowerW == 0 {
		s.EstPowerW = Defaults().EstPowerW
	}
	if s.MapTileURL == "" {
		s.MapTileURL = DefaultMapTileURL
	}
	if s.MapCredit == "" {
		s.MapCredit = DefaultMapCredit
	}
	return s, nil
}

// Save validates and writes the settings.
func (st *Store) Save(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(st.path), 0o755); err != nil {
		return fmt.Errorf("create settings directory: %w", err)
	}
	return fsutil.WriteAtomic(st.path, append(data, '\n'))
}

// ParseForm reads settings from HTML form values. It returns the parsed
// settings and a field-keyed map of problems.
func ParseForm(get func(string) string) (Settings, map[string]string) {
	s := Defaults()
	errs := map[string]string{}
	s.RiderKG = parseFloat(get(FieldRider), FieldRider, errs)
	s.BikeKG = parseFloat(get(FieldBike), FieldBike, errs)
	s.MaxGrade = parseFloat(get(FieldMaxGrade), FieldMaxGrade, errs)
	s.Crr = parseFloat(get(FieldCrr), FieldCrr, errs)
	s.EstPowerW = parseFloat(get(FieldEstPower), FieldEstPower, errs)
	s.BRouterURL = strings.TrimSpace(get(FieldBRouterURL))
	// A form from an older page has no map fields: keep the defaults.
	if v := strings.TrimSpace(get(FieldMapTileURL)); v != "" {
		s.MapTileURL = v
	}
	s.MapAPIKey = strings.TrimSpace(get(FieldMapAPIKey))
	if v := strings.TrimSpace(get(FieldMapCredit)); v != "" {
		s.MapCredit = v
	}
	if len(errs) > 0 {
		return s, errs
	}
	return s, s.Check()
}

func parseFloat(raw, field string, errs map[string]string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		errs[field] = "This field is required."
		return 0
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		errs[field] = "Enter a number."
		return 0
	}
	return v
}
