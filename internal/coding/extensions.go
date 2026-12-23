package coding

import (
	"cmp"
	"context"
	"fmt"
	"maps"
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

// UsesAt is how often something was used in the quarter of an hour that starts then.
type UsesAt struct {
	At   time.Time
	Uses int64
}

// Extension is a skill or an MCP server that a session listed or used.
type Extension struct {
	Kind agentlog.ExtensionKind
	Name string
	// OnlyTemporary is true when only sessions in temporary folders had it, of all sessions.
	OnlyTemporary bool
	// ListedSessions could use it, and UsedSessions did.
	ListedSessions, UsedSessions int
	Uses                         int64
	// Failed is how many of the uses have an error mark.
	Failed int64
	// LastUsed is zero without a use.
	LastUsed time.Time
	// OverTime has a row for each quarter of an hour with a use, the first one first.
	OverTime []UsesAt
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
	quarters     map[int64]int64
}

// extensionUse is what a session used in a quarter of an hour.
type extensionUse struct {
	*codingsqlite.ListExtensionUsesRow
	session *Session
	key     extensionKey
	tool    string
}

// usesIn returns what the picked sessions used in the period.
func (db *DB) usesIn(ctx context.Context, servers listedServers, picked map[int64]*Session, filter *Filter) (used []extensionUse, err error) {
	from, to := filter.period()
	uses, err := db.q.ListExtensionUses(ctx, codingsqlite.ListExtensionUsesParams{Since: from, Before: to})
	if err != nil {
		return nil, fmt.Errorf("read the uses of extensions: %w", err)
	}
	for i := range uses {
		if by := picked[uses[i].Session]; by != nil {
			key, tool := servers.usedExtension(by.Agent, uses[i].Name, uses[i].Skill)
			used = append(used, extensionUse{&uses[i], by, key, tool})
		}
	}
	invoked, err := db.q.ListInvokedSkills(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the skills in use: %w", err)
	}
	for _, row := range invoked {
		if by := picked[row.Session]; by != nil && filter.covers(timeOf(row.LastAt)) {
			// Nothing says which model got it, and how often.
			use := &codingsqlite.ListExtensionUsesRow{
				Session: row.Session, Skill: &row.Name, Quarter: row.LastAt / QuarterLength.Microseconds(), Uses: 1, LastAt: row.LastAt,
			}
			used = append(used, extensionUse{use, by, extensionKey{agentlog.Skill, row.Name}, ""})
		}
	}
	return used, nil
}

// usersOf returns the sessions that used an extension in the period, of all sessions.
func (db *DB) usersOf(ctx context.Context, all []Session, kind agentlog.ExtensionKind, name string, filter *Filter) (map[int64]bool, error) {
	listed, err := db.q.ListListed(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the listed extensions: %w", err)
	}
	anyone := make(map[int64]*Session, len(all))
	for i := range all {
		anyone[all[i].row.ID] = &all[i]
	}
	uses, err := db.usesIn(ctx, serversOf(all, listed), anyone, filter)
	if err != nil {
		return nil, err
	}
	users := map[int64]bool{}
	for i := range uses {
		if uses[i].key == (extensionKey{kind, name}) {
			users[uses[i].Session] = true
		}
	}
	return users, nil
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
	uses, err := db.usesIn(ctx, serversOf(all, listed), picked, filter)
	if err != nil {
		return nil, 0, err
	}
	rows := map[extensionKey]*extensionRow{}
	rowOf := func(key extensionKey) *extensionRow {
		if rows[key] == nil {
			rows[key] = &extensionRow{
				Extension: Extension{Kind: key.kind, Name: key.name}, listed: map[int64]bool{}, used: map[int64]bool{}, quarters: map[int64]int64{},
			}
		}
		return rows[key]
	}
	temporary := make(map[int64]bool, len(all))
	for i := range all {
		temporary[all[i].row.ID] = all[i].Repository.Temporary
	}
	lasting := map[extensionKey]bool{}
	for _, row := range listed {
		key := extensionKey{agentlog.ExtensionKind(row.Kind), row.Name}
		if isTemporary, isKnown := temporary[row.Session]; isKnown && !isTemporary {
			lasting[key] = true
		}
		if picked[row.Session] != nil {
			rowOf(key).listed[row.Session] = true
		}
	}
	for i := range uses {
		lasting[uses[i].key] = lasting[uses[i].key] || !uses[i].session.Repository.Temporary
		rowOf(uses[i].key).addUse(&uses[i])
	}
	for key, row := range rows {
		row.OnlyTemporary = !lasting[key]
		extensions = append(extensions, row.finish())
	}
	slices.SortFunc(extensions, func(a, b Extension) int {
		return cmp.Or(cmp.Compare(b.Uses, a.Uses), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind))
	})
	return extensions, len(picked), nil
}

