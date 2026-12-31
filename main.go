package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	keepCrashes()
	app := NewApp()
	err := wails.Run(&options.App{
		Title:            "Owlbright",
		Width:            1240,
		Height:           820,
		MinWidth:         760,
		MinHeight:        520,
		AssetServer:      &assetserver.Options{Assets: assets, Handler: modelFiles{app}},
		BackgroundColour: &options.RGBA{R: 23, G: 24, B: 28, A: 1},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		Bind:             []interface{}{app},
		Mac: &mac.Options{
			TitleBar:             mac.TitleBarHiddenInset(),
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			About: &mac.AboutInfo{
				Title:   "Owlbright",
				Message: "A local chat app for DeepSeek V4 Flash and other local models.",
			},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
}
