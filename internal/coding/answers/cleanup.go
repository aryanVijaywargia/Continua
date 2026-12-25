package answers

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// The reasons to switch something off.
const (
	SetupUnused  = "unused"
	SetupDouble  = "double"
	SetupMissing = "missing"
	// SetupOldRule is for a rule that names something that is gone. It can be better to correct it.
	SetupOldRule = "old_rule"
)

// setupReasons has the clearest one first.
var setupReasons = []string{SetupMissing, SetupDouble, SetupUnused, SetupOldRule}

// KindRule is coding.KindRule, and KindPlugin is for a plugin of Claude Code with all that it has.
const (
	KindRule   = coding.KindRule
	KindPlugin = coding.KindPlugin
	KindAdvice = coding.KindAdvice
)

// SetupItem is something in the setup of the user's agents that they can switch off, or did.
type SetupItem struct {
	// ID is the one of the change for something that the user switched off or keeps.
	ID, Reason, Kind string
	Agent            agentlog.Agent
	Name             string
	// Project is zero for something of the whole setup.
	Project coding.Repository
	// Says is why, with the numbers.
	Says string
	// Answers are the ids of the findings and habits that a change of Continua answered.
	Answers []string
	// Change is what Continua does after a yes. Without it, ByHand says what the user can do.
	Change, ByHand string
	// State and At say what the user did with it, and are zero for a suggestion.
	State coding.SetupState
	At    time.Time

	// habit is the id of the one that says that no session uses it. A plugin has several, and none here.
	habit  string
	change coding.SetupChange
	// same is what all rules with the same words share, and else the ID. The user keeps all of them.
	// nth says which one of them it is.
	same string
	nth  int
}

// Added is the change of an item that is a line which Continua added, or nil.
func (i *SetupItem) Added() *coding.SetupChange {
	if i.Kind != KindAdvice {
		return nil
	}
	return &i.change
}

// SetupScope says where CleanUp looks.
type SetupScope struct {
	Places   *agentsetup.Places
	Projects []coding.Repository
	// Data is the folder of Continua, with the tests of skills. Only Skills reads it.
	Data string
	// Others is true to list also what the user switched off in any other project.
	Others bool
	// Reading is true while Continua has not read all sessions. It calls nothing unused then.
	Reading bool
	// checkouts keeps what Git said about a file, because many claims can have the same one. After checkoutsUntil it
	// asks no more, so that a page does not wait for a slow disk.
	checkouts      map[string]*coding.Checkout
	checkoutsUntil time.Time
}

// Cleaning is what CleanUp found.
type Cleaning struct {
	// Items has what can go, and Done what the user switched off or keeps, the last first.
	Items, Done []SetupItem
}

// CleanUp looks at the setup of the user and of these projects for what no session uses, what is
// there two times, and what does not work any more. It reads the files of the agents and stores
// nothing of them.
func CleanUp(ctx context.Context, db *coding.DB, scope *SetupScope) (*Cleaning, error) {
	c, err := cleanUp(ctx, db, scope, agentsetup.Read)
	if err != nil {
		return nil, err
	}
	return &c.Cleaning, nil
}

