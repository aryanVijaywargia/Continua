package api

import (
	"net/http"

	"github.com/continua-ai/continua/internal/coding"
)

// ListCodingProjects handles GET /api/coding/projects.
func (s *Server) ListCodingProjects(w http.ResponseWriter, r *http.Request) {
	s.readCoding(w, func(db *coding.DB) (any, error) { return codingProjects(r, db) })
}

// AnswerCodingProject handles PUT /api/coding/projects/{project}/same.
func (s *Server) AnswerCodingProject(w http.ResponseWriter, r *http.Request, project string) {
	var body CodingSameProject
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	if body.Other == project {
		writeError(w, http.StatusBadRequest, "invalid_request", "other is another project.")
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		if err := db.AnswerSame(r.Context(), project, body.Other, body.Same); err != nil {
			return nil, err
		}
		return codingProjects(r, db)
	})
}

// SeparateCodingProject handles DELETE /api/coding/projects/{project}/same.
func (s *Server) SeparateCodingProject(w http.ResponseWriter, r *http.Request, project string) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		if err := db.Separate(r.Context(), project); err != nil {
			return nil, err
		}
		return codingProjects(r, db)
	})
}

func codingProjects(r *http.Request, db *coding.DB) (*CodingProjectList, error) {
	projects, alike, err := db.Projects(r.Context())
	if err != nil {
		return nil, err
	}
	return &CodingProjectList{
		Projects: mapAll(projects, func(p *coding.Project) CodingProject {
			return CodingProject{
				Repository: codingRepository(&p.Repository), Sessions: p.Sessions, LastActivityAt: p.LastActivity,
				Joined: mapAll(p.Joined, codingRepository),
			}
		}),
		Alike: mapAll(alike, func(a *coding.Alike) CodingAlikeProjects {
			return CodingAlikeProjects{Project: a.Project, Other: a.Into, Because: CodingAlikeProjectsBecause(a.Because)}
		}),
	}, nil
}
