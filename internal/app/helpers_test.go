package app

import (
	"github.com/waygu-music-plugin/sdk/pluginapi"
	"github.com/waygu-music-plugin/sdk/pluginapi/artwork"

	"waygu-music/internal/player"
)

func newTestApp() *app {
	a := &app{}
	a.art = artwork.NewCache(func(func()) {})
	a.pl = player.New(func(func()) {})
	a.pl.SetVolume(0.5)
	return a
}

func (a *app) view()         { a.windowRoot(pluginapi.MainWindow)() }
func (a *app) settingsView() { a.windowRoot(pluginapi.SettingsWindow)() }

func testRegistration(id pluginapi.ID, configure func(pluginapi.Startup) pluginapi.Adapter) pluginapi.Registration {
	return pluginapi.Registration{
		Info: pluginapi.Info{ID: id, Name: string(id)},
		Start: func(s pluginapi.Startup) pluginapi.Adapter {
			s.RegisterWindow(pluginapi.MainWindow, pluginapi.Window{Root: func() {}})
			if configure != nil {
				return configure(s)
			}
			return testPluginAdapter{}
		},
	}
}