// cleanUp is CleanUp with another way to read the setup.
func cleanUp(ctx context.Context, db *coding.DB, scope *SetupScope, read func(places *agentsetup.Places, projects []string, others ...string) *agentsetup.Setup) (*cleaner, error) {
	changes, err := db.SetupChanges(ctx)
	if err != nil {
		return nil, err
	}
	known, err := db.SetupProjects(ctx)
	if err != nil {
		return nil, err
	}
	var habits []coding.Habit
	var reads errgroup.Group // The files and the sessions take about as long.
	if !scope.Reading {
		reads.Go(func() (err error) { habits, err = db.ExtensionHabits(ctx, &coding.Filter{}); return err })
	}
	c, err := newCleaner(ctx, db, scope, known, read)
	if err := cmp.Or(err, reads.Wait()); err != nil {
		return nil, err
	}
	if !scope.Reading {
		if err := c.plugins(ctx, db, c.unusedOf(habits, scope.Projects)); err != nil {
			return nil, err
		}
	}
	c.doubles()
	for i := range c.setup.Items {
		if item := &c.setup.Items[i]; item.Missing != "" && !item.IsOff {
			c.add(item, item.Off, SetupMissing, fmt.Sprintf("%s cannot start: its program %s is not there any more.",
				upperFirst(server(item.Name)), command(shownFile(item.Project, item.Missing))), "")
		}
	}
	for i := range c.setup.Rules {
		c.rule(&c.setup.Rules[i])
	}
	c.nameRules()
	slices.SortStableFunc(c.Items, func(a, b SetupItem) int {
		if order := cmp.Or(cmp.Compare(slices.Index(setupReasons, a.Reason), slices.Index(setupReasons, b.Reason)), cmp.Compare(a.Kind, b.Kind)); order != 0 || a.Kind == KindRule {
			return order // Rules stay in the order of their files.
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Project.Name, b.Project.Name), cmp.Compare(a.ID, b.ID))
	})
	c.settle(changes, scope.Others)
	return c, nil
}

type cleaner struct {
	Cleaning
	setup    *agentsetup.Setup
	projects map[string]coding.Repository
	ids      []string
	may      *coding.Permission
}

// newCleaner reads the setup. known are the projects whose hooks and subagents can use something of it.
func newCleaner(ctx context.Context, db *coding.DB, scope *SetupScope, known []coding.Repository, read func(places *agentsetup.Places, projects []string, others ...string) *agentsetup.Setup) (*cleaner, error) {
	may, err := db.Permission(ctx)
	if err != nil {
		return nil, err
	}
	c := &cleaner{may: may, projects: map[string]coding.Repository{}}
	folders := make([]string, len(scope.Projects))
	for i := range scope.Projects {
		project := scope.Projects[i]
		folders[i] = project.Path
		c.projects[project.Path] = project
		c.ids = append(c.ids, project.ID)
	}
	others := make([]string, len(known))
	for i := range known {
		others[i] = known[i].Path
	}
	c.setup = read(scope.Places, folders, others...)
	return c, nil
}

// unusedOf suggests each skill and server that no session uses, and returns those that came with a
// plugin.
func (c *cleaner) unusedOf(habits []coding.Habit, projects []coding.Repository) (ofPlugins []*coding.Habit) {
	for i := range habits {
		switch habit := &habits[i]; {
		case habit.Kind != coding.HabitUnused:
		case isOfPlugin(habit):
			ofPlugins = append(ofPlugins, habit)
		case habit.Decision.State != coding.DecisionRejected:
			before := len(c.Items)
			c.unused(habit, projects)
			for j := range c.Items[before:] {
				c.Items[before+j].habit = habit.ID
			}
		}
	}
	return ofPlugins
}

// unusedThatCanGo has the ids of the habits for which CleanUp suggests to switch something off. The
// histories alone do not say what the user can switch off.
func unusedThatCanGo(ctx context.Context, db *coding.DB, setup *SetupScope, filter *coding.Filter, habits []coding.Habit) (map[string]bool, error) {
	unused := slices.DeleteFunc(slices.Clone(habits), func(h coding.Habit) bool { return h.Kind != coding.HabitUnused })
	if setup == nil || setup.Places == nil || setup.Reading || len(unused) == 0 {
		return nil, nil
	}
	known, err := db.SetupProjects(ctx)
	if err != nil {
		return nil, err
	}
	scope := *setup
	if scope.Projects == nil {
		scope.Projects = slices.DeleteFunc(slices.Clone(known), func(p coding.Repository) bool {
			return len(filter.Projects) > 0 && !slices.Contains(filter.Projects, p.ID) ||
				!slices.ContainsFunc(unused, func(h coding.Habit) bool { return h.SeenIn(p.ID) })
		})
	}
	changes, err := db.SetupChanges(ctx)
	if err != nil {
		return nil, err
	}
	c, err := newCleaner(ctx, db, &scope, known, agentsetup.ReadItems)
	if err != nil {
		return nil, err
	}
	c.unusedOf(unused, scope.Projects)
	c.settle(changes, scope.Others)
	canGo := map[string]bool{}
	for i := range c.Items {
		canGo[c.Items[i].habit] = true
	}
	return canGo, nil
}

