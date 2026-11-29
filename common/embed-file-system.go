package common

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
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
	if name == "/" {
		// This will make sure the index page goes to NoRouter handler,
		// which will use the replaced index bytes with analytic codes.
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
