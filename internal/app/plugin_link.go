package app

import (
	"context"
	"errors"

	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"waygu-music/internal/platformcatalog"
	"waygu-music/internal/pluginregistry"
)

type pluginLinkInstaller struct {
	open, loading bool
	repo, message string
	cancel        context.CancelFunc
	request       context.Context
	review        pluginregistry.GitHubReview
}

var errNotPluginLink = errors.New("not a plugin install link")
var errInvalidPluginLink = errors.New("invalid plugin install link")

func pluginLinkRepository(raw, scheme string) (string, error) {
	prefix := scheme + "://install-plugin"
	if len(raw) < len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) ||
		len(raw) > len(prefix) && !strings.ContainsRune("/?#", rune(raw[len(prefix)])) {
		return "", errNotPluginLink
	}
	if len(raw) > 512 {
		return "", errInvalidPluginLink
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != scheme || !strings.EqualFold(u.Host, "install-plugin") ||
		u.User != nil || u.Fragment != "" {
		return "", errInvalidPluginLink
	}
	// Windows can add a root slash when handing the browser's URI to the app.
	if path := u.EscapedPath(); path != "" && path != "/" {
		return "", errInvalidPluginLink
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query) != 1 || len(query["repo"]) != 1 {
		return "", errInvalidPluginLink
	}
	return pluginregistry.GitHubRepository(query.Get("repo"))
}

func (a *app) openPluginLink(raw, scheme string) {
	repo, err := pluginLinkRepository(raw, scheme)
	if err == errNotPluginLink || a.quitting {
		return
	}
	message := ""
	if err != nil {
		message = "无法识别此插件安装链接。请从官网插件目录重新打开，或检查仓库地址。"
	}
	if a.win == nil {
		if repo != "" || a.pluginLink.repo == "" {
			a.pluginLink.repo, a.pluginLink.message = repo, message
		}
		return
	}
	if a.pluginLink.open && a.pluginLink.repo == repo {
		a.openPluginManager()
		return
	}
	a.reviewPluginLink(repo, message)
}

func (a *app) closePluginLink() {
	if a.pluginLink.cancel != nil {
		a.pluginLink.cancel()
	}
	a.pluginLink = pluginLinkInstaller{}
}

func (a *app) reviewPluginLink(repo, message string) {
	if a.platformID == "" {
		a.cancelLocalRequest()
	}
	a.openPluginManager()
	mygo.App.Focus()
	a.closePluginLink()
	a.pluginSource = pluginSourceEditor{}
	a.pluginLink = pluginLinkInstaller{open: true, repo: repo, message: message}
	if message != "" {
		a.redraw()
		return
	}
	if repo == platformcatalog.BundledRepository {
		a.pluginLink.message = "飞牛音乐已随宿主提供，可在插件管理中启用。"
		a.redraw()
		return
	}
	if a.pluginRegistry == nil {
		a.pluginLink.message = "插件目录暂不可用。"
		a.redraw()
		return
	}
	ctx, cancel := context.WithTimeout(a.pluginContext, 25*time.Second)
	a.pluginLink.cancel, a.pluginLink.request, a.pluginLink.loading = cancel, ctx, true
	useProxy := !a.settings.DisablePluginGitHubProxy
	a.redraw()
	a.pluginWorkers.Go(func() {
		review, err := a.pluginRegistry.ReviewGitHub(ctx, repo, useProxy)
		if err == nil {
			_, err = review.CurrentArtifact()
		}
		mygo.RunOnMain(func() {
			if a.quitting || a.pluginLink.request != ctx {
				return
			}
			a.pluginLink.loading = false
			if err == nil {
				err = a.checkPluginLinkSource(review.Source)
			}
			if err != nil {
				a.pluginLink.message = "无法安装此插件：" + err.Error()
			} else {
				a.pluginLink.review = review
			}
			a.redraw()
		})
		cancel()
	})
}

func (a *app) checkPluginLinkSource(source pluginregistry.Source) error {
	if a.builtinPlugin(source.Package) {
		return errors.New("插件 ID 已被内置插件使用")
	}
	if pkg := a.managedPlugins[source.Package]; pkg != nil {
		if pkg.busy {
			return errors.New("此插件正在处理，请稍后再试")
		}
		if pkg.installed.Path != "" && pkg.installed.Source != source.Catalog {
			return errors.New("此插件 ID 已由另一发布来源安装")
		}
		if pkg.source == platformcatalog.OfficialCatalog && pkg.source != source.Catalog {
			return errors.New("此插件 ID 已由官方插件目录使用")
		}
	}
	return nil
}

func (a *app) confirmPluginLink() {
	review := a.pluginLink.review
	if review.Source.Package == "" || a.pluginLink.loading {
		return
	}
	if err := a.checkPluginLinkSource(review.Source); err != nil {
		a.pluginLink.message = err.Error()
		return
	}
	id := review.Source.Package
	pkg := a.managedPlugins[id]
	if pkg == nil {
		pkg = &managedPlugin{id: id}
		a.managedPlugins[id] = pkg
	}
	a.catalogPackage = id
	a.closePluginLink()
	if pluginLinkUpToDate(pkg, review) {
		a.redraw()
		return
	}
	pkg.name, pkg.source = review.Release.Name, review.Source.Catalog
	a.changePlugin(pkg, "install", &review.Source)
}

func pluginLinkUpToDate(pkg *managedPlugin, review pluginregistry.GitHubReview) bool {
	if pkg.installed.Path == "" || pkg.installed.Version.Version != review.Release.Version {
		return false
	}
	artifact, err := review.CurrentArtifact()
	return err == nil && strings.EqualFold(artifact.SHA256, pkg.installed.Archive)
}
