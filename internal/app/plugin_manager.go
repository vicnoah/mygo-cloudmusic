package app

import (
	"crypto/sha256"
	"fmt"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/waygu-music-plugin/sdk/pluginapi"

	"waygu-music/internal/platformcatalog"
)

func (a *app) hasPluginManager() bool {
	return a.managedPlugins != nil || len(a.platformRegistrations) > 1
}

func (a *app) openPluginManager() {
	a.dismissStartupNotice()
	if a.pluginsWin != nil {
		a.pluginsWin.Show()
		a.pluginsWin.Focus()
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title: "插件管理", Width: 660, Height: 485, MinWidth: 480, MinHeight: 380,
		Content: ui.View(a.pluginManagerView),
	})
	a.pluginsWin = win
	_ = win.SetIcon(desktopApplicationIcon())
	a.syncDock()
	a.refreshPluginCatalog()
	win.SetMenu(mygo.NewMenu(nil))
	win.OnClosed(func() {
		a.pluginsWin = nil
		a.pluginSource = pluginSourceEditor{}
		a.closePluginLink()
		a.syncDock()
		a.resumeStartupPlatform()
	})
	win.Focus()
}

type pluginManagerColors struct {
	background, panel, border, row, active, accent, muted, ink style.Color
}

func managerColors(dark bool) pluginManagerColors {
	if dark {
		return pluginManagerColors{
			background: style.RGB(17, 24, 24), panel: style.RGB(24, 34, 34), border: style.RGB(46, 61, 58),
			row: style.RGB(28, 39, 38), active: style.RGB(34, 58, 48), accent: style.RGB(141, 219, 175),
			muted: style.RGB(163, 180, 172), ink: style.RGB(232, 243, 237),
		}
	}
	return pluginManagerColors{
		background: style.RGB(240, 245, 242), panel: style.RGB(255, 255, 255), border: style.RGB(214, 227, 219),
		row: style.RGB(247, 250, 248), active: style.RGB(228, 245, 235), accent: style.RGB(29, 109, 75),
		muted: style.RGB(82, 104, 95), ink: style.RGB(24, 45, 36),
	}
}

type pluginSourceEditor struct {
	open           bool
	draft          string
	useGitHubProxy bool
	message        string
}

type pluginManagerRowValue struct {
	key, name, detail, message                                             string
	platform                                                               pluginapi.ID
	external, active, busy, installed, expanded, update, rollback, preview bool
}

type pluginManagerCatalog struct {
	rows                                           []pluginManagerRowValue
	managed, refreshing, refreshDisabled, canRetry bool
	failure, errorMessage                          string
	failed                                         pluginapi.ID
}

type pluginManager struct {
	catalog              *ui.Signal[pluginManagerCatalog]
	revision             *ui.Signal[uint64]
	sourceOpen, linkOpen *ui.Signal[bool]
}