func itemID(item *agentsetup.Item) string {
	return setupID(string(item.Agent), string(item.Kind), item.Name, item.Project, item.File)
}

// isForOne is true for an item of the whole setup that goes only from one project.
func isForOne(item *agentsetup.Item, off *agentsetup.Edit) bool {
	return off != nil && item.Project == "" && off.Project != ""
}

// add suggests to switch the item off with this edit, or by hand without one.
func (c *cleaner) add(item *agentsetup.Item, off *agentsetup.Edit, reason, says, subject string) *SetupItem {
	id, project := itemID(item), item.Project
	if isForOne(item, off) {
		project = off.Project
		id = setupID(id, project)
	}
	if slices.ContainsFunc(c.Items, func(other SetupItem) bool { return other.ID == id }) {
		return nil
	}
	added := SetupItem{
		ID: id, same: id, Reason: reason, Kind: string(item.Kind), Agent: item.Agent, Name: item.Name, Project: c.projects[project], Says: says,
	}
	if off != nil && off.Try() != nil {
		off = nil // The file has a form that Continua does not change.
	}
	if off == nil {
		added.ByHand = byHand(item)
	} else {
		added.Change = howOff(item, off)
		added.change = changeOf(&added, project, subject, off)
	}
	c.Items = append(c.Items, added)
	return &c.Items[len(c.Items)-1]
}

func changeOf(item *SetupItem, project, subject string, off *agentsetup.Edit) coding.SetupChange {
	return coding.SetupChange{
		Item: item.ID, Agent: item.Agent, Kind: item.Kind, Name: item.Name, Project: project, Subject: subject, Edit: off,
	}
}

func setupID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "setup_" + hex.EncodeToString(sum[:8])
}

// unused adds all that has the name of an extension that no session used. When the user lets Continua
// read only some projects, another one can use it: it can go only from those then.
func (c *cleaner) unused(habit *coding.Habit, projects []coding.Repository) {
	if !canGo(habit) {
		return
	}
	all := slices.Contains(c.may.Agents, habit.Agent)
	says := ofHabit(habit, nil).Says
	found := false
	for i := range c.setup.Items {
		item := &c.setup.Items[i]
		if !item.Is(habit.Agent, habit.Extension, habit.Name) {
			continue
		}
		found = true
		if item.IsOff || c.setup.LoadsUnseen(item) || item.Project != "" && !c.may.Covers(item.Agent, c.projects[item.Project].ID) {
			continue
		}
		more := ""
		if item.Kind == agentlog.Skill && item.Bytes >= 100*bytesPerToken {
			more = fmt.Sprintf(" Its description takes about %s tokens in each session.", tokens(int64(item.Bytes)))
		}
		switch {
		case all || item.Project != "":
			c.add(item, item.Off, SetupUnused, says+more, habit.ID)
		case item.ByHand == agentsetup.InMCPMenu || item.Kind == agentlog.MCPServer && item.Agent == agentlog.ClaudeCode:
			if !habit.SeenIn(c.ids...) {
				continue
			}
			if added := c.add(item, nil, SetupUnused, says, habit.ID); added != nil {
				added.ByHand = "Type /mcp in Claude Code to switch it off in one project. Continua does not switch it off everywhere, because it may not read the sessions of your other projects."
			}
		default:
			for i := range projects {
				off := item.OffIn(projects[i].Path)
				if off == nil || !c.may.Covers(item.Agent, projects[i].ID) || !habit.SeenIn(projects[i].ID) || errors.Is(off.Try(), agentsetup.ErrAlready) {
					continue
				}
				c.add(item, off, SetupUnused, says+more, habit.ID)
			}
		}
	}
	isClaudeAI := habit.Agent == agentlog.ClaudeCode && habit.Extension == agentlog.MCPServer && strings.HasPrefix(habit.Name, "claude_ai_")
	if found || !isClaudeAI || !habit.SeenIn(c.ids...) {
		return // The name of one that only another project has is not for these.
	}
	id := setupID(string(habit.Agent), string(habit.Extension), habit.Name)
	c.Items = append(c.Items, SetupItem{
		ID: id, same: id, Reason: SetupUnused, Kind: string(habit.Extension),
		Agent: habit.Agent, Name: habit.Name, Project: habit.Repository, Says: says,
		ByHand: "It comes from claude.ai. Type /mcp in Claude Code to switch it off.",
	})
}

