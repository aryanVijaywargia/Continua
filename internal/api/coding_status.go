package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
)

// codingDeletesAfterDays says after how many days an agent deletes its own history when the
// user has not changed that.
var codingDeletesAfterDays = map[agentlog.Agent]int{agentlog.ClaudeCode: 30}

// GetCodingStatus handles GET /api/coding/status.
func (s *Server) GetCodingStatus(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeJSON(w, http.StatusOK, CodingStatus{
			State: CodingStatusStateUnavailable, Agents: []CodingAgentSource{}, Settings: codingSettings(coding.DefaultSettings),
			Message: present("The coding agents section needs the SQLite store. This server stores its data in Postgres."),
		})
		return
	}
	s.writeCodingStatus(w, r)
}

// GiveCodingConsent handles POST /api/coding/consent.
func (s *Server) GiveCodingConsent(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	var body CodingConsentRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	agents := make([]agentlog.Agent, len(body.Agents))
	for i, agent := range body.Agents {
		agents[i] = agentlog.Agent(agent)
		if !slices.ContainsFunc(s.coding.Histories(), func(h agentlog.History) bool { return h.Agent() == agents[i] }) {
			writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("Continua cannot read the histories of %q.", agent))
			return
		}
	}
	if len(agents) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "agents needs at least one agent.")
		return
	}
	change, ok := codingSettingsChange(w, body.HideText, (*int)(body.KeepTextDays))
	if !ok {
		return
	}
	if err := s.coding.Consent(r.Context(), agents, change); err != nil {
		writeCodingError(w, err)
		return
	}
	s.writeCodingStatus(w, r)
}

// TakeBackCodingPermission handles DELETE /api/coding/permissions/{project}.
func (s *Server) TakeBackCodingPermission(w http.ResponseWriter, r *http.Request, project string) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	err := s.coding.ForbidProject(r.Context(), project)
	if errors.Is(err, coding.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "There is no permission for this project any more.")
		return
	}
	if err != nil {
		writeCodingError(w, err)
		return
	}
	s.writeCodingStatus(w, r)
}

// UpdateCodingSettings handles PUT /api/coding/settings.
func (s *Server) UpdateCodingSettings(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	var body CodingSettingsUpdate
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	change, ok := codingSettingsChange(w, body.HideText, (*int)(body.KeepTextDays))
	if !ok {
		return
	}
	if err := s.coding.ChangeSettings(r.Context(), change); err != nil {
		writeCodingError(w, err)
		return
	}
	s.writeCodingStatus(w, r)
}

func codingSettingsChange(w http.ResponseWriter, hideText *bool, keepTextDays *int) (coding.SettingsChange, bool) {
	if keepTextDays != nil && !slices.Contains([]int{0, 30, 90}, *keepTextDays) {
		writeError(w, http.StatusBadRequest, "invalid_request", "keep_text_days is 0, 30 or 90.")
		return coding.SettingsChange{}, false
	}
	return coding.SettingsChange{HideText: hideText, KeepTextDays: keepTextDays}, true
}

