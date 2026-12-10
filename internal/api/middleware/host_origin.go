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
//   - 415 when a POST, PUT, PATCH or DELETE to /api/ or /v1/engine/ declares a
//     Content-Type other than application/json, or sends a body without one.
//     A cross-site page can send a text, form or multipart body without a
//     preflight, but not a JSON one, and the server answers no preflight: it
//     sends no CORS headers.
//
// GET /api/health is exempt, so that probes which address the server by IP
// keep working. The guard is independent of auth and must run ahead of it,
// because auth trusts any request from a loopback peer.
func HostOriginGuard(allowedHosts []string) func(http.Handler) http.Handler {
	allowed := map[string]bool{"localhost": true}
	for _, host := range allowedHosts {
		allowed[hostName(host)] = true
	}
	isAllowed := func(hostport string) bool {
		host := hostName(hostport)
		ip := net.ParseIP(host)
		return allowed[host] || (ip != nil && ip.IsLoopback())
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/health" {
				next.ServeHTTP(w, r)
				return
			}
			if !isAllowed(r.Host) {
				writeAuthError(w, http.StatusForbidden, "host_not_allowed", "Host is not served by this server")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" {
				// An opaque origin such as "null" parses to an empty host.
				u, err := url.Parse(origin)
				if err != nil || !isAllowed(u.Host) {
					writeAuthError(w, http.StatusForbidden, "origin_not_allowed", "Cross-origin requests are not allowed")
					return
				}
			}
			if isJSONWrite(r) && !declaresJSONBody(r) {
				writeAuthError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Request body must be application/json")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// hostName returns the lower-case host of a host[:port] value, without the
// brackets of an IPv6 literal.
func hostName(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	return strings.ToLower(strings.Trim(host, "[]"))
}

func isJSONWrite(r *http.Request) bool {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/engine/")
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
