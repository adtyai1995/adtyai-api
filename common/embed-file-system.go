package common

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"strings"
)

// ServeFileSystem extends http.FileSystem with existence checks used by
// frontend static asset serving and web rate limiting.
type ServeFileSystem interface {
	http.FileSystem
	Exists(prefix string, path string) bool
}

type embedFileSystem struct {
	http.FileSystem
}

func (e *embedFileSystem) Exists(_ string, path string) bool {
	f, err := e.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func (e *embedFileSystem) Open(name string) (http.File, error) {
	switch strings.TrimPrefix(name, "/") {
	case "", "adty-home.json", "adty-site-home.json", "adty-home-styles.json":
		// Keep "/" routed through NoRoute (for SSR head/analytics/branding) and never
		// expose server-internal prerender build artifacts over HTTP on any host (R8-P2-01).
		return nil, os.ErrNotExist
	}
	return e.FileSystem.Open(name)
}

func EmbedFolder(fsEmbed embed.FS, targetPath string) ServeFileSystem {
	efs, err := fs.Sub(fsEmbed, targetPath)
	if err != nil {
		panic(err)
	}
	return &embedFileSystem{
		FileSystem: http.FS(efs),
	}
}
