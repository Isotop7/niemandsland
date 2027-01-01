// Package cli resolves the startup options from flags and the environment.
package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"niemandsland/internal/demo"
	"niemandsland/internal/geo"
)

// ErrHelp is returned when the arguments ask for usage instead of a run.
var ErrHelp = errors.New("help requested")

// Options are the settings needed to start the server.
type Options struct {
	Addr                string
	DataDir             string
	PhotonURL           string
	CertFile            string
	KeyFile             string
	CertInfo            bool
	AllowedHosts        []string
	AllowPrivateBRouter bool
	AllowPrivateDreeve  bool
	DreeveAPIKey        string
	Demo                bool
	BLE                 string
	BLEAdapter          string
	AuthToken           string
}

type kind int

const (
	stringValue kind = iota
	boolValue
	listValue
)

type option struct {
	flag    string
	env     string
	kind    kind
	def     string
	meaning string
}

var options = []option{
	{flag: "addr", env: "NL_ADDR", kind: stringValue, def: "127.0.0.1:8443", meaning: "address to listen on"},
	{flag: "data", env: "NL_DATA", kind: stringValue, def: "data", meaning: "directory for routes, rides and settings"},
	{flag: "photon", env: "NL_PHOTON", kind: stringValue, def: geo.DefaultPhotonURL, meaning: "Photon geocoder base URL"},
	{flag: "cert", env: "NL_CERT", kind: stringValue, meaning: "TLS certificate file (default: a self-signed certificate in the data directory)"},
	{flag: "key", env: "NL_KEY", kind: stringValue, meaning: "TLS private key file (default: next to the certificate)"},
	{flag: "cert-info", env: "NL_CERT_INFO", kind: boolValue, def: "false", meaning: "ensure the certificate, print its fingerprint and exit"},
	{flag: "allowed-hosts", env: "NL_ALLOWED_HOSTS", kind: listValue, meaning: "comma-separated Host names (optionally host:port) the app answers; default loopback only"},
	{flag: "allow-private-brouter", env: "NL_ALLOW_PRIVATE_BROUTER", kind: boolValue, def: "false", meaning: "allow BRouter URLs on localhost or private networks"},
	{flag: "allow-private-dreeve", env: "NL_ALLOW_PRIVATE_DREEVE", kind: boolValue, def: "false", meaning: "allow Dreeve URLs on localhost or private networks"},
	{flag: "dreeve-api-key", env: "NL_DREEVE_API_KEY", kind: stringValue, meaning: "Dreeve API key for ride uploads (never stored in settings or logs)"},
	{flag: "demo", env: "NL_DEMO", kind: boolValue, def: "false", meaning: "serve the demo: simulated trainer, sample route and rate-limited route planning, no hardware; uses its own data directory and refuses one that already holds rides or a settings file"},
	{flag: "ble", env: "NL_BLE", kind: stringValue, def: "browser", meaning: "Bluetooth mode: browser (Web Bluetooth in the page), server (the host's BlueZ adapter, for browsers without Web Bluetooth) or auto (server when the adapter answers and is powered, else browser)"},
	{flag: "ble-adapter", env: "NL_BLE_ADAPTER", kind: stringValue, def: "hci0", meaning: "BlueZ adapter name for --ble server mode (list adapters with bluetoothctl list)"},
	{flag: "auth-token", env: "NL_AUTH_TOKEN", kind: stringValue, meaning: "shared secret required on every request, sent as a bearer token or entered at /login; empty disables authentication"},
}

