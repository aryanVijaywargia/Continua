package coding

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// ExtensionUse is how often one agent with one model used an extension.
type ExtensionUse struct {
	Agent agentlog.Agent
	Model string
	Uses  int64
}

// Extension is a skill or an MCP server that a session listed or used.
type Extension struct {
	Kind agentlog.ExtensionKind
	Name string
	// ListedSessions could use it, and UsedSessions did.
	ListedSessions, UsedSessions int
	Uses                         int64
	// Failed is how many of the uses have an error mark.
	Failed int64
	// LastUsed is zero without a use.
	LastUsed time.Time
	UsedBy   []ExtensionUse
	// Tools are the called tools of an MCP server, the most used first.
	Tools []FacetValue
}

type extensionKey struct {
	kind agentlog.ExtensionKind
	name string
}

// extensionRow is an Extension with the sessions behind its numbers.
type extensionRow struct {
	Extension
	listed, used map[int64]bool
}

// Extensions counts what the sessions that the filter picks listed and used, and how many
// sessions these are. Of a session that is longer than the period, only the uses in it count.
func (db *DB) Extensions(ctx context.Context, filter *Filter) (extensions []Extension, sessions int, err error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, 0, err
	}
	picked, err := db.pick(ctx, all, filter)
	if err != nil {
		return nil, 0, err
	}
	listed, err := db.q.ListListed(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("read the listed extensions: %w", err)
	}
	from, to := filter.period()
	uses, err := db.q.ListExtensionUses(ctx, codingsqlite.ListExtensionUsesParams{Since: from, Before: to})
	if err != nil {
		return nil, 0, fmt.Errorf("read the uses of extensions: %w", err)
	}
	rows := map[extensionKey]*extensionRow{}
	rowOf := func(key extensionKey) *extensionRow {
		if rows[key] == nil {
			rows[key] = &extensionRow{
				Extension: Extension{Kind: key.kind, Name: key.name}, listed: map[int64]bool{}, used: map[int64]bool{},
			}
		}
		return rows[key]
	}
	for _, row := range listed {
		if picked[row.Session] != nil {
			rowOf(extensionKey{agentlog.ExtensionKind(row.Kind), row.Name}).listed[row.Session] = true
		}
	}
	for i := range uses {
		if by := picked[uses[i].Session]; by != nil {
			key, tool := usedExtension(&uses[i])
			rowOf(key).addUse(&uses[i], by.Agent, tool)
		}
	}
	invoked, err := db.q.ListInvokedSkills(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("read the skills in use: %w", err)
	}
	for _, row := range invoked {
		if by := picked[row.Session]; by != nil && filter.covers(timeOf(row.LastAt)) {
			// Nothing says which model got it, and how often.
			use := codingsqlite.ListExtensionUsesRow{Session: row.Session, Skill: &row.Name, Uses: 1, LastAt: row.LastAt}
			rowOf(extensionKey{agentlog.Skill, row.Name}).addUse(&use, by.Agent, "")
		}
	}
	for _, row := range rows {
		extensions = append(extensions, row.finish())
	}
	slices.SortFunc(extensions, func(a, b Extension) int {
		return cmp.Or(cmp.Compare(b.Uses, a.Uses), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind))
	})
	return extensions, len(picked), nil
}

// usedExtension returns the extension of a call, and the tool of an MCP server.
func usedExtension(row *codingsqlite.ListExtensionUsesRow) (key extensionKey, tool string) {
	if row.Skill != nil {
		return extensionKey{agentlog.Skill, *row.Skill}, ""
	}
	server, tool, _ := strings.Cut(strings.TrimPrefix(row.Name, "mcp__"), "__")
	return extensionKey{agentlog.MCPServer, server}, tool
}

func (r *extensionRow) addUse(row *codingsqlite.ListExtensionUsesRow, agent agentlog.Agent, tool string) {
	// What was used was there, also when the history does not list it.
	r.listed[row.Session], r.used[row.Session] = true, true
	r.Uses += row.Uses
	r.Failed += row.Failed
	if at := timeOf(row.LastAt); at.After(r.LastUsed) {
		r.LastUsed = at
	}
	i := slices.IndexFunc(r.UsedBy, func(by ExtensionUse) bool { return by.Agent == agent && by.Model == row.Model })
	if i < 0 {
		r.UsedBy = append(r.UsedBy, ExtensionUse{Agent: agent, Model: row.Model})
		i = len(r.UsedBy) - 1
	}
	r.UsedBy[i].Uses += row.Uses
	if tool == "" {
		return
	}
	i = slices.IndexFunc(r.Tools, func(value FacetValue) bool { return value.Value == tool })
	if i < 0 {
		r.Tools = append(r.Tools, FacetValue{Value: tool})
		i = len(r.Tools) - 1
	}
	r.Tools[i].Count += int(row.Uses)
}

func (r *extensionRow) finish() Extension {
	r.ListedSessions, r.UsedSessions = len(r.listed), len(r.used)
	slices.SortFunc(r.UsedBy, func(a, b ExtensionUse) int { return cmp.Or(cmp.Compare(b.Uses, a.Uses), cmp.Compare(a.Model, b.Model)) })
	slices.SortFunc(r.Tools, func(a, b FacetValue) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value)) })
	return r.Extension
}
