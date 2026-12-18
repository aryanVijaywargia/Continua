package middleware

import (
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// HostOriginGuard keeps web pages in the user's browser away from the server.
// A DNS rebinding page reaches the loopback server under its own host name and
// reads the answers as same-origin, and any page can send a cross-site write.
// The guard answers:
//
//   - 403 when the Host header names a host other than localhost, a loopback
//     address, or one of allowedHosts (any port);
//   - 403 when an Origin header names such a host. A request without Origin,
//     as curl, the SDKs and OTLP exporters send, passes;
//   - 415 when a POST, PUT, PATCH or DELETE to /api/ or /v1/ declares a
//     Content-Type other than application/json, or sends a body without one.
//     A cross-site page can send a text, form or multipart body without a
//     preflight, but not a JSON one, and the server answers no preflight: it
//     sends no CORS headers. Trace ingest is exempt (anyMediaPaths).
//
// GET and HEAD /api/health are exempt, so that probes which address the
// server by IP keep working. The guard is independent of auth and must run ahead of it:
// on a loopback bind no request needs a credential.
func HostOriginGuard(allowedHosts []string) func(http.Handler) http.Handler {
	allowed := map[string]bool{"localhost": true}
	for _, entry := range allowedHosts {
		// A wildcard bind address (HOST=0.0.0.0 or ::) names no host that a
		// client can address, and an empty entry would admit an empty Host.
		host := hostName(entry)
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			continue
		}
		allowed[host] = true
	}
	isAllowed := func(hostport string) bool {
		host := hostName(hostport)
		return allowed[host] || isLoopbackIP(host)
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isHealthProbe(r) {
				next.ServeHTTP(w, r)
				return
			}
			if !isAllowed(r.Host) {
				writeError(w, http.StatusForbidden, "host_not_allowed", "Host is not served by this server")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				// An opaque origin such as "null" parses to an empty host.
				u, err := url.Parse(origin)
				if err != nil || !isAllowed(u.Host) {
					writeError(w, http.StatusForbidden, "origin_not_allowed", "Cross-origin requests are not allowed")
					return
				}
			}
			if isJSONWrite(r) && !declaresJSONBody(r) {
				writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Request body must be application/json")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// hostName returns the lower-case host of a host[:port] value, without the
// brackets of an IPv6 literal. A value without a port is taken whole.
func hostName(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

func isLoopbackIP(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// anyMediaPaths are the writes that take other content types: OTLP exporters send
// protobuf, and /v1/ingest never required a Content-Type. They only add trace data. Every
// other path under /v1/ belongs to an engine, whose writes decide what runs: undo starts
// the upstream_argv of an executor (#460).
var anyMediaPaths = map[string]bool{"/v1/ingest": true, "/v1/traces": true, "/v1/metrics": true, "/v1/logs": true}

func isJSONWrite(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		// /mcp/ is the MCP front of engine v2 (#585): a page could open a run there.
		return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/mcp/") ||
			strings.HasPrefix(r.URL.Path, "/v1/") && !anyMediaPaths[r.URL.Path]
	default:
		return false
	}
}

// declaresJSONBody accepts a request without Content-Type only when it has no
// body: the Python SDK sends engine controls such as cancel that way.
func declaresJSONBody(r *http.Request) bool {
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		return r.ContentLength == 0
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && mediaType == "application/json"
}