func (a *app) managerCatalog() pluginManagerCatalog {
	c := pluginManagerCatalog{
		managed: a.managedPlugins != nil, refreshing: a.pluginCatalogBusy,
		refreshDisabled: a.pluginCatalogBusy || a.pluginRegistry == nil, errorMessage: a.pluginCatalogError,
		failure: a.pluginStartup.failure, failed: a.pluginStartup.failed,
	}
	if local := a.localPlugins[c.failed]; local != nil {
		c.canRetry = local.program.Path != "" && local.pending == nil
	}
	for _, entry := range a.platformRegistrations {
		if a.hasPlatform(entry.ID) {
			c.rows = append(c.rows, pluginManagerRowValue{
				key: "builtin:" + string(entry.ID), name: entry.Name, detail: "内置", platform: entry.ID,
				active: a.platformID == entry.ID, installed: true,
			})
		}
	}
	var ids []string
	for id := range a.managedPlugins {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	owner := a.localPlugins[a.platformID]
	for _, id := range ids {
		pkg := a.managedPlugins[id]
		row := pluginManagerRowValue{
			key: id, external: true, name: pkg.name, platform: a.preferredPluginEntry(pkg),
			active: owner != nil && owner.program.Identity.Package == id,
			busy:   pkg.busy, installed: pkg.installed.Path != "", expanded: a.catalogPackage == id,
			update: pkg.source != "", rollback: pkg.installed.CanRollback, message: pkg.message, preview: pkg.preview,
		}
		if row.name == "" {
			row.name = id
		}
		row.detail = pkg.installed.Version.Version
		if !row.installed {
			row.detail = "未安装"
		}
		for _, entry := range pkg.installed.Platforms {
			local := a.localPlugins[externalRegistration(id, entry).ID]
			if local == nil {
				continue
			}
			row.busy = row.busy || local.pending != nil
			if local.entry.ID == row.platform && local.startError != "" && (c.failure == "" || c.failed != row.platform) {
				row.message = local.startError
			}
		}
		c.rows = append(c.rows, row)
	}
	return c
}

func samePluginManagerCatalog(a, b pluginManagerCatalog) bool {
	return a.managed == b.managed && a.refreshing == b.refreshing && a.refreshDisabled == b.refreshDisabled &&
		a.canRetry == b.canRetry && a.failure == b.failure && a.errorMessage == b.errorMessage && a.failed == b.failed &&
		slices.Equal(a.rows, b.rows)
}

func (a *app) refreshPluginManagerView() {
	if a.managerView == nil {
		return
	}
	a.managerView.catalog.Set(a.managerCatalog())
	a.managerView.sourceOpen.Set(a.pluginSource.open)
	a.managerView.linkOpen.Set(a.pluginLink.open)
	if a.pluginLink.open || a.pluginSource.open {
		a.managerView.revision.Update(func(v uint64) uint64 { return v + 1 })
	}
}

func (a *app) pluginManagerView() {
	m := &pluginManager{
		catalog:    ui.NewSignalFunc(a.managerCatalog(), samePluginManagerCatalog),
		revision:   ui.NewSignal(uint64(0)),
		sourceOpen: ui.NewSignal(a.pluginSource.open), linkOpen: ui.NewSignal(a.pluginLink.open),
	}
	a.managerView = m
	ui.OnCleanup(func() {
		if a.managerView == m {
			a.managerView = nil
		}
	})
	refresh := a.refreshPluginManagerView
	c := ui.Current()
	palette := ui.NewMemo(func() pluginManagerColors { return managerColors(c.Theme().Dark) })
	ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(22), style.Gap(16), style.Background(func() style.Color { return palette.Get().background })).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
			ui.Text("插件管理").Style(style.Grow(1), style.FontSize(24), style.FontWeight(700), style.TextColor(func() style.Color { return palette.Get().ink }))
			ui.Show(func() bool { return m.catalog.Get().managed }, func() {
				ui.Button("刷新").Disabled(func() bool { return m.catalog.Get().refreshDisabled }).OnClick(func() {
					a.refreshPluginCatalog()
					refresh()
				})
				ui.Button("来源设置…").OnClick(func() {
					a.pluginSource = pluginSourceEditor{
						open: true, draft: a.settings.PluginCatalogURL, useGitHubProxy: !a.settings.DisablePluginGitHubProxy,
					}
					refresh()
				})
			})
		})
		ui.DynamicOn(func() string { return m.catalog.Get().failure }, func(failure string) {
			if failure == "" {
				return
			}
			ui.Column().Style(style.Width(style.Fill), style.Padding(12), style.Gap(8), style.Radius(12),
				style.Background(func() style.Color { return palette.Get().panel }), style.BorderWidth(1),
				style.BorderColor(func() style.Color { return palette.Get().border })).Children(func() {
				ui.Text(failure).Style(style.TextColor(style.Palette.Danger))
				ui.Row().Style(style.Gap(8)).Children(func() {
					ui.Button("重试").Disabled(func() bool { return !m.catalog.Get().canRetry }).OnClick(func() {
						a.startLocalPlugin(m.catalog.Peek().failed)
						refresh()
					})
					ui.Button("使用飞牛音乐").OnClick(func() { a.setPlatform(a.defaultPlatform()); refresh() })
				})
			})
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(10), style.Gap(5), style.Radius(14),
			style.Background(func() style.Color { return palette.Get().panel }), style.BorderWidth(1),
			style.BorderColor(func() style.Color { return palette.Get().border })).Children(func() {
			ui.ForStore(func() []pluginManagerRowValue { return m.catalog.Get().rows }, func(row pluginManagerRowValue) string {
				return row.key
			}, func(row *ui.Store[pluginManagerRowValue]) {
				ui.DynamicOn(row.Get, func(value pluginManagerRowValue) { a.pluginManagerRow(value, refresh, palette.Get) })
			})
		})
		ui.Show(func() bool { return m.catalog.Get().refreshing }, func() {
			ui.Text("正在读取插件目录…").Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
		})
		ui.Show(func() bool { return m.catalog.Get().errorMessage != "" }, func() {
			ui.Text(func() string { return m.catalog.Get().errorMessage }).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
		})
	})
	a.pluginManagerSourceDialog(m, m.sourceOpen, refresh, palette.Get)
	a.pluginManagerLinkDialog(m, m.linkOpen, refresh, palette.Get)
}