// listedServers has the names of the MCP servers that the histories of each agent list. The name
// of a call has the server and the tool in one, and for Codex only these say where the server
// ends: it calls the apps of the user codex_apps__github and the like. The reader of Claude Code
// takes its list from names of tools, and cuts them at the first two underscores.
type listedServers map[agentlog.Agent][]string

func serversOf(all []Session, listed []codingsqlite.ListListedRow) listedServers {
	agents := make(map[int64]agentlog.Agent, len(all))
	for i := range all {
		agents[all[i].row.ID] = all[i].Agent
	}
	servers, known := listedServers{}, map[extensionOf]bool{}
	for _, row := range listed {
		key := extensionOf{agents[row.Session], extensionKey{agentlog.ExtensionKind(row.Kind), row.Name}}
		if key.kind == agentlog.MCPServer && !known[key] {
			known[key] = true
			servers[key.agent] = append(servers[key.agent], row.Name)
		}
	}
	return servers
}

// skillsOfPlugins has the listed skills of plugins by the name of the skill alone, without that
// of its plugin. A history can have only that, because it is the name of the folder of the skill.
type skillsOfPlugins map[extensionOf][]string

func pluginSkillsOf(all map[int64]*Session, listed []codingsqlite.ListListedRow) skillsOfPlugins {
	skills := skillsOfPlugins{}
	for _, row := range listed {
		s := all[row.Session]
		if i := strings.LastIndexByte(row.Name, ':'); i > 0 && s != nil && agentlog.ExtensionKind(row.Kind) == agentlog.Skill {
			of := extensionOf{s.Agent, extensionKey{agentlog.Skill, row.Name[i+1:]}}
			if !slices.Contains(skills[of], row.Name) {
				skills[of] = append(skills[of], row.Name)
			}
		}
	}
	return skills
}

// usedExtension returns the extension of a call, and the tool of an MCP server.
func (l listedServers) usedExtension(agent agentlog.Agent, name string, skill *string) (key extensionKey, tool string) {
	if skill != nil {
		return extensionKey{agentlog.Skill, *skill}, ""
	}
	name = strings.TrimPrefix(name, "mcp__")
	server, tool, _ := strings.Cut(name, "__")
	if agent == agentlog.Codex {
		if listed, toolOfListed := l.listedServer(name); listed != "" {
			server, tool = listed, toolOfListed
		}
	}
	return extensionKey{agentlog.MCPServer, server}, tool
}

// listedServer returns the server that Codex lists for a call, or "".
func (l listedServers) listedServer(name string) (server, tool string) {
	listed := l[agentlog.Codex]
	server, tool = longest(name, listed, splitTool)
	if !isApp(server) {
		for _, separator := range []string{".", "_"} { // The dot says better where the name ends.
			app, toolOfApp := longest(name, listed, func(name, server string) (string, bool) {
				return splitAppTool(name, server, separator)
			})
			if app != "" {
				return app, toolOfApp
			}
		}
	}
	return server, tool
}

