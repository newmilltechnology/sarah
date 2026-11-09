package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"newmill-platform/client/coreclient"
	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

func main() {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")

	serverURL := os.Getenv("NEWMILL_SERVER_URL")
	if serverURL == "" {
		serverURL = "https://127.0.0.1:8443"
	}
	certPath := os.Getenv("NEWMILL_SERVER_CERT")
	if certPath == "" {
		certPath = "dev/certs/cert.pem"
	}

	pool := x509.NewCertPool()
	if pem, err := os.ReadFile(certPath); err == nil {
		pool.AppendCertsFromPEM(pem)
	}

	hc := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS13,
				RootCAs:    pool,
			},
		},
	}

	cc, err := coreclient.New(serverURL, hc)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Bedstone preview failed")
		os.Exit(1)
	}

	h := newSignedHandler(recs, cc)

	app := application.New(application.Options{
		Name: "Bedstone",
		Assets: application.AssetOptions{
			Handler:        h,
			DisableLogging: true,
		},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "Bedstone - preview (synthetic data)",
		Width:  1100,
		Height: 720,
		URL:    "/",
	})

	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Bedstone preview failed")
		os.Exit(1)
	}
}
