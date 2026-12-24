package api

import (
	"errors"
	"log/slog"
	"net/http"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

const (
	defaultCodingSessions   = 50
	defaultCodingPerProject = 3
	maxCodingPerProject     = 10
	maxCodingSessions       = 200
	defaultCodingSteps      = 200
	maxCodingSteps          = 500
	defaultCodingMatches    = 100
	maxCodingMatches        = 200
	maxCodingSearch         = 200
	maxFailingCommands      = 20
)

// readCoding answers with what read returns. No page waits for a search that is only needed because an
// agent did something new, except for a finding that only a new search knows: an agent can have given
// the user the link to it.
func (s *Server) readCoding(w http.ResponseWriter, read func(*coding.DB) (any, error)) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	var answer any
	err := s.coding.View(func(db *coding.DB) (err error) {
		if answer, err = read(db.Quick()); errors.Is(err, coding.ErrNotFound) && db.IsOutdated() {
			answer, err = read(db)
		}
		return err
	})
	if err != nil {
		writeCodingError(w, err)
		return
	}
	if answer == nil {
		w.WriteHeader(http.StatusNoContent)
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
		writeError(w, http.StatusNotFound, "not_found", "Continua has no such session, step, request, finding or claim.")
	case errors.Is(err, coding.ErrTextMissing):
		writeError(w, http.StatusConflict, "coding_text_missing", "Continua has no text of these sessions any more.")
	case errors.Is(err, coding.ErrInUse):
		writeError(w, http.StatusConflict, "coding_file_in_use", "Another program has the sessions open, such as the check-up of a coding agent. Try again in a minute.")
	case errors.Is(err, skilltest.ErrBusy):
		writeError(w, http.StatusConflict, "coding_file_in_use", "A test is running. Stop it, or wait until it is done.")
	case errors.Is(err, agentsetup.ErrCantShare):
		writeError(w, http.StatusConflict, "coding_cant_share", "Continua does not change the files of this project.")
	case errors.Is(err, answers.ErrTooManySlots):
		writeError(w, http.StatusBadRequest, "invalid_request", "The period is too long for this step. Take a longer step or a later from.")
	default:
		slog.Error("coding_request_failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the sessions of your coding agents")
	}
}

// ListCodingSessions handles GET /api/coding/sessions.
//
//nolint:gocritic // hugeParam: ServerInterface takes the parameters by value.
func (s *Server) ListCodingSessions(w http.ResponseWriter, r *http.Request, params ListCodingSessionsParams) {
	if utf8.RuneCountInString(valueOf(params.Q)) > maxCodingSearch {
		writeError(w, http.StatusBadRequest, "invalid_request", "q has at most 200 characters.")
		return
	}
	kind := agentlog.ExtensionKind(valueOf(params.ExtensionKind))
	isKind := kind == agentlog.Skill || kind == agentlog.MCPServer
	if isKind != (valueOf(params.Extension) != "") || kind != "" && !isKind {
		writeError(w, http.StatusBadRequest, "invalid_request", "extension needs extension_kind, which is skill or mcp_server.")
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		page, err := db.Sessions(r.Context(), &coding.SessionQuery{
			Filter: codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To),
			Fact:   coding.FactKind(valueOf(params.Fact)), Problem: valueOf(params.Problem), Model: valueOf(params.Model), Text: valueOf(params.Q),
			ExtensionKind: kind, Extension: valueOf(params.Extension),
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
		list.Facets.Problems = page.Problems
		return list, nil
	})
}

// ListLatestCodingSessions handles GET /api/coding/sessions/latest.
func (s *Server) ListLatestCodingSessions(w http.ResponseWriter, r *http.Request, params ListLatestCodingSessionsParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		projects, err := db.Latest(r.Context(), &filter, int(normalizeLimit(params.PerProject, defaultCodingPerProject, maxCodingPerProject)))
		if err != nil {
			return nil, err
		}
		return CodingLatestSessions{Projects: mapAll(projects, func(project *coding.ProjectSessions) CodingProjectSessions {
			return CodingProjectSessions{
				Repository: codingRepository(&project.Repository), Total: project.Total, Sessions: mapAll(project.Sessions, s.codingSession),
			}
		})}, nil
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

// ListCodingMatches handles GET /api/coding/sessions/{id}/matches.
func (s *Server) ListCodingMatches(w http.ResponseWriter, r *http.Request, id CodingSessionId, params ListCodingMatchesParams) {
	if length := utf8.RuneCountInString(params.Q); length == 0 || length > maxCodingSearch {
		writeError(w, http.StatusBadRequest, "invalid_request", "q needs a text of 1 to 200 characters.")
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		matches, total, err := db.Matches(r.Context(), id, params.Q,
			int(normalizeLimit(params.Limit, defaultCodingMatches, maxCodingMatches)))
		if err != nil {
			return nil, err
		}
		return CodingMatchList{Matches: mapAll(matches, codingMatch), Total: total}, nil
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
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		extensions, sessions, err := db.Extensions(r.Context(), &filter)
		if err != nil {
			return nil, err
		}
		// A server of another project than the chosen ones is still no server of a provider.
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		mapped, originOf := mapAll(extensions, codingExtension), answers.ServerOrigins(scope)
		for i := range extensions {
			if extensions[i].Kind == agentlog.MCPServer {
				mapped[i].Origin = present(CodingExtensionOrigin(originOf(extensions[i].Name)))
			}
		}
		return CodingExtensionList{Extensions: mapped, SessionCount: sessions}, nil
	})
}

// ListCodingTools handles GET /api/coding/tools.
func (s *Server) ListCodingTools(w http.ResponseWriter, r *http.Request, params ListCodingToolsParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		tools, commands, err := db.Tools(r.Context(), &filter, maxFailingCommands)
		return CodingToolList{BuiltIn: mapAll(tools, codingTool), Commands: mapAll(commands, codingFailingCommand)}, err
	})
}
