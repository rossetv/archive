package app

import (
	"io/fs"

	webfiles "github.com/rossetv/archive/web"
)

// staticFS is the embedded web shell at the site root.
func staticFS() fs.FS {
	sub, err := fs.Sub(webfiles.Static, "static")
	if err != nil {
		panic(err)
	}
	return sub
}