// isOfPlugin reports whether a skill or a server came with a plugin of Claude Code, or with the Claude
// app. The user can switch only the whole plugin off.
func isOfPlugin(habit *coding.Habit) bool {
	return habit.Agent == agentlog.ClaudeCode &&
		(habit.Extension == agentlog.Skill && strings.Contains(habit.Name, ":") || habit.Extension == agentlog.MCPServer && strings.HasPrefix(habit.Name, "plugin_"))
}

// canGo reports whether it is sure enough that nobody uses it, and whether the user can know what it
// is. Codex reads a skill like any other file, and the reader does not see each form of that.
func canGo(habit *coding.Habit) bool {
	return !isOfPlugin(habit) && !connector.MatchString(habit.Name) && (habit.Agent != agentlog.Codex || habit.Extension != agentlog.Skill)
}

// plugins suggests a plugin of which no session used anything. When Continua may not read all sessions,
// another project can use it.
func (c *cleaner) plugins(ctx context.Context, db *coding.DB, habits []*coding.Habit) error {
	unused := map[*agentsetup.Plugin][]*coding.Habit{}
	for _, habit := range habits {
		if plugin := c.setup.PluginOf(habit.Extension, habit.Name); plugin != nil && !plugin.IsOff && !plugin.WorksUnseen {
			unused[plugin] = append(unused[plugin], habit)
		}
	}
	if len(unused) == 0 || !slices.Contains(c.may.Agents, agentlog.ClaudeCode) {
		return nil
	}
	var first time.Time
	for _, habit := range habits {
		if first.IsZero() || habit.FirstSeen.Before(first) {
			first = habit.FirstSeen
		}
	}
	used, isKnown, err := db.ClaudeUses(ctx, first)
	if err != nil {
		return err
	}
	for plugin, habits := range unused {
		// The use of a command that Claude Code does not list is only in the text of a prompt.
		isListed := func(command string) bool {
			return slices.ContainsFunc(habits, func(h *coding.Habit) bool { return h.Name == plugin.Name+":"+command })
		}
		if !isKnown && slices.ContainsFunc(plugin.Commands, func(command string) bool { return !isListed(command) }) {
			continue
		}
		if slices.ContainsFunc(used[agentlog.Skill], func(name string) bool { return plugin.Has(agentlog.Skill, name) }) ||
			slices.ContainsFunc(used[agentlog.MCPServer], func(name string) bool { return plugin.Has(agentlog.MCPServer, name) }) ||
			!slices.ContainsFunc(habits, func(h *coding.Habit) bool { return h.SeenIn(c.ids...) }) ||
			slices.ContainsFunc(habits, func(h *coding.Habit) bool { return h.Decision.State == coding.DecisionRejected }) { // The user wants a part of it.
			continue
		}
		c.plugin(plugin, habits)
	}
	return nil
}

