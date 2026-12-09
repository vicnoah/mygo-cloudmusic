package app

import (
	"errors"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/waygu-music-plugin/sdk/pluginapi"
)

type pluginStartup struct {
	failed  pluginapi.ID
	failure string
	timer   *time.Timer
	notice  *mygo.Window
}

func (a *app) startupWindowOptions() mygo.WindowOptions {
	options := a.windowOptions(pluginapi.MainWindow)
	link := a.pluginLink
	if a.managedPlugins != nil && (link.repo != "" || link.message != "" || string(a.platformID) != a.settings.Platform) {
		// Keep the host window available for dispatch without mounting a
		// platform until the requested platform is ready.
		a.platformID = ""
		options.Hidden = true
	} else {
		a.activatePlatformView()
	}
	return options
}

func (a *app) resumeStartupPlatform() {
	if a.quitting || a.platformID != "" || a.pluginsWin != nil || a.pluginStartup.failure != "" {
		return
	}
	id := pluginapi.ID(a.settings.Platform)
	if a.hasPlatform(id) {
		a.commitPlatform(id, false)
		return
	}
	if local := a.localPlugins[id]; local != nil && local.program.Path != "" {
		a.startLocalPlugin(id)
		return
	}
	a.failPluginStartup(id, errors.New("找不到上次使用的插件入口"))
}

func (a *app) startupPluginName(id pluginapi.ID) string {
	if local := a.localPlugins[id]; local != nil {
		if pkg := a.managedPlugins[local.program.Identity.Package]; pkg != nil && pkg.name != "" {
			return pkg.name
		}
	}
	return string(id)
}

func (a *app) scheduleStartupNotice(local *localPlugin, request uint64) {
	if a.pluginsWin != nil {
		return
	}
	a.pluginStartup.timer = time.AfterFunc(650*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if a.quitting || a.platformID != "" || a.pluginsWin != nil || local.pending == nil || local.request != request {
				return
			}
			name := a.startupPluginName(local.entry.ID)
			a.pluginStartup.notice = mygo.NewWindow(mygo.WindowOptions{
				Title: appName, Width: 350, Height: 115, UseContentSize: true,
				DisableResize: true, DisableMaximize: true, DisableMinimize: true, DisableClose: true,
				Content: ui.View(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(22), s.Gap(8)).Children(func() {
						ui.Text("正在启动 "+name).Style(s.FontSize(17), s.FontWeight(650))
						ui.Text("正在准备插件窗口…").Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					})
				}),
			})
			_ = a.pluginStartup.notice.SetIcon(desktopApplicationIcon())
			a.syncDock()
		})
	})
}

func (a *app) dismissStartupNotice() {
	if timer := a.pluginStartup.timer; timer != nil {
		timer.Stop()
		a.pluginStartup.timer = nil
	}
	if notice := a.pluginStartup.notice; notice != nil {
		a.pluginStartup.notice = nil
		notice.Destroy()
		a.syncDock()
	}
}

func (a *app) failPluginStartup(id pluginapi.ID, err error) {
	a.dismissStartupNotice()
	a.pluginStartup.failed = id
	a.pluginStartup.failure = "无法启动 " + a.startupPluginName(id) + "：" + err.Error()
	a.openPluginManager()
	a.redraw()
}
