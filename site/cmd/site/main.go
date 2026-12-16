package main

import (
	"log"
	"runtime"

	"github.com/Cyenoch/mygostack/site/app"
	kit "github.com/Cyenoch/mygoui"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	mygo.App.WhenReady(func() {
		chrome := kit.WindowChrome{
			Title:          "MyGo Stack · Documentation & Live Playgrounds",
			Width:          1440,
			Height:         900,
			MinWidth:       390,
			MinHeight:      560,
			TitleBarHeight: 52,
			StateKey:       "mygostack-site",
			Content:        ui.View(app.View),
		}
		if runtime.GOOS == "darwin" {
			chrome.TrafficLightPosition = &mygo.Point{X: 16, Y: 19}
		}
		mygo.NewWindow(kit.WindowOptions(chrome))
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
