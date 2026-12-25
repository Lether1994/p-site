// Package web embeds the site's static assets (public pages + admin UI).
//
// In production the HTTP server serves files from this embedded FS.
// During local development SITE_WEB_DIR can point at ./web on disk instead.
package web

import "embed"

// FS embeds this directory so cmd/site can serve the built-in pages.
//
//go:embed all:*
var FS embed.FS
