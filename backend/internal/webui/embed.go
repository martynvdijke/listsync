// Package webui embeds the statically exported Nuxt frontend.
//
// The repository ships a placeholder dist/index.html so a clean checkout builds
// and tests. The container build overwrites dist/ with the real `nuxt generate`
// output before compiling the Go binary, at which point this same embed carries
// the application.
package webui

import "embed"

// FS is the embedded frontend. Paths inside it are relative to dist/.
//
//go:embed all:dist
var FS embed.FS
