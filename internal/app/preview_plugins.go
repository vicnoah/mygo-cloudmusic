package app

import (
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strings"

	"waygu-music/internal/pluginregistry"
)

// Reuse the preview profile created by the Beta 6 builds.
const localTestName = "Wagyu Music MyGo Native Beta 6"

// Filled by the local package build from the four compiled plugin binaries.
var previewPluginHashes string

func localTestBuild() bool { return previewPluginHashes != "" }

func (a *app) loadPreviewPlugins() {
	exe, err := os.Executable()
	if err != nil {
		log.Printf("beta preview: plugin directory: %v", err)
		return
	}
	dir := filepath.Join(filepath.Dir(exe), "plugins")
	for _, plugin := range []struct {
		id, name  string
		platforms []string
	}{
		{"netease", "网易云音乐", []string{"netease"}},
		{"qqmusic", "QQ 音乐", []string{"qqmusic"}},
		{"songloft", "Songloft", []string{"songloft"}},
		{"subsonic", "Navidrome / Subsonic", []string{"navidrome", "subsonic", "jellyfin", "gonic"}},
	} {
		if existing := a.managedPlugins[plugin.id]; existing != nil {
			continue
		}
		filename := plugin.id + "-plugin.exe"
		path := filepath.Join(dir, filename)
		var sum [32]byte
		for _, line := range strings.Split(previewPluginHashes, ",") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 && parts[1] == filename {
				raw, err := hex.DecodeString(parts[0])
				if err == nil && len(raw) == len(sum) {
					copy(sum[:], raw)
				}
				break
			}
		}
		if _, err := os.Stat(path); err != nil || sum == ([32]byte{}) {
			log.Printf("beta preview: missing %s or its packaged checksum", filename)
			continue
		}
		pkg := &managedPlugin{id: plugin.id, name: plugin.name, preview: true}
		a.managedPlugins[plugin.id] = pkg
		a.setInstalled(pkg, pluginregistry.Installed{Program: pluginregistry.Program{
			Path: path, Version: pluginregistry.Version{Version: "MyGo beta.8 本地版", Name: plugin.name, SHA256: sum, Platforms: plugin.platforms},
		}})
	}
}
