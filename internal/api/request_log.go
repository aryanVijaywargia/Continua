package api

import (
	"io"
	"log"
	"net/http"
	"path"
	"runtime"
	"strings"

	chimiddleware "github.com/go-chi/chi/v5/middleware"
)

// logRequests writes a line for each request.
func logRequests(to io.Writer) func(http.Handler) http.Handler {
	return chimiddleware.RequestLogger(requestLog{&chimiddleware.DefaultLogFormatter{
		Logger: log.New(to, "", log.LstdFlags), NoColor: runtime.GOOS == "windows",
	}})
}

type requestLog struct{ lines chimiddleware.LogFormatter }

// NewLogEntry leaves out the query of the coding agents section: it can have the private text
// that the user searches for.
func (l requestLog) NewLogEntry(r *http.Request) chimiddleware.LogEntry {
	if strings.HasPrefix(path.Clean(r.URL.Path)+"/", codingPathPrefix) {
		shown := *r
		shown.RequestURI, _, _ = strings.Cut(r.RequestURI, "?")
		r = &shown
	}
	return l.lines.NewLogEntry(r)
}
