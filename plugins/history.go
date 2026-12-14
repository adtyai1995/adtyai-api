package plugins

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"io/fs"
	"sync"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// Rebuild with python3 plugins/archive_factory.py from a checkout with history.
//
//go:embed factory-history.zip
var factoryHistory []byte

// Compiled archives stay separate from routing and the override cache. A
// later database override must still be checked even on a warm archive hit.
var archivedFactories = sync.OnceValue(func() map[string]func() (*jsplugin.LoadedPlugin, error) {
	archive, err := zip.NewReader(bytes.NewReader(factoryHistory), int64(len(factoryHistory)))
	if err != nil {
		panic(err)
	}
	loaders := make(map[string]func() (*jsplugin.LoadedPlugin, error), len(archive.File))
	for _, entry := range archive.File {
		loaders[entry.Name] = sync.OnceValues(func() (*jsplugin.LoadedPlugin, error) {
			source, err := fs.ReadFile(archive, entry.Name)
			if err != nil {
				return nil, err
			}
			return jsplugin.CompilePlugin(string(source), jsplugin.Options{AllowRuntimeReuse: true})
		})
	}
	return loaders
})

// ArchivedFactory resolves only an exact historical pin, never a new request.
func ArchivedFactory(key, version string) (*jsplugin.LoadedPlugin, bool) {
	load := archivedFactories()[key+"@"+version+".js"]
	if load == nil {
		return nil, false
	}
	plugin, err := load()
	if err != nil || plugin.Meta.Key != key || plugin.Meta.Version != version {
		return nil, false
	}
	return plugin, true
}

// FactorySource identifies bundled code by source, including a byte-identical
// upload. A custom driver with the same key/version keeps its own contract.
func FactorySource(p *jsplugin.LoadedPlugin) (key string, archived bool) {
	if p == nil {
		return "", false
	}
	if old, ok := ArchivedFactory(p.Meta.Key, p.Meta.Version); ok && p.SameSource(old) {
		return p.Meta.Key, true
	}
	if current, ok := jsplugin.DefaultRegistry.FactoryPlugin(p.Meta.Key); ok && p.SameSource(current) {
		return p.Meta.Key, false
	}
	return "", false
}