func (c *cleaner) plugin(plugin *agentsetup.Plugin, habits []*coding.Habit) {
	id := setupID(string(agentlog.ClaudeCode), KindPlugin, plugin.Key)
	first, last, most, skills := habits[0].FirstSeen, habits[0].LastSeen, 0, 0
	for _, habit := range habits {
		if habit.FirstSeen.Before(first) {
			first = habit.FirstSeen
		}
		if habit.LastSeen.After(last) {
			last = habit.LastSeen
		}
		most = max(most, habit.Sessions)
		if habit.Extension == agentlog.Skill {
			skills++
		}
	}
	item := SetupItem{
		ID: id, same: id, Reason: SetupUnused, Kind: KindPlugin, Agent: agentlog.ClaudeCode, Name: plugin.Name,
		Says: fmt.Sprintf("The plugin %s was there in %s over %d days with %s, and no session used anything of it.",
			command(plugin.Name), sessions(most), int(last.Sub(first).Hours()/24), listed(partsOf(skills, len(habits)-skills))),
		ByHand: "Type /plugin in Claude Code to switch it off.",
	}
	if plugin.Off != nil && plugin.Off.Try() == nil {
		item.ByHand = ""
		item.Change = fmt.Sprintf("Continua switches it off in %s. The plugin stays installed, and new sessions start without it, except in a project whose own settings switch it on.", fullPath(plugin.Off.Target()))
		item.change = changeOf(&item, "", "", plugin.Off)
	}
	c.Items = append(c.Items, item)
}

func partsOf(skills, servers int) (parts []string) {
	for _, part := range []struct {
		n    int
		name string
	}{{skills, "skill"}, {servers, "MCP server"}} {
		switch {
		case part.n == 1:
			parts = append(parts, "one "+part.name)
		case part.n > 1:
			parts = append(parts, fmt.Sprintf("%d %ss", part.n, part.name))
		}
	}
	return parts
}

func (c *cleaner) doubles() {
	unused := func(item *agentsetup.Item) bool {
		return slices.ContainsFunc(c.Items, func(other SetupItem) bool { return other.ID == itemID(item) })
	}
	for _, double := range c.setup.Doubles() {
		if unused(double.Kept) || unused(double.Second) {
			continue // One of the two goes already.
		}
		c.add(double.Second, double.Second.Off, SetupDouble, fmt.Sprintf("%s is the same server as %s: both start the same program or have the same address.",
			upperFirst(server(double.Second.Name)), command(double.Kept.Name)), "")
	}
}

func (c *cleaner) rule(rule *agentsetup.Rule) {
	where := func(file string, line int) string {
		return fmt.Sprintf("line %d of %s", line, shownFile(rule.Project, file))
	}
	item := SetupItem{
		Kind: KindRule, Agent: rule.Agent, Name: short(rule.Text), Project: c.projects[rule.Project], Reason: SetupDouble,
		Says: fmt.Sprintf("The rule “%s” is in %s and also in %s, so the agent reads it two times.",
			short(rule.Text), where(rule.File, rule.Line), where(rule.SameAs, rule.SameAsLine)),
	}
	same := rule.SameAs
	if rule.Gone != "" {
		item.Reason, same = SetupOldRule, ""
		item.Says = fmt.Sprintf("The rule “%s” in %s names %s, which this project does not have any more.",
			short(rule.Text), where(rule.File, rule.Line), command(rule.Gone))
	}
	if rule.Lines > 1 {
		item.Says += fmt.Sprintf(" It has %d lines with all that belongs to it, and they go together.", rule.Lines)
	}
	item.same = setupID(KindRule, rule.Project, rule.File, rule.Text, same)
	for i := range c.Items {
		if c.Items[i].same == item.same {
			item.nth++
		}
	}
	if rule.Off == nil {
		item.ByHand = fmt.Sprintf("Take it out of line %d of %s.", rule.Line, fullPath(rule.File))
	} else {
		item.Change = "Continua takes the rule out of " + fullPath(rule.Off.Target()) + " and keeps it to bring it back." + inGit(rule.Project, rule.File)
		if rule.Gone != "" {
			item.Change += " If the rule still matters, ask your agent to correct it instead."
		}
		item.change = changeOf(&item, rule.Project, "", rule.Off)
	}
	c.Items = append(c.Items, item)
}

