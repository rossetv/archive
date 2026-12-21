// Package web embeds the front end.
package web

import "embed"

// Static is the front end's files, under static/.
//
//go:embed static
var Static embed.FS
