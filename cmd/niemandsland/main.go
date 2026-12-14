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
	"syscall"
	"time"

	// Embed the time zone database so rides get the right local timestamp
	// even on systems without /usr/share/zoneinfo.
	_ "time/tzdata"

	"niemandsland/internal/cli"
	"niemandsland/internal/server"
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

	cert, key, err := certificate(opts.CertFile, opts.KeyFile, opts.DataDir, logger)
	if err != nil {
		logger.Fatalf("certificate: %v", err)
	}
	if opts.CertInfo {
		logger.Printf("Certificate file: %s", cert)
		return
	}

	app, err := server.New(server.Config{
		DataDir:             opts.DataDir,
		PhotonURL:           opts.PhotonURL,
		Logger:              logger,
		AllowedHosts:        opts.AllowedHosts,
		AllowPrivateBRouter: opts.AllowPrivateBRouter,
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
