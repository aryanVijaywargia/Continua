package web

import (
	"io"
	"io/fs"
	"net/http"
	"strings"
)

// contentSecurityPolicy keeps a page from sending recorded data to another host: text that
// a trace or a model wrote can name an image or an address there.
const contentSecurityPolicy = "img-src 'self' data:; connect-src 'self'; form-action 'self'; base-uri 'none'; object-src 'none'"

// noConsole is the page of a binary that was built without the console, such as one from
// `go build` in a fresh checkout or `go install` of a commit that is not a release: git has
// the built console only in the commits of release tags (scripts/tag-release.sh).
const noConsole = `This build of Continua has no console. The API works.

Install a release, or run "make build" in a checkout:
https://github.com/aryanVijaywargia/Continua#install
`

// Handler returns an http.Handler that serves the embedded SPA.
func Handler() http.Handler {
	// Get the static subdirectory
	staticFS, err := fs.Sub(StaticFS, "static")
	if err != nil {
		panic(err)
	}

	_, err = fs.Stat(staticFS, "index.html")
	hasConsole := err == nil

	fileServer := http.FileServer(http.FS(staticFS))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path

		// The SPA only answers page reads. The API router answers every path under
		// /api/ and /v1/, its unknown ones included, so none reaches this handler.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
			return
		}

		// Try to serve the file directly
		if path != "/" && !strings.HasPrefix(path, "/assets/") {
			// For SPA routing, serve index.html for non-asset paths
			r.URL.Path = "/"
		}

		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		if !hasConsole {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, noConsole)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}
