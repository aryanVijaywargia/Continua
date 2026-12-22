package api

import (
	"net/http"
	"strings"
)

// codingPathPrefix is the start of every route of the coding agents section.
const codingPathPrefix = "/api/coding/"

// skipForCoding runs mw for every route but those of the coding agents section. That
// section has a file of its own and belongs to no project, so its routes must not reach
// the project resolver, which rejects an unknown project_id and creates a project for a
// new X-Continua-Project name.
func skipForCoding(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, codingPathPrefix) {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}

// writeCodingNotImplemented answers for the operation, so a client and a test can see
// which handler the route reached. Each handler below gets its real answer when the
// store of the coding agents section exists.
func writeCodingNotImplemented(w http.ResponseWriter, operationID string) {
	writeError(w, http.StatusNotImplemented, errNotImplemented,
		"The coding agents section does not implement "+operationID+" yet.")
}

func (*Server) GetCodingStatus(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "getCodingStatus")
}

func (*Server) GiveCodingConsent(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "giveCodingConsent")
}

func (*Server) UpdateCodingSettings(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "updateCodingSettings")
}

func (*Server) DeleteCodingData(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "deleteCodingData")
}

func (*Server) ListCodingSessions(w http.ResponseWriter, _ *http.Request, _ ListCodingSessionsParams) {
	writeCodingNotImplemented(w, "listCodingSessions")
}

func (*Server) GetCodingSession(w http.ResponseWriter, _ *http.Request, _ CodingSessionId) {
	writeCodingNotImplemented(w, "getCodingSession")
}

func (*Server) DeleteCodingSession(w http.ResponseWriter, _ *http.Request, _ CodingSessionId) {
	writeCodingNotImplemented(w, "deleteCodingSession")
}

func (*Server) ListCodingSteps(w http.ResponseWriter, _ *http.Request, _ CodingSessionId, _ ListCodingStepsParams) {
	writeCodingNotImplemented(w, "listCodingSteps")
}

func (*Server) GetCodingStepText(w http.ResponseWriter, _ *http.Request, _ string) {
	writeCodingNotImplemented(w, "getCodingStepText")
}

func (*Server) GetCodingRequestText(w http.ResponseWriter, _ *http.Request, _ string) {
	writeCodingNotImplemented(w, "getCodingRequestText")
}

func (*Server) ListCodingFindings(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "listCodingFindings")
}

func (*Server) GetCodingFinding(w http.ResponseWriter, _ *http.Request, _ CodingFindingId, _ GetCodingFindingParams) {
	writeCodingNotImplemented(w, "getCodingFinding")
}

func (*Server) DecideCodingFinding(w http.ResponseWriter, _ *http.Request, _ CodingFindingId) {
	writeCodingNotImplemented(w, "decideCodingFinding")
}

func (*Server) ReviewCodingFinding(w http.ResponseWriter, _ *http.Request, _ CodingFindingId) {
	writeCodingNotImplemented(w, "reviewCodingFinding")
}

func (*Server) GetCodingDraft(w http.ResponseWriter, _ *http.Request, _ CodingFindingId, _ CodingDraftKind) {
	writeCodingNotImplemented(w, "getCodingDraft")
}

func (*Server) ListCodingExtensions(w http.ResponseWriter, _ *http.Request, _ ListCodingExtensionsParams) {
	writeCodingNotImplemented(w, "listCodingExtensions")
}

func (*Server) GetCodingHealth(w http.ResponseWriter, _ *http.Request) {
	writeCodingNotImplemented(w, "getCodingHealth")
}