// nameRules gives each rule its id. It has the number of equal ones, so that the id of a rule that
// went a moment ago is not the one of the next.
func (c *cleaner) nameRules() {
	many := map[string]int{}
	for i := range c.Items {
		many[c.Items[i].same]++
	}
	for i := range c.Items {
		if item := &c.Items[i]; item.Kind == KindRule {
			item.ID = setupID(item.same, strconv.Itoa(item.nth), strconv.Itoa(many[item.same]))
			item.change.Item = item.ID
		}
	}
}

// settle moves what the user keeps out of the suggestions, and lists what they switched off.
func (c *cleaner) settle(changes []coding.SetupChange, others bool) {
	for i := range changes {
		change := &changes[i]
		project, isRead := c.projects[change.Project]
		if !isRead && change.Project != "" {
			if !others {
				continue
			}
			project = coding.RepositoryIn(change.Project)
		}
		done := SetupItem{
			ID: change.ID(), Kind: change.Kind, Agent: change.Agent, Name: nameOf(change), Project: project, State: change.State, At: change.At, change: *change,
		}
		switch change.State {
		case coding.SetupOff:
			if change.Edit.IsUndone() {
				continue // The user switched it on again in the file.
			}
			done.Says, done.Answers = wasOff(change), strings.Fields(change.Subject)
		case coding.SetupKept:
			if change.Kind == coding.KindSharedRules {
				done.Says = "Each agent keeps its own rules in this project, as you wanted."
				break
			}
			if change.Kind == coding.KindSharedSkills {
				done.Says = "Not all agents of this project have these skills, as you wanted."
				break
			}
			isIt := func(item SetupItem) bool { return item.same == change.Item }
			at := slices.IndexFunc(c.Items, isIt)
			if at < 0 {
				continue // It would be no suggestion any more.
			}
			done.Says, done.Reason = c.Items[at].Says, c.Items[at].Reason
			c.Items = slices.DeleteFunc(c.Items, isIt)
		default:
			continue
		}
		c.Done = append(c.Done, done)
	}
}

func wasOff(change *coding.SetupChange) string {
	file := fullPath(change.Edit.Target())
	switch change.Kind {
	case KindRule:
		return fmt.Sprintf("Continua took it out of %s on %s.", file, day(change.At))
	case KindAdvice:
		return fmt.Sprintf("Continua added it to %s on %s.", file, day(change.At))
	case coding.KindSharedSkills:
		return fmt.Sprintf("Continua gave them to all agents of the project in %s with links on %s.", fullPath(change.Project), day(change.At))
	case coding.KindSharedRules:
		return fmt.Sprintf("Continua wrote the rules for all agents of the project into %s on %s.", file, day(change.At))
	}
	return fmt.Sprintf("Continua switched it off in %s on %s.", file, day(change.At))
}

// howOff says what Continua changes. What it switches off stays where it is.
func howOff(item *agentsetup.Item, off *agentsetup.Edit) string {
	file := fullPath(off.Target())
	what := "server stays set up"
	if item.Kind == agentlog.Skill {
		what = "files of the skill stay"
	}
	where, isForAll := "", item.Kind == agentlog.MCPServer && item.Project == ""
	if isForAll {
		where = " in all your projects"
	}
	says := fmt.Sprintf("Continua switches it off in %s. The %s, and new sessions%s start without it.", file, what, where)
	if isForAll && item.Agent == agentlog.ClaudeCode {
		says += " A server with the same name in any other project is off then too."
	}
	if isForOne(item, off) {
		says += " It stays on in your other projects, because Continua does not know if they use it."
	}
	return says + inGit(off.Project, off.File)
}

// inGit says that others get the change too. The local settings are for one person.
func inGit(project, file string) string {
	if project == "" || strings.Contains(filepath.Base(file), ".local.") {
		return ""
	}
	if _, err := os.Stat(filepath.Join(project, ".git")); err != nil {
		return ""
	}
	return " The file belongs to the repository, so Git shows the change."
}

