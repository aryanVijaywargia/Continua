package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/helper"
	"github.com/continua-ai/continua/internal/coding/repair"
)

const (
	maxRepairSkills = 50
	maxHelperKey    = 500
)

// codingHelpers are what lets the user's own agent work for them.
type codingHelpers struct {
	claude  *helper.Claude
	key     *ai.StoredKey
	repairs *repair.Service
}

// useHelpers turns the work of agents on. Without it Continua knows no agent, and the pages offer only the text to copy.
// credentials is the file for API keys, or "" for the one beside coding.db.
func (s *Server) useHelpers(credentials string) {
	if credentials == "" {
		credentials = filepath.Join(s.coding.Folder(), "credentials.json")
	}
	key := ai.NewStoredKey(credentials, "claude_code")
	claude := helper.NewClaude(s.coding.Places(), key.Get)
	s.helpers = &codingHelpers{claude: claude, key: key, repairs: repair.New(s.coding, claude)}
}

// ListCodingHelpers handles GET /api/coding/helpers.
func (s *Server) ListCodingHelpers(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	if s.hasCoding(w) {
		s.writeHelpers(w, r)
	}
}

// hasCoding reports whether the user allowed the section, or writes that not. The programs and the keychain that a
// handler asks after it can be slow, and must not hold the file of the section.
func (s *Server) hasCoding(w http.ResponseWriter) bool {
	err := s.coding.View(func(*coding.DB) error { return nil })
	if err != nil {
		writeCodingError(w, err)
	}
	return err == nil
}

func (s *Server) writeHelpers(w http.ResponseWriter, r *http.Request) {
	list, err := s.codingHelperList(r.Context())
	if err != nil {
		writeCodingError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) codingHelperList(ctx context.Context) (list CodingHelperList, err error) {
	list.Helpers = []CodingHelper{}
	if s.helpers == nil {
		return list, nil
	}
	status, err := s.helpers.claude.Status(ctx)
	if err != nil {
		return list, err
	}
	mapped := CodingHelper{
		Agent: CodingAgentId(status.Agent), State: CodingHelperState(status.State), Pays: present(CodingHelperPays(status.Pays)),
		KeySource: present(CodingHelperKeySource(status.KeySource)),
	}
	last4, err := s.helpers.key.Last4(ctx)
	if err != nil {
		return list, err
	}
	mapped.KeyLast4 = present(last4)
	list.Helpers = append(list.Helpers, mapped)
	return list, nil
}

// SetCodingHelperKey handles PUT /api/coding/helpers/{agent}/key.
func (s *Server) SetCodingHelperKey(w http.ResponseWriter, r *http.Request, agent CodingAgentId) {
	if !s.mayUseHelpers(w, r) {
		return
	}
	var body CodingHelperKey
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	if agent != ClaudeCode || s.helpers == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Continua can give a key only to Claude Code.")
		return
	}
	if len(body.ApiKey) > maxHelperKey {
		writeError(w, http.StatusBadRequest, "invalid_request", "The key has more than 500 letters.")
		return
	}
	if !s.hasCoding(w) {
		return
	}
	if err := s.helpers.key.Set(r.Context(), body.ApiKey); err != nil {
		writeCodingError(w, err)
		return
	}
	s.helpers.claude.Forget()
	s.writeHelpers(w, r)
}

// mayUseHelpers reports whether this client may start an agent and change its files, or writes why not.
func (s *Server) mayUseHelpers(w http.ResponseWriter, r *http.Request) bool {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return false
	}
	if s.authToken == "" && !fromLoopback(r) {
		writeError(w, http.StatusForbidden, "remote_change", "Only this machine can start an agent or change its files, or a client with CONTINUA_AUTH_TOKEN.")
		return false
	}
	return true
}

// ListCodingRepairs handles GET /api/coding/repairs.
func (s *Server) ListCodingRepairs(w http.ResponseWriter, r *http.Request) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	repairs := []coding.Repair{}
	var err error
	if s.helpers == nil {
		err = s.coding.View(func(db *coding.DB) error {
			repairs, err = db.Repairs(r.Context(), time.Now())
			return err
		})
	} else {
		repairs, err = s.helpers.repairs.List(r.Context())
	}
	if err != nil {
		writeRepairError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, CodingRepairList{Repairs: mapAll(repairs, codingRepair)})
}