func (a *app) pluginManagerRow(row pluginManagerRowValue, refresh func(), palette func() pluginManagerColors) {
	background := func() style.Color {
		if row.active {
			return palette().active
		}
		return palette().row
	}
	pkg := func() *managedPlugin { return a.managedPlugins[row.key] }
	ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Radius(8),
			style.Padding(8, 10), style.Background(background)).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Text(row.name).Style(style.FontSize(14), style.FontWeight(650), style.TextColor(func() style.Color { return palette().ink }))
				ui.Text(row.detail).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
			})
			switch {
			case row.busy:
				ui.Text("处理中…").Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
			case row.active:
				ui.Text("使用中").Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
			case row.installed:
				ui.Button("启用").Label("启用 " + row.name).OnClick(func() {
					if row.external {
						a.catalogPackage = row.key
					}
					a.setPlatform(row.platform)
					refresh()
				})
			default:
				ui.PrimaryButton("安装").Label("安装 " + row.name).OnClick(func() {
					if item := pkg(); item != nil {
						a.catalogPackage = row.key
						a.changeInstalledPlugin(item, "install")
					}
					refresh()
				})
			}
			if row.external && row.installed && !row.preview {
				ui.Button("管理…").Label("管理 " + row.name).OnClick(func() {
					if a.catalogPackage == row.key {
						a.catalogPackage = ""
					} else {
						a.catalogPackage = row.key
					}
					refresh()
				})
			}
		})
		if !row.expanded {
			return
		}
		if row.installed {
			action := func(name string) func() {
				return func() {
					if item := pkg(); item != nil {
						a.changeInstalledPlugin(item, name)
					}
					refresh()
				}
			}
			ui.Row().Style(style.Gap(8), style.Padding(4, 10, 6, 10)).Children(func() {
				ui.Button("更新").Disabled(row.busy || !row.update).OnClick(action("install"))
				if row.rollback {
					ui.Button("回退").Disabled(row.busy).OnClick(action("rollback"))
				}
				ui.Button("卸载").Disabled(row.busy).OnClick(action("uninstall"))
			})
		}
		if row.message != "" {
			ui.Text(row.message).Style(style.Padding(4, 10, 6, 10), style.FontSize(12), style.TextColor(style.Palette.TextMuted))
		}
	})
}