func byHand(item *agentsetup.Item) string {
	file := fullPath(item.File)
	switch {
	case item.ByHand == agentsetup.InMCPMenu:
		return "Type /mcp in Claude Code to switch it off, because Claude Code keeps this in its own file."
	case item.ByHand == agentsetup.InSkillsMenu:
		return "Type /skills in Claude Code to switch it off, because its folder has another name than the skill."
	case item.Agent == agentlog.Codex && item.Kind == agentlog.MCPServer:
		return "Write `enabled = false` for it in " + file + "."
	case item.Agent == agentlog.Codex:
		return "Switch it off in the settings of Codex, because Continua cannot change that file safely."
	default:
		return "Switch it off in the settings of Claude Code, because Continua cannot change that file safely."
	}
}

// shownFile is the path of a file as a person writes it: from the folder of the project, or from
// their home folder.
func shownFile(project, file string) string {
	if path, err := filepath.Rel(project, file); project != "" && err == nil && filepath.IsLocal(path) {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		if path, err := filepath.Rel(home, file); err == nil && filepath.IsLocal(path) {
			return filepath.Join("~", path)
		}
	}
	return file
}

// fullPath is the path of a file that a change is about. It says which one, because a person can have several copies of
// a project.
func fullPath(file string) string { return coding.Code(shownFile("", file)) }

// SetupAction is what the user wants to do with items of their setup.
type SetupAction string

// The actions.
const (
	SwitchOff SetupAction = "switch_off"
	Keep      SetupAction = "keep"
	BringBack SetupAction = "bring_back"
	// SwitchOffSkills has the names of skills, SwitchOffServers the ids of claims, and AddAdvice those of claims or
	// findings.
	SwitchOffSkills  SetupAction = "switch_off_skills"
	SwitchOffServers SetupAction = "switch_off_servers"
	AddAdvice        SetupAction = "add_advice"
)

// SetupResult is what became of one item. Problem is "" when it is done, and Change is then the id to
// bring it back.
//
// File is the one that changed, after SwitchOff.
type SetupResult struct{ ID, Name, Problem, Change, File string }

// ChangeSetup does the same with all these items. One that does not work stops no other one.
func ChangeSetup(ctx context.Context, db *coding.DB, scope *SetupScope, action SetupAction, ids []string) ([]SetupResult, error) {
	var once []string
	for _, id := range ids {
		if !slices.Contains(once, id) {
			once = append(once, id)
		}
	}
	switch action {
	case BringBack:
		return bringBack(ctx, db, once)
	case SwitchOffSkills:
		return switchOffSkills(ctx, db, scope, once)
	case SwitchOffServers:
		return switchOffServers(ctx, db, scope, once)
	case AddAdvice:
		return AddLines(ctx, db, scope, once, nil)
	}
	found, err := CleanUp(ctx, db, scope)
	if err != nil {
		return nil, err
	}
	results := make([]SetupResult, len(once))
	order := make([]int, len(once))
	for i, id := range once {
		order[i], results[i] = i, SetupResult{ID: id, Problem: "It is not there any more. Look again."}
	}
	// The last one first: a rule says which of several equal ones it is.
	place := func(i int) int {
		return slices.IndexFunc(found.Items, func(item SetupItem) bool { return item.ID == once[i] })
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(place(b), place(a)) })
	items := make([]*SetupItem, len(once))
	for i := range once {
		if at := place(i); at >= 0 {
			items[i] = &found.Items[at]
		}
	}
	changed := map[string]bool{} // The files of rules that went in this call.
	kept := map[string]string{}  // The change that keeps all equal rules.
	for _, i := range order {
		item := items[i]
		if item == nil {
			continue
		}
		if change := kept[item.same]; change != "" {
			results[i] = SetupResult{ID: once[i], Name: item.Name, Change: change}
			continue
		}
		change, err := item.do(ctx, db, action)
		if errors.Is(err, agentsetup.ErrChanged) && changed[item.change.Edit.File] {
			// The change before took the lines beside this one.
			now, lookErr := CleanUp(ctx, db, scope)
			if lookErr != nil {
				return results, lookErr
			}
			if at := slices.IndexFunc(now.Items, func(other SetupItem) bool { return other.same == item.same && other.nth == item.nth }); at >= 0 {
				item = &now.Items[at]
				change, err = item.do(ctx, db, action)
			}
		}
		if err == nil && action == SwitchOff && item.Kind == KindRule {
			changed[item.change.Edit.File] = true
		}
		if err == nil && action == Keep {
			kept[item.same] = change
		}
		results[i] = item.result(once[i], action, change, err)
	}
	return results, nil
}

