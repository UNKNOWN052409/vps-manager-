package traceui

import (
	_ "embed"
	"net/http"
)

// BrowserClientJavaScript is shared by the fleet and trace pages.
//
//go:embed static/api-client.js
var BrowserClientJavaScript string

// BrowserClientHandler serves code only. Tokens are supplied explicitly by the
// user and held in page memory; this handler never reads or emits credentials.
func BrowserClientHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(BrowserClientJavaScript))
	})
}