func (a *app) pluginManagerSourceDialog(m *pluginManager, open *ui.Signal[bool], refresh func(), palette func() pluginManagerColors) {
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v {
			a.pluginSource.open = false
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Background(style.RGBA(0, 0, 0, 0.36)))
		panel.Style(style.Width(450), style.MaxWidth(style.Percent(94)), style.Padding(22), style.Gap(14), style.Radius(14),
			style.Background(func() style.Color { return palette().panel }), style.BorderWidth(1), style.BorderColor(func() style.Color { return palette().border }))
		draft := ui.NewSignal(a.pluginSource.draft)
		proxy := ui.NewSignal(a.pluginSource.useGitHubProxy)
		ui.Text("插件来源").Style(style.FontSize(19), style.FontWeight(700))
		ui.Text("额外插件目录 URL").Style(style.FontSize(12), style.FontWeight(600))
		ui.TextInput(draft).Placeholder("https://…/catalog.json").Label("额外插件目录 URL").AutoFocus()
		ui.Switch(proxy, "启用 GitHub 下载加速")
		ui.Text("通过 gh-proxy.com 获取插件的 GitHub 目录、清单和安装包。").Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted))
		ui.Text(func() string { m.revision.Get(); return a.pluginSource.message }).Style(style.FontSize(12), style.TextColor(style.Palette.Danger))
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Spacer()
			ui.Button("取消").OnClick(func() { a.pluginSource.open = false; refresh() })
			ui.PrimaryButton("保存").OnClick(func() {
				editor := &a.pluginSource
				editor.draft, editor.useGitHubProxy = draft.Peek(), proxy.Peek()
				if strings.TrimSpace(editor.draft) == "" {
					a.commitPluginSource("")
				} else if catalog, err := checkedPluginCatalog(editor.draft); err != nil {
					editor.message = err.Error()
				} else {
					a.commitPluginSource(catalog)
				}
				refresh()
			})
		})
	})
}

func (a *app) pluginManagerLinkDialog(m *pluginManager, open *ui.Signal[bool], refresh func(), palette func() pluginManagerColors) {
	ui.Watch(open.Get, func(v, prev bool) {
		if prev && !v && a.pluginLink.open {
			a.closePluginLink()
		}
	})
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.Style(style.Background(style.RGBA(0, 0, 0, 0.36)))
		panel.Style(style.Width(468), style.MaxWidth(style.Percent(94)), style.Padding(22), style.Gap(11), style.Radius(14),
			style.Background(func() style.Color { return palette().panel }), style.BorderWidth(1), style.BorderColor(func() style.Color { return palette().border }))
		ui.Text("从 GitHub 安装插件").Style(style.FontSize(19), style.FontWeight(700))
		ui.Dynamic(func() {
			m.revision.Get()
			d := a.pluginLink
			review := d.review
			if d.repo != "" {
				ui.Text(d.repo).Style(style.FontSize(13), style.TextColor(style.Palette.TextMuted))
			}
			label := ""
			switch {
			case d.loading:
				ui.Text("正在验证发布清单…").Style(style.FontSize(13))
			case d.message != "":
				ui.Text(d.message).Style(style.FontSize(13))
			case review.Source.Package != "":
				name := review.Release.Name
				if name == "" {
					name = review.Source.Package
				}
				ui.Text(name+" · v"+review.Release.Version).Style(style.FontSize(15), style.FontWeight(650))
				ui.Text("适配当前设备 · "+runtime.GOOS+"/"+runtime.GOARCH).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
				if review.Source.Catalog == platformcatalog.OfficialCatalog {
					ui.Text("肥牛音乐官方发布").Style(style.FontSize(12), style.TextColor(style.Palette.Accent))
				} else {
					fingerprint := sha256.Sum256(review.Source.TrustedKey)
					ui.Text(fmt.Sprintf("社区发布 · 签名指纹 %x", fingerprint[:8])).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
					ui.Text("确认后将下载并运行该仓库发布的原生插件。").Style(style.FontSize(13))
				}
				label = "安装"
				if item := a.managedPlugins[review.Source.Package]; item != nil && item.installed.Path != "" {
					label = "更新"
					if pluginLinkUpToDate(item, review) {
						label = "在插件管理中查看"
					}
				}
			}
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Spacer()
				ui.Button("取消").OnClick(func() { a.closePluginLink(); refresh() })
				if label != "" {
					ui.PrimaryButton(label).OnClick(func() { a.confirmPluginLink(); refresh() })
				}
			})
		})
	})
}
