package main

import (
	"fmt"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"

	"newmill-platform/internal/modules/clientrecord/clientfixtures"
)

func main() {
	recs := clientfixtures.Generate(1, 25, "SYNTH-tenant-preview")
	h := newHandler(recs)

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
