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
	"sync"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/geo"
	"niemandsland/internal/units"
)

// ErrCorrupt marks a settings file that exists but cannot be decoded.
// Other load errors are I/O failures, not content that needs a reset.
var ErrCorrupt = errors.New("settings file is corrupt")

// InvalidError reports settings whose values are out of range. It wraps
// ErrCorrupt, so a stored file with bad values is still reported as corrupt
// while a backup import can show which value was rejected.
type InvalidError struct{ Problem string }

func (e *InvalidError) Error() string { return "settings file is corrupt: " + e.Problem }

// Unwrap returns ErrCorrupt so errors.Is(err, ErrCorrupt) stays true.
func (e *InvalidError) Unwrap() error { return ErrCorrupt }

// Settings are the user preferences.
type Settings struct {
	RiderKG      float64 `json:"riderKg"`
	BikeKG       float64 `json:"bikeKg"`
	MaxGrade     float64 `json:"maxGrade"`  // percent, clamps the route grade
	Crr          float64 `json:"crr"`       // coefficient of rolling resistance
	EstPowerW    float64 `json:"estPowerW"` // watts, for route time estimates and reference-power rides
	FTPW         float64 `json:"ftpW"`      // watts, 0 means unset; display-only power zones
	BRouterURL   string  `json:"brouterUrl"`
	DreeveURL    string  `json:"dreeveUrl"`    // base URL of a self-hosted Dreeve instance
	DreeveUpload string  `json:"dreeveUpload"` // off, onDemand or auto
	Units        string  `json:"units"`        // metric or imperial, display only
	AutoPause    bool    `json:"autoPause"`    // pause a ride when the rider stops pedalling
	// PowerAvg3s shows the mean of the last three 1 s samples on the live
	// Power readout; recorded samples and averages stay raw.
	PowerAvg3s bool `json:"powerAvg3s"`
	// SoundCues plays short beeps at step changes and the end of a free
	// profile or workout; off by default, no AudioContext while off.
	SoundCues bool `json:"soundCues"`
}

// Dreeve upload modes.
const (
	DreeveUploadOff      = "off"
	DreeveUploadOnDemand = "onDemand"
	DreeveUploadAuto     = "auto"
)

// ValidDreeveUpload reports whether mode is a known Dreeve upload mode.
func ValidDreeveUpload(mode string) bool {
	return mode == DreeveUploadOff || mode == DreeveUploadOnDemand || mode == DreeveUploadAuto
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
	MinFTP    = 50.0
	MaxFTP    = 1000.0

	// dragPerKg is the wind resistance coefficient per kilogram of rider
	// and bike, in kg/m.
	dragPerKg = 0.0044
	maxURLLen = 300
)

// Field names used as keys in the problem map.
const (
	FieldRider        = "riderKg"
	FieldBike         = "bikeKg"
	FieldMaxGrade     = "maxGrade"
	FieldCrr          = "crr"
	FieldEstPower     = "estPowerW"
	FieldFTP          = "ftpW"
	FieldBRouterURL   = "brouterUrl"
	FieldDreeveURL    = "dreeveUrl"
	FieldDreeveUpload = "dreeveUpload"
	FieldUnits        = "units"
	FieldAutoPause    = "autoPause"
	FieldPowerAvg3s   = "powerAvg3s"
	FieldSoundCues    = "soundCues"
)

