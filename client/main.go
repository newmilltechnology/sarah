package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"newmill-platform/client/coreclient"
)

// main opens the window. Development: NEWMILL_SERVER_URL and
// NEWMILL_SERVER_CERT name a server already running. Installed: window.json
// in the data folder names the local server, which the window starts if
// it is not running yet and stops when the window closes.
func main() {
	serverURL := os.Getenv("NEWMILL_SERVER_URL")
	certPath := os.Getenv("NEWMILL_SERVER_CERT")
	clinic := ""
	var server interface{ Kill() error }

	if serverURL == "" {
		settings, err := loadSettings(dataDir())
		if err == nil {
			serverURL, certPath, clinic = settings.ServerURL, settings.Cert, settings.ClinicID
			exe, _ := os.Executable()
			u, perr := url.Parse(serverURL)
			if perr != nil {
				fail()
			}
			cmd, serr := startServer(filepath.Dir(exe), dataDir(), u.Host)
			if serr != nil {
				fail()
			}
			if cmd != nil {
				server = cmd.Process
			}
		} else {
			serverURL, certPath = "https://127.0.0.1:8443", "dev/certs/cert.pem"
		}
	}
	if certPath == "" {
		certPath = "dev/certs/cert.pem"
	}

	pool := x509.NewCertPool()
	if pem, err := os.ReadFile(certPath); err == nil {
		pool.AppendCertsFromPEM(pem)
	}
	hc := &http.Client{
		Timeout:   15 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool}},
	}
	cc, err := coreclient.New(serverURL, hc)
	if err != nil {
		fail()
	}

	h := newLiveHandler(cc, time.Local)
	h.clinic = clinic

	app := application.New(application.Options{
		Name:   "Bedstone",
		Assets: application.AssetOptions{Handler: h, DisableLogging: true},
	})
	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "Bedstone (synthetic data)",
		Width:  1200,
		Height: 800,
		URL:    "/",
	})
	err = app.Run()
	if server != nil {
		_ = server.Kill()
	}
	if err != nil {
		fail()
	}
}

func fail() {
	fmt.Fprintln(os.Stderr, "Bedstone could not start")
	os.Exit(1)
}