// Parse resolves the options. An explicit flag beats a non-empty environment
// variable, which beats the default. The returned warnings are not errors; the
// caller reports them before starting.
func Parse(args []string, getenv func(string) string) (Options, []string, error) {
	flags, err := parseFlags(args)
	if err != nil {
		return Options{}, nil, err
	}

	values := make(map[string]string, len(options))
	for _, o := range options {
		if value, ok := flags[o.flag]; ok {
			values[o.flag] = value
			continue
		}
		if value := getenv(o.env); value != "" {
			values[o.flag] = value
			continue
		}
	}

	var warnings []string
	if _, ok := values["allow-private-brouter"]; !ok {
		if value := getenv("NIEMANDSLAND_ALLOW_PRIVATE_BROUTER"); value != "" {
			values["allow-private-brouter"] = value
			warnings = append(warnings, "NIEMANDSLAND_ALLOW_PRIVATE_BROUTER is deprecated; use NL_ALLOW_PRIVATE_BROUTER")
		}
	}
	for _, o := range options {
		if _, ok := values[o.flag]; !ok {
			values[o.flag] = o.def
		}
	}

	var opts Options
	for _, o := range options {
		if err := assign(&opts, o, values[o.flag]); err != nil {
			return Options{}, nil, err
		}
	}
	if opts.Addr == "" {
		return Options{}, nil, errors.New("--addr must not be empty")
	}
	if opts.DataDir == "" {
		return Options{}, nil, errors.New("--data must not be empty")
	}
	if opts.PhotonURL == "" {
		return Options{}, nil, errors.New("--photon must not be empty")
	}
	switch opts.BLE {
	case "browser", "server", "auto":
	default:
		return Options{}, nil, fmt.Errorf("--ble must be browser, server or auto, not %q", opts.BLE)
	}
	if opts.BLEAdapter == "" {
		return Options{}, nil, errors.New("--ble-adapter must not be empty")
	}
	if (opts.CertFile == "") != (opts.KeyFile == "") {
		return Options{}, nil, errors.New("--cert and --key must be given together")
	}
	// Trim once so a token padded by an env file matches the bearer header,
	// which is trimmed when parsed.
	_, flagToken := flags["auth-token"]
	opts.AuthToken = strings.TrimSpace(opts.AuthToken)
	if (flagToken || getenv("NL_AUTH_TOKEN") != "") && opts.AuthToken == "" {
		return Options{}, nil, errors.New("--auth-token must not be empty")
	}
	if opts.Demo {
		// Demo mode never touches real rider data: it gets its own data
		// directory by default and refuses one that holds real data.
		_, explicitData := flags["data"]
		if getenv("NL_DATA") != "" {
			explicitData = true
		}
		if !explicitData {
			opts.DataDir = "data-demo"
		}
		if err := demo.CheckDataDir(opts.DataDir); err != nil {
			return Options{}, nil, err
		}
	}
	return opts, warnings, nil
}

func parseFlags(args []string) (map[string]string, error) {
	byFlag := make(map[string]option, len(options))
	for _, o := range options {
		byFlag[o.flag] = o
	}

	flags := make(map[string]string)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" {
			return nil, ErrHelp
		}
		if !strings.HasPrefix(arg, "--") {
			if strings.HasPrefix(arg, "-") {
				return nil, fmt.Errorf("flag %s must start with --", arg)
			}
			return nil, fmt.Errorf("unexpected argument %q", arg)
		}

		name, value, hasValue := strings.Cut(arg[2:], "=")
		o, ok := byFlag[name]
		if !ok {
			return nil, fmt.Errorf("unknown flag --%s", name)
		}
		if o.kind == boolValue {
			if !hasValue {
				value = "true"
			}
		} else if !hasValue {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("flag --%s needs a value", name)
			}
			i++
			value = args[i]
		}
		if _, err := convert(o, value, "--"+name); err != nil {
			return nil, err
		}
		flags[name] = value
	}
	return flags, nil
}

func assign(opts *Options, o option, value string) error {
	converted, err := convert(o, value, o.env)
	if err != nil {
		return err
	}
	switch o.flag {
	case "addr":
		opts.Addr = converted
	case "data":
		opts.DataDir = converted
	case "photon":
		opts.PhotonURL = converted
	case "cert":
		opts.CertFile = converted
	case "key":
		opts.KeyFile = converted
	case "cert-info":
		opts.CertInfo = converted == "true"
	case "allowed-hosts":
		opts.AllowedHosts = splitList(converted)
	case "allow-private-brouter":
		opts.AllowPrivateBRouter = converted == "true"
	case "allow-private-dreeve":
		opts.AllowPrivateDreeve = converted == "true"
	case "dreeve-api-key":
		opts.DreeveAPIKey = converted
	case "demo":
		opts.Demo = converted == "true"
	case "ble":
		opts.BLE = converted
	case "ble-adapter":
		opts.BLEAdapter = converted
	case "auth-token":
		opts.AuthToken = converted
	}
	return nil
}

// convert checks a value and returns its canonical form. source names the
// flag or environment variable in errors.
func convert(o option, value, source string) (string, error) {
	switch o.kind {
	case boolValue:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1", "yes", "on":
			return "true", nil
		case "false", "0", "no", "off":
			return "false", nil
		default:
			return "", fmt.Errorf("%s: %q is not a boolean (use true/false, 1/0, yes/no or on/off)", source, value)
		}
	case listValue:
		return strings.TrimSpace(value), nil
	case stringValue:
		return value, nil
	}
	return value, nil
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// Usage writes the flag and environment reference.
func Usage(w io.Writer) {
	var b strings.Builder
	b.WriteString("Usage: niemandsland [--flag value]...\n\n")
	b.WriteString("A flag beats an environment variable, which beats the default.\n")
	b.WriteString("Boolean flags take no following value: --cert-info means true; use --cert-info=false to turn it off.\n\n")
	b.WriteString("Options:\n")
	for _, o := range options {
		b.WriteString("  --" + o.flag + "\n      " + o.meaning + "\n      env: " + o.env)
		if o.def != "" {
			b.WriteString("; default: " + o.def)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n  --help\n      print this help and exit\n")
	_, _ = io.WriteString(w, b.String())
}