// DeleteCodingData handles DELETE /api/coding/data.
func (s *Server) DeleteCodingData(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	if s.helpers != nil {
		s.helpers.repairs.StopAll()
	}
	if err := s.coding.DeleteAll(r.Context()); err != nil {
		writeCodingError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteCodingSession handles DELETE /api/coding/sessions/{id}.
func (s *Server) DeleteCodingSession(w http.ResponseWriter, r *http.Request, id CodingSessionId) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	if err := s.coding.DeleteSession(r.Context(), id); err != nil {
		writeCodingError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetCodingHealth handles GET /api/coding/health.
func (s *Server) GetCodingHealth(w http.ResponseWriter, r *http.Request) {
	var progress coding.Progress
	if s.coding != nil {
		progress, _ = s.coding.Progress() // Not in the function below, which holds the section's lock.
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		agents, err := db.Health(r.Context())
		if err != nil {
			return nil, err
		}
		health := CodingHealth{Agents: mapAll(agents, s.codingAgentHealth), LastReadAt: present(progress.LastReadAt)}
		for i := range health.Agents {
			health.Agents[i].FilesFailed = progress.FailedOf[agentlog.Agent(health.Agents[i].Agent)]
		}
		return health, nil
	})
}

func (s *Server) writeCodingStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.codingStatus(r.Context())
	if err != nil {
		writeCodingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// codingStatus says what the section has and what the reader does. It opens no history file.
func (s *Server) codingStatus(ctx context.Context) (*CodingStatus, error) {
	status := &CodingStatus{State: CodingStatusStateConsentNeeded, Settings: codingSettings(coding.DefaultSettings)}
	var stored *coding.Overview
	err := s.coding.View(func(db *coding.DB) (err error) {
		stored, err = db.Overview(ctx)
		return err
	})
	switch failed := s.coding.Err(); {
	case failed != nil:
		status.State, status.Message = CodingStatusStateFailed, present(failed.Error())
	case errors.Is(err, coding.ErrNoConsent):
	case err != nil:
		return nil, err
	default:
		status.Settings, status.StoredBytes = codingSettings(stored.Settings), &stored.Bytes
		status.Revision = &stored.Revision
		if len(stored.Projects) > 0 {
			projects := mapAll(stored.Projects, codingRepository)
			status.Projects = &projects
		}
		progress, runs := s.coding.Progress()
		status.Import = &CodingImport{
			FilesTotal: progress.FilesTotal, FilesDone: progress.FilesDone, Sessions: stored.Sessions,
			StartedAt: present(progress.StartedAt), FinishedAt: present(progress.FinishedAt),
		}
		// Sample sessions can be there without a consent.
		if len(stored.Consents) > 0 || len(stored.Projects) > 0 || stored.Sessions > 0 {
			status.State = CodingStatusStateReady
		}
		// After a change of the settings the reader starts again, and soon knows that it has all.
		if runs && progress.FinishedAt.IsZero() && (progress.FilesDone < progress.FilesTotal || stored.Sessions == 0) {
			status.State = CodingStatusStateImporting
		}
	}
	status.Agents = make([]CodingAgentSource, 0, len(s.coding.Histories()))
	for _, history := range s.coding.Histories() {
		consented := stored != nil && slices.Contains(stored.Consents, history.Agent())
		status.Agents = append(status.Agents, codingAgentSource(history, consented))
	}
	return status, nil
}

// codingAgentSource counts the history files that Continua can list.
func codingAgentSource(history agentlog.History, consented bool) CodingAgentSource {
	source := CodingAgentSource{
		Agent: CodingAgentId(history.Agent()), Consented: consented, Folder: present(homePath(history.Folder())),
		DeletesAfterDays: present(codingDeletesAfterDays[history.Agent()]),
	}
	source.Files, source.Bytes = history.Count()
	source.Found = source.Files > 0
	return source
}

// homePath writes ~ for the home folder at the start of a path.
func homePath(path string) string {
	home, err := os.UserHomeDir()
	if rest, ok := strings.CutPrefix(path, home+string(os.PathSeparator)); ok && err == nil {
		return filepath.Join("~", rest)
	}
	return path
}

// homePaths writes ~ for the home folder in every path of a text, as homePath does in one.
func homePaths(text string) string {
	home, err := os.UserHomeDir()
	if err != nil || len(home) < 2 {
		return text
	}
	home += string(os.PathSeparator)
	var out strings.Builder
	for {
		before, after, found := strings.Cut(text, home)
		out.WriteString(before)
		if !found {
			return out.String()
		}
		// Not in the middle of a longer path, such as /backup/home/me/.
		if last, _ := utf8.DecodeLastRuneInString(before); before != "" && (unicode.IsLetter(last) || unicode.IsDigit(last) || strings.ContainsRune("._-~", last)) {
			out.WriteString(home)
		} else {
			out.WriteString("~" + string(os.PathSeparator))
		}
		text = after
	}
}

func codingSettings(settings coding.Settings) CodingSettings {
	return CodingSettings{HideText: settings.HideText, KeepTextDays: CodingSettingsKeepTextDays(settings.KeepTextDays)}
}

func (s *Server) codingAgentHealth(agent *coding.AgentHealth) CodingAgentHealth {
	return CodingAgentHealth{
		Agent: CodingAgentId(agent.Agent), FilesRead: int(agent.Files), Records: agent.Records,
		KnownRecords: agent.KnownRecords, SkippedLines: int(agent.SkippedLines),
		Unknown: mapAll(agent.Unknown, func(unknown *coding.Unknown) CodingUnknown {
			return CodingUnknown{
				Level: CodingUnknownLevel(unknown.Level), Name: unknown.Name, Count: int(unknown.Count),
				FirstVersion: present(unknown.FirstVersion),
			}
		}),
		Versions: mapAll(agent.Versions, func(use *coding.VersionUse) CodingAgentVersion {
			return CodingAgentVersion{Version: use.Version, SessionCount: int(use.Sessions), Checked: s.codingChecked(agent.Agent, use.Version)}
		}),
	}
}