// Defaults returns the settings of a fresh installation.
func Defaults() Settings {
	return Settings{
		RiderKG:      75,
		BikeKG:       10,
		MaxGrade:     10,
		Crr:          0.004,
		EstPowerW:    150,
		BRouterURL:   geo.DefaultBRouterURL,
		DreeveURL:    "",
		DreeveUpload: DreeveUploadOff,
		Units:        units.Metric,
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
	if s.FTPW != 0 && (math.IsNaN(s.FTPW) || math.IsInf(s.FTPW, 0) || !inRange(s.FTPW, MinFTP, MaxFTP)) {
		errs[FieldFTP] = fmt.Sprintf("FTP must be between %.0f and %.0f W.", MinFTP, MaxFTP)
	}
	if err := checkBRouterURL(s.BRouterURL); err != nil {
		errs[FieldBRouterURL] = err.Error()
	}
	if s.DreeveURL != "" {
		if err := checkDreeveURL(s.DreeveURL); err != nil {
			errs[FieldDreeveURL] = err.Error()
		}
	}
	if !ValidDreeveUpload(s.DreeveUpload) {
		errs[FieldDreeveUpload] = "dreeve upload mode must be off, onDemand or auto."
	}
	if s.DreeveUpload != DreeveUploadOff && s.DreeveURL == "" {
		errs[FieldDreeveURL] = "dreeve URL is required when upload is not off."
	}
	if !units.Valid(s.Units) {
		errs[FieldUnits] = "Units must be metric or imperial."
	}
	return errs
}

// Validate returns the first problem with the settings.
func (s Settings) Validate() error {
	errs := s.Check()
	for _, field := range []string{FieldRider, FieldBike, FieldMaxGrade, FieldCrr, FieldEstPower, FieldFTP, FieldBRouterURL, FieldDreeveURL, FieldDreeveUpload, FieldUnits} {
		if msg, ok := errs[field]; ok {
			return errors.New(msg)
		}
	}
	return nil
}

func checkBRouterURL(raw string) error {
	switch {
	case raw == "":
		return errors.New("BRouter URL is required")
	case len(raw) > maxURLLen:
		return errors.New("BRouter URL is too long")
	case strings.ContainsAny(raw, " \t\r\n"):
		return errors.New("BRouter URL must not contain spaces")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("BRouter URL is not valid")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("BRouter URL must start with http:// or https://")
	}
	if u.Host == "" {
		return errors.New("BRouter URL needs a host")
	}
	return nil
}

func checkDreeveURL(raw string) error {
	switch {
	case raw == "":
		return errors.New("dreeve URL is required")
	case len(raw) > maxURLLen:
		return errors.New("dreeve URL is too long")
	case strings.ContainsAny(raw, " \t\r\n"):
		return errors.New("dreeve URL must not contain spaces")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("dreeve URL is not valid")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("dreeve URL must start with http:// or https://")
	}
	if u.Host == "" {
		return errors.New("dreeve URL needs a host")
	}
	return nil
}

// CheckDestination rejects a BRouter URL whose host is a loopback or private
// literal unless allowPrivate is set. Hostnames that resolve inward are
// rejected at dial time as well.
func CheckDestination(raw string, allowPrivate bool) error {
	if allowPrivate {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("BRouter URL is not valid")
	}
	if geo.IsPrivateHost(u.Hostname()) {
		return errors.New("BRouter URL must be public unless a private BRouter is enabled")
	}
	return nil
}

// CheckDreeveDestination rejects a Dreeve URL whose host is a loopback or
// private literal unless allowPrivate is set. Independent from the BRouter
// guard: a self-hosted Dreeve is usually on a private address, and the two
// destinations are independent trust decisions.
func CheckDreeveDestination(raw string, allowPrivate bool) error {
	if allowPrivate {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("dreeve URL is not valid")
	}
	if geo.IsPrivateHost(u.Hostname()) {
		return errors.New("dreeve URL must be public unless a private dreeve is enabled")
	}
	return nil
}

func inRange(v, lo, hi float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi
}

// Store keeps the settings in a JSON file. The mutex covers the whole
// load-modify-save cycle, so a concurrent form save and backup import
// cannot interleave reads and writes.
type Store struct {
	path string
	mu   sync.Mutex
}

// NewStore returns a store backed by path.
func NewStore(path string) *Store { return &Store{path: path} }

// Load reads the settings. A missing file yields the defaults. An
// unreadable file also yields the defaults, together with an error.
func (st *Store) Load() (Settings, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	data, err := os.ReadFile(st.path)
	if err != nil {
		if os.IsNotExist(err) {
			return Defaults(), nil
		}
		return Defaults(), fmt.Errorf("read settings: %w", err)
	}
	return Decode(data)
}

// Decode reads a settings JSON document, filling missing fields from the
// defaults and validating the result. A hand-edited or legacy file is not
// trusted: an out-of-range mass, rolling resistance or a private BRouter
// URL would reach the simulation and the boot JSON, so an invalid document
// comes back as ErrCorrupt.
//
// Decode is a pure function with no shared state; it is called both under
// the Store mutex (from Load) and lock-free (from backup import planning).
// Callers that need serialization must hold the Store mutex themselves.
func Decode(data []byte) (Settings, error) {
	// Pointers separate a missing field (older or hand-edited file) from a
	// legitimate zero: a saved 0 % grade cap or zero rolling resistance must
	// survive a reload instead of snapping back to the default.
	var stored struct {
		RiderKG      *float64 `json:"riderKg"`
		BikeKG       *float64 `json:"bikeKg"`
		MaxGrade     *float64 `json:"maxGrade"`
		Crr          *float64 `json:"crr"`
		EstPowerW    *float64 `json:"estPowerW"`
		FTPW         *float64 `json:"ftpW"`
		BRouterURL   *string  `json:"brouterUrl"`
		DreeveURL    *string  `json:"dreeveUrl"`
		DreeveUpload *string  `json:"dreeveUpload"`
		Units        *string  `json:"units"`
		AutoPause    *bool    `json:"autoPause"`
		PowerAvg3s   *bool    `json:"powerAvg3s"`
		SoundCues    *bool    `json:"soundCues"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return Defaults(), fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	s := Defaults()
	if stored.RiderKG != nil {
		s.RiderKG = *stored.RiderKG
	}
	if stored.BikeKG != nil {
		s.BikeKG = *stored.BikeKG
	}
	if stored.MaxGrade != nil {
		s.MaxGrade = *stored.MaxGrade
	}
	if stored.Crr != nil {
		s.Crr = *stored.Crr
	}
	if stored.EstPowerW != nil {
		s.EstPowerW = *stored.EstPowerW
	}
	if stored.FTPW != nil {
		s.FTPW = *stored.FTPW
	}
	if stored.BRouterURL != nil && *stored.BRouterURL != "" {
		s.BRouterURL = *stored.BRouterURL
	}
	if stored.DreeveURL != nil {
		s.DreeveURL = *stored.DreeveURL
	}
	if stored.DreeveUpload != nil && *stored.DreeveUpload != "" {
		s.DreeveUpload = *stored.DreeveUpload
	}
	if stored.Units != nil && *stored.Units != "" {
		s.Units = *stored.Units
	}
	if stored.AutoPause != nil {
		s.AutoPause = *stored.AutoPause
	}
	if stored.PowerAvg3s != nil {
		s.PowerAvg3s = *stored.PowerAvg3s
	}
	if stored.SoundCues != nil {
		s.SoundCues = *stored.SoundCues
	}
	if len(s.Check()) > 0 {
		problem := "invalid stored settings"
		if err := s.Validate(); err != nil {
			problem = err.Error()
		}
		return Defaults(), &InvalidError{Problem: problem}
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
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(st.path), 0o750); err != nil {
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
	s.FTPW = parseOptionalFloat(get(FieldFTP), FieldFTP, errs)
	s.BRouterURL = strings.TrimSpace(get(FieldBRouterURL))
	s.DreeveURL = strings.TrimSpace(get(FieldDreeveURL))
	if raw := strings.TrimSpace(get(FieldDreeveUpload)); raw != "" {
		s.DreeveUpload = raw
	}
	if raw := strings.TrimSpace(get(FieldUnits)); raw != "" {
		s.Units = raw
	}
	s.AutoPause = parseCheckbox(get(FieldAutoPause))
	s.PowerAvg3s = parseCheckbox(get(FieldPowerAvg3s))
	s.SoundCues = parseCheckbox(get(FieldSoundCues))
	if len(errs) > 0 {
		return s, errs
	}
	return s, s.Check()
}

// parseCheckbox reads an HTML checkbox: a checked box submits its value, an
// unchecked one sends nothing at all.
func parseCheckbox(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes":
		return true
	}
	return false
}

func parseOptionalFloat(raw, field string, errs map[string]string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		errs[field] = "Enter a number."
		return 0
	}
	return v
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
