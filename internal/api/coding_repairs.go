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
	if status.State == helper.Ready {
		mapped.Model, mapped.Address, mapped.MaxUsd = present(status.Model), present(status.Address), present(status.Limit())
	}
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
	skills, isLine, isNew := valueOf(body.Skills), string(body.Kind) == answers.KindLine, string(body.Kind) == coding.KindNewSkill
	ofClaim, ofProject := isLine || isNew, string(body.Kind) == coding.KindCompareRules
	switch {
	case ofProject && valueOf(body.Project) == "":
		writeError(w, http.StatusBadRequest, "invalid_request", "project has the id of the project whose rules the agent compares.")
		return
	case !ofProject && !ofClaim && !answers.CanRepair(string(body.Kind)):
		writeError(w, http.StatusBadRequest, "invalid_request", "kind is gone, command_fails, no_description, line, new_skill or compare_rules.")
		return
	case ofClaim && valueOf(body.Claim) == "":
		writeError(w, http.StatusBadRequest, "invalid_request", "claim has the id of the claim that asks for it.")
		return
	case !ofProject && !ofClaim && (len(skills) == 0 || len(skills) > maxRepairSkills):
		writeError(w, http.StatusBadRequest, "invalid_request", "skills has 1 to 50 names.")
		return
	case s.helpers == nil:
		writeRepairError(w, helper.ErrNotReady)
		return
	}
	start := s.startRepair
	switch {
	case isLine:
		start = s.startLine
	case isNew:
		start = s.startSkill
	case ofProject:
		start = s.startCompare
	}
	started, err := start(r, &body)
	if err != nil {
		writeRepairError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, codingRepair(started))
}

func (s *Server) startRepair(r *http.Request, body *CodingRepairRequest) (*coding.Repair, error) {
	targets, linked, err := s.repairTargets(r, valueOf(body.Skills))
	if err == nil && len(targets) == 0 && len(linked) > 0 {
		err = answers.ErrLinked
	}
	if err != nil {
		return nil, err
	}
	return s.helpers.repairs.Start(r.Context(), string(body.Kind), targets)
}

func (s *Server) startLine(r *http.Request, body *CodingRepairRequest) (*coding.Repair, error) {
	target, err := targetOf(s, r, *body.Claim, answers.LineTargetOf)
	if err != nil {
		return nil, err
	}
	return s.helpers.repairs.StartLine(r.Context(), target)
}

func (s *Server) startSkill(r *http.Request, body *CodingRepairRequest) (*coding.Repair, error) {
	target, err := targetOf(s, r, *body.Claim, answers.SkillTargetOf)
	if err != nil {
		return nil, err
	}
	return s.helpers.repairs.StartSkill(r.Context(), target)
}

func (s *Server) startCompare(r *http.Request, body *CodingRepairRequest) (*coding.Repair, error) {
	target, err := targetOf(s, r, *body.Project, func(ctx context.Context, db *coding.DB, scope *answers.SetupScope, project string) (*answers.RulesTarget, error) {
		setup, err := answers.SharedSetupOf(ctx, db, scope, project)
		if err != nil {
			return nil, err
		}
		return setup.ToCompare(), nil
	})
	if err != nil {
		return nil, err
	}
	return s.helpers.repairs.StartCompare(r.Context(), target)
}

// targetOf reads what an agent has to know for a claim or a project.
func targetOf[T any](s *Server, r *http.Request, claim string, read func(context.Context, *coding.DB, *answers.SetupScope, string) (*T, error)) (target *T, err error) {
	err = s.coding.View(func(db *coding.DB) error {
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return err
		}
		target, err = read(r.Context(), db, scope, claim)
		if errors.Is(err, coding.ErrNotFound) || errors.Is(err, coding.ErrTextMissing) {
			return repair.ErrNothing
		}
		return err
	})
	return target, err
}

func (s *Server) repairTargets(r *http.Request, skills []string) (targets []answers.RepairTarget, linked []string, err error) {
	err = s.coding.View(func(db *coding.DB) error {
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return err
		}
		targets, linked, err = answers.RepairTargets(r.Context(), db, scope, skills, time.Now())
		return err
	})
	return targets, linked, err
}

