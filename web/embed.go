package web

import (
	"embed"
	"io/fs"
)

//go:embed dist
var bundle embed.FS

// Assets serves the Vite build at the web root.
var Assets fs.FS = frontend()

func frontend() fs.FS {
	root, err := fs.Sub(bundle, "dist")
	if err != nil {
		panic(err)
	}
	return root
}
