// Package web embeds the templates and static files served by the app, so
// the compiled binary is self-contained and works offline.
package web

import "embed"

// FS holds the templates under web/templates and the static files under
// web/static.
//
//go:embed templates static
var FS embed.FS
