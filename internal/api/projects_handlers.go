package api

import (
	"errors"
	"net/http"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/store"
)

const visibleProjectsPageSize int32 = 500

// ListProjects returns every project in the deployment.
func (s *Server) ListProjects(w http.ResponseWriter, r *http.Request) {
	apiProjects := make([]Project, 0, visibleProjectsPageSize)
	for offset := int32(0); ; offset += visibleProjectsPageSize {
		projects, err := s.store.ListProjects(r.Context(), visibleProjectsPageSize, offset)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list projects")
			return
		}
		for i := range projects {
			apiProjects = append(apiProjects, projectToAPI(&projects[i]))
		}
		if int32(len(projects)) < visibleProjectsPageSize {
			break
		}
	}

	writeJSON(w, http.StatusOK, ProjectList{Projects: apiProjects})
}

// CreateProject creates a project with the requested name.
func (s *Server) CreateProject(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if !validateProjectName(w, name) {
		return
	}

	project, err := s.store.CreateProject(r.Context(), name)
	if err != nil {
		writeProjectMutationError(w, err, "Failed to create project")
		return
	}

	writeJSON(w, http.StatusCreated, projectToAPI(&project))
}

// UpdateProject renames an existing project.
func (s *Server) UpdateProject(w http.ResponseWriter, r *http.Request, id openapi_types.UUID) {
	var req UpdateProjectRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}

	name := strings.TrimSpace(req.Name)
	if !validateProjectName(w, name) {
		return
	}

	project, err := s.store.UpdateProject(r.Context(), id, name)
	if err != nil {
		writeProjectMutationError(w, err, "Failed to update project")
		return
	}

	writeJSON(w, http.StatusOK, projectToAPI(&project))
}

// DeleteProject removes a project and cascades its data via FK.
func (s *Server) DeleteProject(w http.ResponseWriter, r *http.Request, id openapi_types.UUID) {
	if err := s.store.DeleteProject(r.Context(), id); err != nil {
		writeProjectMutationError(w, err, "Failed to delete project")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func validateProjectName(w http.ResponseWriter, name string) bool {
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid_name", "Project name is required")
		return false
	}
	if len(name) > store.MaxProjectNameLength {
		writeError(w, http.StatusBadRequest, "invalid_name", "Project name must be 100 characters or fewer")
		return false
	}
	return true
}

func writeProjectMutationError(w http.ResponseWriter, err error, fallbackMessage string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Project not found")
	case isUniqueViolation(err):
		writeError(w, http.StatusConflict, "project_name_taken", "Another project already has this name")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", fallbackMessage)
	}
}
