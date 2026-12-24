package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/changetest"
)

const maxCodingSetupIDs = 1000

// GetCodingCleanUp handles GET /api/coding/clean-up.
func (s *Server) GetCodingCleanUp(w http.ResponseWriter, r *http.Request, params GetCodingCleanUpParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		wanted := valueOf(params.Project)
		scope, err := s.scopeOf(r, db, wanted)
		if err != nil {
			return nil, err
		}
		found, err := answers.CleanUp(r.Context(), db, scope)
		if err != nil {
			return nil, err
		}
		if len(wanted) > 0 {
			found.Done = slices.DeleteFunc(found.Done, func(item answers.SetupItem) bool {
				return item.Project.ID != "" && !slices.Contains(wanted, item.Project.ID)
			})
		}
		if wanted := valueOf(params.Agent); len(wanted) > 0 {
			other := func(item answers.SetupItem) bool { return !slices.Contains(wanted, CodingAgentId(item.Agent)) }
			found.Items, found.Done = slices.DeleteFunc(found.Items, other), slices.DeleteFunc(found.Done, other)
		}
		done, err := s.codingTested(found.Done)
		return CodingCleanUp{Reading: scope.Reading, Items: mapAll(found.Items, codingSetupItem), Done: done}, err
	})
}

// ChangeCodingSetup handles PUT /api/coding/clean-up.
func (s *Server) ChangeCodingSetup(w http.ResponseWriter, r *http.Request) {
	var body CodingSetupRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	action := answers.SetupAction(body.Action)
	if !slices.Contains([]answers.SetupAction{answers.SwitchOff, answers.Keep, answers.BringBack, answers.SwitchOffSkills, answers.SwitchOffServers, answers.AddAdvice}, action) {
		writeError(w, http.StatusBadRequest, "invalid_request", "action is switch_off, keep, bring_back, switch_off_skills, switch_off_servers or add_advice.")
		return
	}
	if len(body.Ids) == 0 || len(body.Ids) > maxCodingSetupIDs {
		writeError(w, http.StatusBadRequest, "invalid_request", "ids has 1 to 1000 ids.")
		return
	}
	scope := s.setupScope()
	s.readCoding(w, func(db *coding.DB) (_ any, err error) {
		if scope.Projects, err = db.SetupProjects(r.Context()); err != nil {
			return nil, err
		}
		var results []answers.SetupResult
		if shown := valueOf(body.Shown); action == answers.AddAdvice && shown != "" {
			results, err = answers.AddLines(r.Context(), db, scope, body.Ids, func(text string) bool { return homePaths(text) == shown })
		} else {
			results, err = answers.ChangeSetup(r.Context(), db, scope, action, body.Ids)
		}
		if err != nil {
			return nil, err
		}
		mapped := mapAll(results, func(result *answers.SetupResult) CodingSetupResult {
			return CodingSetupResult{Id: result.ID, Name: present(result.Name), Done: result.Problem == "", Problem: present(result.Problem), Change: present(result.Change)}
		})
		// A look for tasks reads the history of Git, and the person waits for this answer.
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		for i := range mapped {
			if action != answers.AddAdvice || !mapped[i].Done {
				continue
			}
			change, err := db.SetupChange(r.Context(), results[i].Change)
			if err != nil {
				return nil, err
			}
			// The line is in the file by now, so an error here only leaves out the way to a test.
			offer, err := changetest.Look(ctx, db, change)
			mapped[i].CanTest = present(err == nil && offer.Unseen == "")
		}
		return CodingSetupResults{Results: mapped}, nil
	})
}

// setupScope says where to look. It has no projects yet.
func (s *Server) setupScope() *answers.SetupScope {
	if s.coding == nil {
		return &answers.SetupScope{}
	}
	progress, reads := s.coding.Progress()
	return &answers.SetupScope{Places: s.coding.Places(), Data: s.coding.Folder(), Others: true, Reading: reads && progress.FinishedAt.IsZero()}
}

func codingSetupItem(item *answers.SetupItem) CodingSetupItem {
	mapped := CodingSetupItem{
		Id: item.ID, Kind: CodingSetupItemKind(item.Kind), Reason: present(CodingSetupItemReason(item.Reason)), Agent: CodingAgentId(item.Agent),
		Name: item.Name, Says: homePaths(item.Says), Change: present(item.Change), ByHand: present(item.ByHand),
		State: present(CodingSetupItemState(item.State)), At: present(item.At),
	}
	if len(item.Answers) > 0 {
		mapped.Answers = &item.Answers
	}
	if item.Project.ID != "" {
		repository := codingRepository(&item.Project)
		mapped.Repository = &repository
	}
	return mapped
}
