// Command niemandsland runs the bike trainer control web app.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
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

	"niemandsland/internal/geo"
	"niemandsland/internal/server"
	"niemandsland/internal/tlscert"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8443", "address to listen on")
	dataDir := flag.String("data", "data", "directory for routes, rides and settings")
	photonURL := flag.String("photon", geo.DefaultPhotonURL, "Photon geocoder base URL")
	certFile := flag.String("cert", "", "TLS certificate file (default: a self-signed certificate in the data directory)")
	keyFile := flag.String("key", "", "TLS private key file (default: next to the certificate)")
	certInfo := flag.Bool("cert-info", false, "ensure the certificate, print its fingerprint and exit")
	allowedHosts := flag.String("allowed-hosts", "", "comma-separated Host names (optionally host:port) the app answers; default loopback only")
	allowPrivateBRouter := flag.Bool("allow-private-brouter", envBool("NIEMANDSLAND_ALLOW_PRIVATE_BROUTER"),
		"allow BRouter URLs on localhost or private networks (env: NIEMANDSLAND_ALLOW_PRIVATE_BROUTER)")
	flag.Parse()

	logger := log.New(os.Stderr, "", log.LstdFlags)

	cert, key, err := certificate(*certFile, *keyFile, *dataDir, logger)
	if err != nil {
		logger.Fatalf("certificate: %v", err)
	}
	if *certInfo {
		logger.Printf("Certificate file: %s", cert)
		return
	}

	app, err := server.New(server.Config{
		DataDir:             *dataDir,
		PhotonURL:           *photonURL,
		Logger:              logger,
		AllowedHosts:        splitList(*allowedHosts),
		AllowPrivateBRouter: *allowPrivateBRouter,
	})
	if err != nil {
		logger.Fatalf("start: %v", err)
	}

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", *addr)
	if err != nil {
		logger.Fatalf("listen: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              *addr,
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
		logger.Printf("Niemandsland is running at https://%s", *addr)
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

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// certificate returns the certificate and key files to serve. Without -cert
// and -key it uses a self-signed pair in the data directory and creates one
// on first start.
func certificate(certFile, keyFile, dataDir string, logger *log.Logger) (cert, key string, err error) {
	if (certFile == "") != (keyFile == "") {
		return "", "", errors.New("-cert and -key must be given together")
	}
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