// StartCodingRepair handles POST /api/coding/repairs.
func (s *Server) StartCodingRepair(w http.ResponseWriter, r *http.Request) {
	if !s.mayUseHelpers(w, r) {
		return
	}
	var body CodingRepairRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	switch {
	case !answers.CanRepair(string(body.Kind)):
		writeError(w, http.StatusBadRequest, "invalid_request", "kind is gone, command_fails or no_description.")
		return
	case len(body.Skills) == 0 || len(body.Skills) > maxRepairSkills:
		writeError(w, http.StatusBadRequest, "invalid_request", "skills has 1 to 50 names.")
		return
	case s.helpers == nil:
		writeRepairError(w, helper.ErrNotReady)
		return
	}
	scope := s.setupScope()
	var targets []answers.RepairTarget
	err := s.coding.View(func(db *coding.DB) (err error) {
		if scope.Projects, err = db.SetupProjects(r.Context()); err != nil {
			return err
		}
		targets, err = answers.RepairTargets(r.Context(), db, scope, body.Skills, time.Now())
		return err
	})
	if err != nil {
		writeRepairError(w, err)
		return
	}
	started, err := s.helpers.repairs.Start(r.Context(), string(body.Kind), targets)
	if err != nil {
		writeRepairError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, codingRepair(started))
}

// GetCodingRepair handles GET /api/coding/repairs/{id}.
func (s *Server) GetCodingRepair(w http.ResponseWriter, r *http.Request, id string) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		found, err := db.Repair(r.Context(), id)
		if err != nil {
			return nil, err
		}
		return codingRepair(found), nil
	})
}

// ChangeCodingRepair handles PUT /api/coding/repairs/{id}. It works without an agent too, so that what one did can
// be undone.
func (s *Server) ChangeCodingRepair(w http.ResponseWriter, r *http.Request, id string) {
	if !s.mayUseHelpers(w, r) {
		return
	}
	var body CodingRepairChange
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	skills := valueOf(body.Skills)
	if body.Skills != nil && len(skills) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "skills needs a name, or leave it out.")
		return
	}
	ctx := r.Context()
	var change func(db *coding.DB) error
	switch body.Action {
	case Save:
		change = func(db *coding.DB) error { return db.SaveRepair(ctx, id, skills) }
	case Undo:
		change = func(db *coding.DB) error { return db.UndoRepair(ctx, id) }
	case Discard:
		change = func(db *coding.DB) error { return db.DiscardRepair(ctx, id) }
	case Stop:
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "action is save, discard, stop or undo.")
		return
	}
	var err error
	switch {
	case change != nil:
		err = s.coding.View(change)
	case s.helpers != nil:
		err = s.helpers.repairs.Stop(ctx, id)
	default:
		err = s.coding.View(func(db *coding.DB) error { return db.StopRepair(ctx, id) })
	}
	if err != nil {
		writeRepairError(w, err)
		return
	}
	s.GetCodingRepair(w, r, id)
}

func writeRepairError(w http.ResponseWriter, err error) {
	conflict := func(code, message string) { writeError(w, http.StatusConflict, code, message) }
	switch {
	case errors.Is(err, repair.ErrRunning):
		conflict("coding_repair_running", "One of these skills is in a repair already. Look at that one first.")
	case errors.Is(err, repair.ErrTooMany):
		conflict("coding_repair_running", "Three repairs are running already. Wait until one of them is done.")
	case errors.Is(err, repair.ErrNothing):
		conflict("coding_nothing_to_repair", "There is nothing to repair any more. Load the page again.")
	case errors.Is(err, answers.ErrLinked):
		conflict("coding_nothing_to_repair", "The file of this skill is a link to a place outside its project, so Continua does not change it. Copy the prompt for your agent.")
	case errors.Is(err, helper.ErrNotReady):
		conflict("coding_no_helper", "No agent on this computer is ready. Sign in to Claude Code, or give it an API key.")
	case errors.Is(err, coding.ErrRepairState):
		conflict("coding_repair_state", "This repair is not in that state any more. Load the page again.")
	case errors.Is(err, agentsetup.ErrChanged):
		conflict("coding_file_changed", "One of the files has another text now, so Continua changed nothing.")
	case errors.Is(err, agentsetup.ErrOutside), errors.Is(err, agentsetup.ErrUnknownForm):
		conflict("coding_file_changed", "One of the files is no plain file in its project any more, so Continua changed nothing.")
	case errors.Is(err, coding.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "There is no such repair.")
	default:
		writeCodingError(w, err)
	}
}

func codingRepair(r *coding.Repair) CodingRepair {
	problem := r.Problem
	if r.Quote != "" {
		problem += " It says: " + r.Quote
	}
	mapped := CodingRepair{
		Id: r.ID(), Kind: CodingRepairKind(r.Kind), Skills: slices.Clone(r.Skills), Agent: CodingAgentId(r.Agent), State: CodingRepairState(r.State),
		Says: present(r.Says), Problem: present(problem), StartedAt: r.StartedAt, EndedAt: present(r.EndedAt), DecidedAt: present(r.DecidedAt),
		Files: []CodingRepairFile{},
	}
	for i := range r.Files {
		file := &r.Files[i]
		mapped.Files = append(mapped.Files, CodingRepairFile{Skill: file.Skill, Path: homePaths(file.File), Before: file.Before, After: *file.After, Saved: file.Saved})
	}
	return mapped
}