// ListCodingRepairFiles handles GET /api/coding/repair-files.
func (s *Server) ListCodingRepairFiles(w http.ResponseWriter, r *http.Request, params ListCodingRepairFilesParams) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	if len(params.Skill) == 0 || len(params.Skill) > maxRepairSkills {
		writeError(w, http.StatusBadRequest, "invalid_request", "skill is there 1 to 50 times.")
		return
	}
	targets, linked, err := s.repairTargets(r, params.Skill)
	if err != nil {
		writeRepairError(w, err)
		return
	}
	files := mapAll(targets, func(target *answers.RepairTarget) string { return target.File })
	inGit := agentsetup.InGit(r.Context(), files)
	writeJSON(w, http.StatusOK, CodingRepairFileList{
		Files: mapAll(targets, func(target *answers.RepairTarget) CodingRepairPlace {
			return CodingRepairPlace{Skill: target.Skill, Path: homePaths(target.File), InGit: inGit[target.File]}
		}),
		Linked: append([]string{}, linked...),
	})
}

// GetCodingRepair handles GET /api/coding/repairs/{id}.
func (s *Server) GetCodingRepair(w http.ResponseWriter, r *http.Request, id string) {
	if s.coding == nil {
		writeCodingUnavailable(w)
		return
	}
	var found *coding.Repair
	err := s.coding.View(func(db *coding.DB) (err error) {
		found, err = db.Repair(r.Context(), id)
		return err
	})
	if err != nil {
		writeRepairError(w, err)
		return
	}
	mapped := codingRepair(found)
	if found.State == coding.RepairReady {
		inGit := agentsetup.InGit(r.Context(), mapAll(found.Files, func(file *coding.RepairFile) string { return file.File }))
		for i := range mapped.Files {
			if mapped.Files[i].Before != nil { // A new file has no text that somebody could miss.
				has := inGit[found.Files[i].File]
				mapped.Files[i].InGit = &has
			}
		}
	}
	writeJSON(w, http.StatusOK, mapped)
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
	case CodingRepairChangeActionSave:
		change = func(db *coding.DB) error { return db.SaveRepair(ctx, id, skills) }
	case CodingRepairChangeActionUndo:
		change = func(db *coding.DB) error { return db.UndoRepair(ctx, id) }
	case CodingRepairChangeActionDiscard:
		change = func(db *coding.DB) error { return db.DiscardRepair(ctx, id) }
	case CodingRepairChangeActionStop:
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
		conflict("coding_repair_running", "An agent works on this already, or its result waits for you. Look at that one first.")
	case errors.Is(err, repair.ErrTooMany):
		conflict("coding_repair_running", "Three agents are working already. Wait until one of them is done.")
	case errors.Is(err, repair.ErrNothing):
		conflict("coding_nothing_to_repair", "There is nothing to repair any more. Load the page again.")
	case errors.Is(err, answers.ErrLinked):
		conflict("coding_nothing_to_repair", "The file of this skill is a link to a place outside its project, so Continua does not change it. Copy the prompt for your agent.")
	case errors.Is(err, helper.ErrNotReady):
		conflict("coding_no_helper", "No agent on this computer is ready. Sign in to Claude Code, or give it an API key.")
	case errors.Is(err, coding.ErrNoRepairsFolder):
		conflict("coding_no_helper", "Claude Code can't write files where Continua keeps its data, below a folder such as .claude or .git. Move the data of Continua, or copy the prompt for your agent.")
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
		Files: []CodingRepairFile{}, Line: present(r.Line),
	}
	if r.Kind == coding.KindCompareRules {
		mapped.Project, mapped.Line = present(coding.ComparedProject(r.Subject)), nil // The setup of the project has the result.
	} else if r.Subject != "" {
		mapped.Claim = present(answers.ClaimID(r.Subject))
	}
	for i := range r.Files {
		file := &r.Files[i]
		mapped.Files = append(mapped.Files, CodingRepairFile{Skill: file.Skill, Path: homePaths(file.File), Before: file.Before, After: *file.After, Saved: file.Saved})
	}
	return mapped
}