func bringBack(ctx context.Context, db *coding.DB, ids []string) ([]SetupResult, error) {
	changes, err := db.SetupChanges(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]SetupResult, len(ids))
	for i, id := range ids {
		results[i] = SetupResult{ID: id, Problem: "Continua knows no such change. Look again."}
	}
	// The last one first: a rule can be a part of one that went after it.
	for at := range changes {
		change := &changes[at]
		id := change.ID()
		i := slices.Index(ids, id)
		if i < 0 {
			continue
		}
		results[i].Name, results[i].Problem = nameOf(change), "It is back already. Look again."
		if change.State == coding.SetupBack {
			continue
		}
		err := db.BringBack(ctx, id)
		if errors.Is(err, coding.ErrNotFound) {
			continue // Another request was faster.
		}
		results[i].Problem = whyNot(err)
		if err != nil && !errors.Is(err, agentsetup.ErrInside) && change.Kind == KindRule && change.Edit != nil {
			results[i].Problem += " These are its lines:\n" + strings.TrimRight(change.Edit.Lines, "\n")
		}
	}
	return results, nil
}

func (i *SetupItem) do(ctx context.Context, db *coding.DB, action SetupAction) (change string, err error) {
	switch {
	case action == Keep:
		return db.KeepSetup(ctx, &coding.SetupChange{Item: i.same, Agent: i.Agent, Kind: i.Kind, Name: i.Name, Project: i.Project.Path})
	case i.change.Edit == nil:
		return "", errByHand
	default:
		return db.SwitchOff(ctx, &i.change)
	}
}

// result says what became of the item.
func (i *SetupItem) result(id string, action SetupAction, change string, err error) SetupResult {
	result := SetupResult{ID: id, Name: i.Name, Problem: whyNot(err), Change: change}
	if err == nil && action == SwitchOff {
		result.File = i.File()
	}
	return result
}

// File is the one that a change of Continua is in, or "" when there is none.
func (i *SetupItem) File() string {
	if i.change.Edit == nil {
		return ""
	}
	return i.change.Edit.Target()
}

var errByHand = errors.New("only the user can switch it off")

// whyNot says why something was not done, or returns "" without an error.
func whyNot(err error) string {
	var path *fs.PathError
	var link *os.LinkError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errByHand):
		return "Continua does not change the file that has it."
	case errors.Is(err, agentsetup.ErrInside):
		return "It is a part of another rule that is switched off too. Bring back that one first."
	case errors.Is(err, agentsetup.ErrAlready):
		return "It is off already."
	case errors.Is(err, agentsetup.ErrLater):
		return "A later change is in the same files. Undo that one first."
	case errors.Is(err, agentsetup.ErrChanged):
		return "The file has other text there now, so Continua changed nothing."
	case errors.Is(err, agentsetup.ErrOutside):
		return "The file is a link to another place, so Continua changed nothing."
	case errors.Is(err, agentsetup.ErrUnknownForm):
		return "Continua cannot change the file safely, so it changed nothing."
	case errors.Is(err, fs.ErrNotExist):
		return "The file is not there any more."
	case errors.As(err, &path):
		return "Continua may not write the file: " + path.Err.Error() + "."
	case errors.As(err, &link):
		return "Continua may not write the file: " + link.Err.Error() + "."
	}
	slog.Error("coding_setup_change_failed", "err", err)
	return "Continua had an error with this one. Look again if it is switched off, and try once more."
}
