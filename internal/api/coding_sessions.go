package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/continua-ai/continua/internal/coding"
)

const (
	defaultCodingSessions = 50
	maxCodingSessions     = 200
	defaultCodingSteps    = 200
	maxCodingSteps        = 500
)

// readCoding answers with what read returns.
func (s *Server) readCoding(w http.ResponseWriter, read func(*coding.DB) (any, error)) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	var answer any
	err := s.coding.View(func(db *coding.DB) (err error) {
		answer, err = read(db)
		return err
	})
	if err != nil {
		writeCodingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func writeCodingUnavailable(w http.ResponseWriter) {
	writeError(w, http.StatusNotImplemented, "coding_unavailable",
		"The coding agents section needs the SQLite store. This server stores its data in Postgres.")
}

func writeCodingError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, coding.ErrNoConsent):
		writeError(w, http.StatusConflict, "coding_consent_needed",
			"Continua may not read the session histories of your coding agents yet.")
	case errors.Is(err, coding.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Continua has no such session, step, request or finding.")
	case errors.Is(err, coding.ErrTextMissing):
		writeError(w, http.StatusConflict, "coding_text_missing", "Continua has no text of these sessions any more.")
	default:
		slog.Error("coding_request_failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the sessions of your coding agents")
	}
}

// ListCodingSessions handles GET /api/coding/sessions.
//
//nolint:gocritic // hugeParam: ServerInterface takes the parameters by value.
func (s *Server) ListCodingSessions(w http.ResponseWriter, r *http.Request, params ListCodingSessionsParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		page, err := db.Sessions(r.Context(), &coding.SessionQuery{
			Filter: codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To),
			Fact:   coding.FactKind(valueOf(params.Fact)), Problem: valueOf(params.Problem), Text: valueOf(params.Q),
			Sort:   coding.Sort(valueOf(params.Sort)),
			Limit:  int(normalizeLimit(params.Limit, defaultCodingSessions, maxCodingSessions)),
			Offset: max(0, valueOf(params.Offset)),
		})
		if err != nil {
			return nil, err
		}
		list := CodingSessionList{Sessions: mapAll(page.Sessions, s.codingSession), Total: page.Total}
		list.Facets.Agents = mapAll(page.Agents, codingFacet)
		list.Facets.Repositories = mapAll(page.Repositories, codingFacet)
		list.Facets.Machines = mapAll(page.Machines, codingFacet)
		list.Facets.Facts = mapAll(page.Facts, codingFacet)
		return list, nil
	})
}

// GetCodingSession handles GET /api/coding/sessions/{id}.
func (s *Server) GetCodingSession(w http.ResponseWriter, r *http.Request, id CodingSessionId) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		detail, err := db.Session(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return CodingSessionDetail{
			Session: s.codingSession(&detail.Session), Requests: mapAll(detail.Requests, codingRequest),
			Subagents: mapAll(detail.Subagents, codingSubagent),
			Problems:  mapAll(detail.Problems, codingProblem), ProblemTotal: detail.ProblemTotal,
		}, nil
	})
}

// ListCodingSteps handles GET /api/coding/sessions/{id}/steps.
func (s *Server) ListCodingSteps(w http.ResponseWriter, r *http.Request, id CodingSessionId, params ListCodingStepsParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		page, err := db.Steps(r.Context(), &coding.StepQuery{
			SessionID: id, SubagentID: valueOf(params.SubagentId), RequestID: valueOf(params.RequestId),
			Problem: coding.Problem(valueOf(params.Only)), After: valueOf(params.After),
			Limit: int(normalizeLimit(params.Limit, defaultCodingSteps, maxCodingSteps)),
		})
		if err != nil {
			return nil, err
		}
		list := CodingStepList{Steps: mapAll(page.Steps, codingStep), Total: int(page.Total)}
		if page.More {
			list.NextAfter = &list.Steps[len(list.Steps)-1].Seq
		}
		return list, nil
	})
}

// GetCodingStepText handles GET /api/coding/steps/{id}/text.
func (s *Server) GetCodingStepText(w http.ResponseWriter, r *http.Request, id string) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		input, output, err := db.StepText(r.Context(), id)
		return CodingStepText{Input: codingText(&input), Output: codingText(&output)}, err
	})
}

// GetCodingRequestText handles GET /api/coding/requests/{id}/text.
func (s *Server) GetCodingRequestText(w http.ResponseWriter, r *http.Request, id string) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		text, err := db.RequestText(r.Context(), id)
		return codingText(&text), err
	})
}

// ListCodingExtensions handles GET /api/coding/extensions.
func (s *Server) ListCodingExtensions(w http.ResponseWriter, r *http.Request, params ListCodingExtensionsParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		extensions, sessions, err := db.Extensions(r.Context(), &filter)
		return CodingExtensionList{Extensions: mapAll(extensions, codingExtension), SessionCount: sessions}, err
	})
}
