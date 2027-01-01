// Command niemandsland runs the bike trainer control web app.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	// Embed the time zone database so rides get the right local timestamp
	// even on systems without /usr/share/zoneinfo.
	_ "time/tzdata"

	"niemandsland/internal/cli"
	"niemandsland/internal/demo"
	"niemandsland/internal/server"
	"niemandsland/internal/settings"
	"niemandsland/internal/tlscert"
	"niemandsland/internal/version"
)

func main() {
	logger := log.New(os.Stderr, "", log.LstdFlags)

	opts, warnings, err := cli.Parse(os.Args[1:], os.Getenv)
	if errors.Is(err, cli.ErrHelp) {
		cli.Usage(os.Stdout)
		return
	}
	if err != nil {
		logger.Fatalf("config: %v", err)
	}
	for _, warning := range warnings {
		logger.Printf("config: %s", warning)
	}
	logger.Printf("Niemandsland %s", version.Version)
	logOptions(logger, opts)
	logSettings(logger, opts.DataDir)

	if opts.Demo {
		if err := demo.CheckAndMarkDataDir(opts.DataDir); err != nil {
			logger.Fatalf("demo: %v", err)
		}
	}

	cert, key, err := certificate(opts.CertFile, opts.KeyFile, opts.DataDir, logger)
	if err != nil {
		logger.Fatalf("certificate: %v", err)
	}
	if opts.CertInfo {
		logger.Printf("Certificate file: %s", cert)
		return
	}
	if opts.Demo {
		logger.Printf("Demo mode: simulated trainer, sample route in %s", opts.DataDir)
	}

	app, err := server.New(server.Config{
		DataDir:             opts.DataDir,
		PhotonURL:           opts.PhotonURL,
		Logger:              logger,
		AllowedHosts:        opts.AllowedHosts,
		AllowPrivateBRouter: opts.AllowPrivateBRouter,
		AllowPrivateDreeve:  opts.AllowPrivateDreeve,
		DreeveAPIKey:        opts.DreeveAPIKey,
		Demo:                opts.Demo,
		BLE:                 opts.BLE,
		BLEAdapter:          opts.BLEAdapter,
		AuthToken:           opts.AuthToken,
	})
	if err != nil {
		logger.Fatalf("start: %v", err)
	}

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", opts.Addr)
	if err != nil {
		logger.Fatalf("listen: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              opts.Addr,
		Handler:           app,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       2 * time.Minute,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	go func() {
		logger.Printf("Niemandsland is running at https://%s", opts.Addr)
		if err := httpSrv.ServeTLS(listener, cert, key); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatalf("serve: %v", err)
		}
	}()

	<-stop
	logger.Print("Shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		logger.Printf("shutdown: %v", err)
	}
	// End the Bluetooth session and its event streams.
	if err := app.Close(); err != nil {
		logger.Printf("shutdown: %v", err)
	}
}

// logOptions dumps the resolved startup options.
func logOptions(logger *log.Logger, opts cli.Options) {
	// Never log the token or the Dreeve key itself, only whether they are set.
	logger.Printf("config: addr=%q data=%q photon=%q cert=%q key=%q cert-info=%t allowed-hosts=%q allow-private-brouter=%t allow-private-dreeve=%t dreeve-key=%t demo=%t ble=%q ble-adapter=%q auth=%t",
		opts.Addr, opts.DataDir, opts.PhotonURL, opts.CertFile, opts.KeyFile, opts.CertInfo,
		strings.Join(opts.AllowedHosts, ","), opts.AllowPrivateBRouter, opts.AllowPrivateDreeve, opts.DreeveAPIKey != "", opts.Demo, opts.BLE, opts.BLEAdapter, opts.AuthToken != "")
}

// logSettings dumps the stored rider settings. A read error is logged and the
// values are skipped; the server falls back to the defaults on its own load.
func logSettings(logger *log.Logger, dataDir string) {
	set, err := settings.NewStore(filepath.Join(dataDir, "settings.json")).Load()
	if err != nil {
		logger.Printf("settings: %v", err)
		return
	}
	logger.Printf("settings: riderKg=%g bikeKg=%g maxGrade=%g crr=%g estPowerW=%g ftpW=%g brouterUrl=%q",
		set.RiderKG, set.BikeKG, set.MaxGrade, set.Crr, set.EstPowerW, set.FTPW, set.BRouterURL)
}

// certificate returns the certificate and key files to serve. Without --cert
// and --key it uses a self-signed pair in the data directory and creates one
// on first start.
func certificate(certFile, keyFile, dataDir string, logger *log.Logger) (cert, key string, err error) {
	if certFile == "" {
		certFile = filepath.Join(dataDir, "tls", "cert.pem")
		keyFile = filepath.Join(dataDir, "tls", "key.pem")
		created, err := tlscert.Ensure(certFile, keyFile, time.Now())
		if err != nil {
			return "", "", err
		}
		if created {
			logger.Printf("Created a self-signed certificate: %s", certFile)
		}
	}
	fingerprint, err := tlscert.Fingerprint(certFile)
	if err != nil {
		return "", "", err
	}
	logger.Printf("Certificate SHA-256: %s", fingerprint)
	return certFile, keyFile, nil
}