// isApp reports whether a server is an app of the user in Codex, or named like one.
func isApp(server string) bool { return strings.Contains(server, "__") }

// maybeUsed returns each listed server that a call of Codex can be from. For the count one of them is
// enough, but nobody should switch off another one that the agent needs for the call: the server
// of all apps, or an app that the call does not name.
func (l listedServers) maybeUsed(name string) (servers []string) {
	name = strings.TrimPrefix(name, "mcp__")
	named := false
	for _, server := range l[agentlog.Codex] {
		_, isTool := splitTool(name, server)
		_, afterDot := splitAppTool(name, server, ".")
		_, afterLine := splitAppTool(name, server, "_")
		if isTool || afterDot || afterLine {
			servers = append(servers, server)
			named = named || isApp(server)
		}
	}
	if named {
		return servers
	}
	of, _, _ := strings.Cut(name, "__")
	for _, server := range l[agentlog.Codex] {
		if strings.HasPrefix(server, of+"__") {
			servers = append(servers, server)
		}
	}
	return servers
}

func longest(name string, servers []string, split func(name, server string) (tool string, ok bool)) (server, tool string) {
	for _, listed := range servers {
		// The same letters come before the ones that Codex changes.
		isLonger := len(listed) > len(server) || len(listed) == len(server) && strings.HasPrefix(name, listed)
		if part, ok := split(name, listed); ok && isLonger {
			server, tool = listed, part
		}
	}
	return server, tool
}

// splitTool returns the tool of a call when it is one of this server. Codex lists a server with
// an underscore for each character that code cannot have, and its calls can have the real name.
func splitTool(name, server string) (tool string, ok bool) {
	rest, ok := afterServer(name, server)
	return strings.TrimLeft(rest, "_"), ok && (rest == "" || strings.HasPrefix(rest, "__"))
}

// splitAppTool is the same for the other ways in which Codex writes the call of an app: with
// codex_apps__boards_list_cards or codex_apps__boards.list_cards for the tool list_cards of
// codex_apps__boards.
func splitAppTool(name, server, separator string) (tool string, ok bool) {
	rest, ok := afterServer(name, server)
	return strings.TrimLeft(rest, separator), ok && isApp(server) && strings.HasPrefix(rest, separator)
}

func afterServer(name, server string) (rest string, ok bool) {
	server = strings.TrimRight(server, "_")
	if server == "" || len(name) < len(server) || inCode(name[:len(server)]) != inCode(server) {
		return "", false
	}
	return name[len(server):], true
}

// inCode returns a name as Codex lists it.
func inCode(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return r
		}
		return '_'
	}, name)
}

func (r *extensionRow) addUse(row *extensionUse) {
	agent, tool := row.session.Agent, row.tool
	// What was used was there, also when the history does not list it.
	r.listed[row.Session], r.used[row.Session] = true, true
	r.Uses += row.Uses
	r.Failed += row.Failed
	r.quarters[row.Quarter] += row.Uses
	if at := timeOf(row.LastAt); at.After(r.LastUsed) {
		r.LastUsed = at
	}
	model := modelOf(row.Model)
	i := slices.IndexFunc(r.UsedBy, func(by ExtensionUse) bool { return by.Agent == agent && by.Model == model })
	if i < 0 {
		r.UsedBy = append(r.UsedBy, ExtensionUse{Agent: agent, Model: model})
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
	for _, quarter := range slices.Sorted(maps.Keys(r.quarters)) {
		r.OverTime = append(r.OverTime, UsesAt{At: timeOf(quarter * QuarterLength.Microseconds()), Uses: r.quarters[quarter]})
	}
	slices.SortFunc(r.UsedBy, func(a, b ExtensionUse) int { return cmp.Or(cmp.Compare(b.Uses, a.Uses), cmp.Compare(a.Model, b.Model)) })
	slices.SortFunc(r.Tools, func(a, b FacetValue) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value)) })
	return r.Extension
}
