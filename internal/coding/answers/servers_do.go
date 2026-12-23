package answers

import (
	"context"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// ServerOff is what Continua changes to switch a server off. It goes from one project, or from all.
type ServerOff struct {
	Change      string
	AllProjects bool
}

// ServersOff says what Continua changes to switch off the servers that these claims say fail often, by the ids of
// the claims. One that Continua cannot switch off is not there. scope has all projects, and claims all claims of
// this kind: a change for all projects answers those of each project.
func ServersOff(ctx context.Context, db *coding.DB, scope *SetupScope, claims []Claim) (map[string]ServerOff, error) {
	items, err := serversOff(ctx, db, scope, claims)
	if err != nil {
		return nil, err
	}
	says := map[string]ServerOff{}
	for id, item := range items {
		says[id] = ServerOff{item.Change, item.change.Project == ""}
	}
	return says, nil
}

func (c *Claim) isServer() bool {
	return c.Kind == string(coding.HabitFailingExtension) && c.Extension != nil && c.Extension.Kind == agentlog.MCPServer
}

func serversOff(ctx context.Context, db *coding.DB, scope *SetupScope, claims []Claim) (map[string]*SetupItem, error) {
	if scope.Places == nil || !slices.ContainsFunc(claims, func(c Claim) bool { return c.isServer() }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return nil, nil
	}
	c, err := newCleaner(ctx, db, scope, nil, agentsetup.ReadItems)
	if err != nil {
		return nil, err
	}
	items, byID := map[string]*SetupItem{}, map[string]*SetupItem{}
	for i := range claims {
		claim := &claims[i]
		if !claim.isServer() {
			continue
		}
		server := c.serverOf(claim)
		if server == nil || server.IsOff || server.Off == nil {
			continue
		}
		id := itemID(server)
		if byID[id] == nil {
			added := *c.add(server, server.Off, "", "", "")
			byID[id] = &added
		}
		if item := byID[id]; item.change.Edit != nil {
			item.change.Subject = strings.TrimSpace(item.change.Subject + " " + SubjectID(claim.ID))
			items[claim.ID] = item
		}
	}
	return items, nil
}

// serverOf returns the server that the sessions of the claim had, or nil when that is not sure. One of the project
// goes before one of the whole setup with the same name. That one goes only when Continua may read the sessions of
// all projects, as in unused.
func (c *cleaner) serverOf(claim *Claim) *agentsetup.Item {
	if !slices.Contains(c.ids, claim.Repository.ID) || !c.may.Covers(claim.Agent, claim.Repository.ID) {
		return nil // The folder is gone, and it could have had its own server with this name.
	}
	var ofProject, ofUser []*agentsetup.Item
	for i := range c.setup.Items {
		item := &c.setup.Items[i]
		switch {
		case !item.Is(claim.Agent, agentlog.MCPServer, claim.Extension.Name):
		case item.Project == "":
			ofUser = append(ofUser, item)
		case c.projects[item.Project].ID == claim.Repository.ID:
			ofProject = append(ofProject, item)
		}
	}
	switch { // The names of tools can be the same for two servers, such as my.db and my_db.
	case len(ofProject) == 1 && (claim.habit == nil || claim.habit.IsOnlyIn(ofProject[0].Project)):
		return ofProject[0]
	case len(ofProject) == 0 && len(ofUser) == 1 && slices.Contains(c.may.Agents, claim.Agent):
		return ofUser[0]
	}
	return nil
}

// switchOffServers switches off the servers that the claims with these ids are about.
func switchOffServers(ctx context.Context, db *coding.DB, scope *SetupScope, ids []string) ([]SetupResult, error) {
	claims, err := Claims(ctx, db, scope, &coding.Filter{}, string(coding.HabitFailingExtension))
	if err != nil {
		return nil, err
	}
	items, err := serversOff(ctx, db, scope, claims)
	if err != nil {
		return nil, err
	}
	results := make([]SetupResult, len(ids))
	done := map[string]SetupResult{} // Two claims can be about one server.
	for i, id := range ids {
		results[i] = SetupResult{ID: id, Problem: "It is not there any more. Look again."}
		at := slices.IndexFunc(claims, func(c Claim) bool { return c.ID == id }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
		if at < 0 {
			continue
		}
		item := items[id]
		if item == nil {
			results[i].Name, results[i].Problem = claims[at].About(), "Continua can't switch it off. Look in the setup of your agent."
			continue
		}
		result, isDone := done[item.ID]
		if !isDone {
			change, err := item.do(ctx, db, SwitchOff)
			result = SetupResult{Name: item.Name, Problem: whyNot(err), Change: change}
			done[item.ID] = result
		}
		result.ID = id
		results[i] = result
	}
	return results, nil
}
