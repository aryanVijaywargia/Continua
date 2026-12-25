package answers

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// SkillGroup is what the user can do with a skill, as in the contract.
type SkillGroup string

// The groups, in the order in which a list has them.
const (
	SkillFix        SkillGroup = "fix"
	SkillTryWithout SkillGroup = "try_without"
	SkillWorthATest SkillGroup = "worth_a_test"
	SkillFine       SkillGroup = "fine"
)

var skillGroups = []SkillGroup{SkillFix, SkillTryWithout, SkillWorthATest, SkillFine}

// The kinds of a SkillFact, as in the contract.
const (
	SkillGone          = "gone"
	SkillCommandFails  = "command_fails"
	SkillOnlyName      = "only_name"
	SkillNoDescription = "no_description"
	SkillUnused        = "unused"
	SkillNoResult      = "not_tested"
	SkillUserStarts    = "user_starts"
	SkillKept          = "kept"
	SkillTooEarly      = "too_early"
	SkillNotOpened     = "not_opened"
	SkillInUse         = "in_use"
	SkillHelps         = "test_helps"
	SkillHurts         = "test_hurts"
	SkillNotNeeded     = "test_not_needed"
	SkillCantTell      = "test_cant_tell"
)

const (
	// testSessions is in how many sessions an agent opened a skill itself until it is worth a test, and
	// testLately is how long ago the last one can be.
	testSessions = 5
	testLately   = 30 * 24 * time.Hour
	// enoughSessions is how many sessions have to list a skill before its count says something.
	enoughSessions = 20
	// roomSkills is how many skills without a description show that the list of an agent is too long.
	roomSkills = 3
)

// SkillFact is one sentence about a skill, with what to do about it.
type SkillFact struct {
	Kind  string
	Agent agentlog.Agent
	Says  string
	// Do is "" when there is nothing to do.
	Do    string
	Proof []coding.Proof
}

// SkillAdvice is a skill with what the user can do with it. A skill that several agents have is one.
type SkillAdvice struct {
	Name  string
	Group SkillGroup
	// Facts has the one that decides about the group first.
	Facts []SkillFact
	// Seen has what the sessions of each agent say. It is empty for a skill that no session had.
	Seen []coding.SkillSeen
	// Files says where it is. A skill of a plugin has none.
	Files []string
	// Origin says where it comes from. It is nil when neither a file nor a plugin with it is there any more.
	Origin *SkillOrigin
	// HiddenUse is true when something loads it in one of the projects that no session shows, so that no count
	// says that nobody uses it.
	HiddenUse bool
	// StartTokens is about how many tokens it takes at the start of each session. It is 0 for a skill of a
	// plugin, whose text is not read, and for one that only the user can start.
	StartTokens int
	// CleanUp is true when the clean-up can switch it off.
	CleanUp bool
	// OffFiles are those that SwitchOffSkills changes, for all agents and projects that have it.
	OffFiles []string
	// Tests has the names of its tests. CanTest is false when Continua can't test it yet, such as a skill of a plugin.
	Tests   []string
	CanTest bool

	// wantsOnlyName is true when the user took the description out of the list.
	wantsOnlyName bool
}

// SkillOrigin is the place of a skill: a plugin, the folder of a project, or the user's own setup when both
// are empty.
type SkillOrigin struct {
	Plugin string
	// Projects has one project, or several when each has a skill with this name.
	Projects []coding.Repository
}

// SkillList is the answer to what to do with all skills.
type SkillList struct {
	// Notes are about the list of an agent as a whole.
	Notes  []SkillFact
	Skills []SkillAdvice
	// BuiltIn has the names of the skills that come with the agents and the Claude app. They have no file, so there is
	// nothing to do with them. Off has those that the user switched off.
	BuiltIn, Off []string
	// OtherTests has the names of the tests of skills that are not in Skills, such as one that is switched off.
	OtherTests []string
}

// Skills says what to do with each skill of the user and of these projects. It compares the files of the
// skills with what the sessions show, over all the time that is stored, and stores nothing. Only a test says
// how good a skill is, because no session can show that.
func Skills(ctx context.Context, db *coding.DB, scope *SetupScope, filter *coding.Filter, now time.Time) (*SkillList, error) {
	list, _, err := skillsWithFiles(ctx, db, scope, filter, now)
	return list, err
}

// skillsWithFiles is Skills that also returns the files of each skill.
func skillsWithFiles(ctx context.Context, db *coding.DB, scope *SetupScope, filter *coding.Filter, now time.Time) (*SkillList, map[skillOf][]*agentsetup.Item, error) {
	var seen []coding.SkillSeen
	var reads errgroup.Group
	reads.Go(func() (err error) { seen, err = db.SkillsSeen(ctx, filter); return err })
	setup, err := cleanUp(ctx, db, scope, agentsetup.ReadSkills)
	if err := cmp.Or(err, reads.Wait()); err != nil {
		return nil, nil, err
	}
	a := adviser{now: now, filter: filter, projects: setup.projects, byName: map[string]*SkillAdvice{}, loadsUnseen: setup.setup.LoadsUnseen}
	files := map[skillOf][]*agentsetup.Item{}
	for i := range setup.setup.Items {
		item := &setup.setup.Items[i]
		if item.Kind != agentlog.Skill || !a.isPicked(item.Agent) {
			continue
		}
		files[skillOf{item.Agent, item.Name}] = append(files[skillOf{item.Agent, item.Name}], item)
	}
	for i := range setup.setup.Commands {
		if item := &setup.setup.Commands[i]; a.isPicked(item.Agent) {
			files[skillOf{item.Agent, item.Name}] = append(files[skillOf{item.Agent, item.Name}], item)
		}
	}
	known := map[skillOf]bool{}
	for i := range seen {
		s := &seen[i]
		of := files[skillOf{s.Agent, s.Name}]
		known[skillOf{s.Agent, s.Name}] = true
		plugin := setup.setup.PluginOf(agentlog.Skill, s.Name)
		isOff := s.Agent == agentlog.ClaudeCode && plugin != nil && plugin.IsOff ||
			len(of) > 0 && !slices.ContainsFunc(of, func(item *agentsetup.Item) bool { return !item.IsOff })
		switch {
		case isOff:
			a.Off = append(a.Off, s.Name)
		case len(of) == 0 && !s.Lately: // It is gone.
		case s.BuiltIn && len(of) == 0:
			a.BuiltIn = append(a.BuiltIn, s.Name)
		default:
			a.skill(s, of)
		}
	}
	for i := range setup.setup.Items {
		item := &setup.setup.Items[i]
		if key := (skillOf{item.Agent, item.Name}); !known[key] && !item.IsOff && len(files[key]) > 0 {
			known[key] = true
			a.skill(&coding.SkillSeen{Agent: item.Agent, Name: item.Name}, files[key])
		}
	}
	for i := range setup.setup.Items {
		item := &setup.setup.Items[i]
		advice := a.byName[item.Name]
		if advice == nil || item.Kind != agentlog.Skill || item.IsOff || item.Off == nil || item.Off.Try() != nil {
			continue
		}
		if file := item.Off.Target(); !slices.Contains(advice.OffFiles, file) {
			advice.OffFiles = append(advice.OffFiles, file)
		}
	}
	a.settle(&setup.Cleaning)
	if err := a.tests(scope, files); err != nil {
		return nil, nil, err
	}
	a.notes()
	a.origins(files, setup.setup)
	return a.list(), files, nil
}

type skillOf struct {
	agent agentlog.Agent
	name  string
}

type adviser struct {
	SkillList
	now    time.Time
	filter *coding.Filter
	// projects has them by their folder.
	projects map[string]coding.Repository
	byName   map[string]*SkillAdvice
	// loadsUnseen is LoadsUnseen of the setup.
	loadsUnseen func(*agentsetup.Item) bool
}

// origins says where each skill comes from. The user's own skill goes before that of a project, because all
// projects have it.
func (a *adviser) origins(files map[skillOf][]*agentsetup.Item, setup *agentsetup.Setup) {
	for name, advice := range a.byName {
		var projects []coding.Repository
		isUsers := false
		for of, items := range files {
			if of.name != name {
				continue
			}
			for _, item := range items {
				switch project := a.projects[item.Project]; {
				case item.IsOff:
				case item.Project == "":
					isUsers = true
				case !slices.ContainsFunc(projects, func(p coding.Repository) bool { return p.ID == project.ID }): //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
					projects = append(projects, project)
				}
			}
		}
		plugin, _, isNamedSo := strings.Cut(name, ":")
		switch {
		case isUsers:
			advice.Origin = &SkillOrigin{}
		case len(projects) > 0:
			advice.Origin = &SkillOrigin{Projects: projects}
		case isNamedSo && slices.ContainsFunc(setup.Plugins, func(p agentsetup.Plugin) bool { return p.Name == plugin }): //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			// No file is listed for a plugin, but its name is always in front. A command of a subfolder has one there too.
			advice.Origin = &SkillOrigin{Plugin: plugin}
		}
	}
}

// placeOf returns the words for a project. With only one project everybody knows which one it is.
func (a *adviser) placeOf(project string) string {
	if len(a.projects) < 2 {
		return "this project"
	}
	of := a.projects[project]
	return "the project " + command(filepath.Join(of.Parent, of.Name))
}

func (a *adviser) of(name string) *SkillAdvice {
	if a.byName[name] == nil {
		a.byName[name] = &SkillAdvice{Name: name}
	}
	return a.byName[name]
}

// fileOf returns the path of a skill in a form that an agent in any folder can open.
func fileOf(item *agentsetup.Item) string { return shownFile("", item.File) }

// skill adds what the sessions and the files of one agent say about a skill.
func (a *adviser) skill(seen *coding.SkillSeen, files []*agentsetup.Item) {
	advice := a.of(seen.Name)
	if seen.Listed > 0 {
		advice.Seen = append(advice.Seen, *seen)
	}
	add := func(kind, says, do string, proof ...coding.Proof) {
		if slices.ContainsFunc(advice.Facts, func(f SkillFact) bool { return f.Agent == seen.Agent && f.Says == says && f.Do == do }) {
			return // Two files can have the same fault.
		}
		advice.Facts = append(advice.Facts, SkillFact{Kind: kind, Agent: seen.Agent, Says: says, Do: do, Proof: proof})
	}
	var commands []coding.SkillCommand
	onlyUser, onlyNameWanted, described, behindComment := len(files) > 0, false, len(files) == 0, ""
	for _, item := range files {
		if item.IsOff {
			continue
		}
		for _, c := range item.Skill.Commands {
			commands = append(commands, coding.SkillCommand{Text: c.Text, Project: a.projects[item.Project].ID, File: fileOf(item), MayBeThere: c.MayBeThere})
		}
	}
	failures := seen.Fails(commands, a.now)
	for i := range failures {
		failure := &failures[i]
		add(SkillCommandFails, fmt.Sprintf("It says to run %s. That failed in %s, the last time on %s: %s.",
			command(failure.Text), sessions(failure.Sessions), day(failure.Last), classWords[failure.Class]),
			fmt.Sprintf("Correct the command in %s, or ask your agent to do it.", command(failure.File)), failure.Proof...)
	}
	for _, item := range files {
		if item.IsOff {
			continue
		}
		skill, where := item.Skill, fileOf(item)
		advice.StartTokens = max(advice.StartTokens, startTokens(item, seen))
		project := a.placeOf(item.Project)
		onlyUser, onlyNameWanted = onlyUser && skill.OnlyUser, onlyNameWanted || skill.OnlyName
		described = described || skill.Description != ""
		if skill.BehindComment {
			behindComment = where
		}
		if !slices.Contains(advice.Files, where) {
			advice.Files = append(advice.Files, where)
		}
		seesText := seen.Listed == 0 || seen.Described > 0 // Else onlyName says it.
		if skill.OnlyComment && seesText && !skill.OnlyUser && !skill.OnlyName && item.Agent == agentlog.ClaudeCode {
			says := "It has no description, and its text begins with a comment. So the agent sees only that comment and cannot know when to open it."
			do := fmt.Sprintf("Write a `description` at the start of %s that says in one sentence when to use it. When only you start it, write `disable-model-invocation: true` there.", command(where))
			if skill.BehindComment {
				says = "It has a description, but a comment stands before it. So the agent sees only that comment and cannot know when to open it."
				do = moveComment(where)
			}
			add(SkillNoDescription, says, do)
		}
		for _, gone := range skill.Gone {
			if slices.ContainsFunc(failures, func(f coding.SkillFailure) bool {
				return strings.HasPrefix(f.Text, gone.What) && f.Project == a.projects[item.Project].ID
			}) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
				continue // That says more.
			}
			says := fmt.Sprintf("It names %s in line %d, which %s does not have any more.", command(gone.What), gone.Line, project)
			if gone.InSkill {
				says = fmt.Sprintf("It sends the agent to the file %s in line %d, and that file is not there.", command(gone.What), gone.Line)
			}
			add(SkillGone, says, fmt.Sprintf("Correct line %d of %s, or ask your agent to do it.", gone.Line, command(where)))
		}
	}
	loadsUnseen := slices.ContainsFunc(files, func(item *agentsetup.Item) bool { return !item.IsOff && a.loadsUnseen(item) })
	advice.HiddenUse = advice.HiddenUse || loadsUnseen
	advice.wantsOnlyName = advice.wantsOnlyName || onlyNameWanted
	if !onlyNameWanted && !onlyUser && seen.Agent == agentlog.ClaudeCode {
		a.onlyName(seen, described, behindComment, add)
	}
	switch {
	case onlyUser:
		add(SkillUserStarts, "Only you can start it, because its settings keep the agent from it.", "")
	case seen.Listed == 0:
		add(SkillTooEarly, a.nobodyHadIt(), "")
	case seen.ByAgent >= testSessions && a.now.Sub(seen.LastOpened) < testLately:
		add(SkillNoResult, fmt.Sprintf("The agent opened it itself in %d of %s. That does not show whether it helps.", seen.ByAgent, sessions(seen.Listed)), "")
	case seen.ByUser > 0 && seen.ByUser >= seen.ByAgent:
		add(SkillUserStarts, fmt.Sprintf("You started it yourself in %s.", sessions(seen.ByUser)), "")
	case seen.Opened > 0:
		add(SkillInUse, fmt.Sprintf("It was opened in %d of %s. That can be right for a skill that few tasks need.", seen.Opened, sessions(seen.Listed)), "")
	case seen.Listed < enoughSessions:
		add(SkillTooEarly, fmt.Sprintf("Nobody opened it yet, but only %s had it. That is too few to say something.", sessions(seen.Listed)), "")
	case loadsUnseen:
		add(SkillNotOpened, fmt.Sprintf("Nobody opened it in %s, but a hook, a subagent or your instructions can load it, and no session shows that.", sessions(seen.Listed)), "")
	default:
		add(SkillNotOpened, fmt.Sprintf("Nobody opened it in %s since %s. Agents can overlook a skill, so that does not make it a bad one.", sessions(seen.Listed), day(seen.FirstListed)), "")
	}
}

// startTokens is about how much of a skill the agent reads before it opens one: the name and the
// description, or only the name when the user wants that or the last sessions had no more.
func startTokens(item *agentsetup.Item, seen *coding.SkillSeen) int {
	bytes := len(item.Name)
	switch skill := item.Skill; {
	case skill.OnlyUser:
		return 0
	case !skill.OnlyName && !slices.ContainsFunc(seen.OnlyName, func(only coding.OnlyName) bool { return only.Model == "" }):
		bytes += len(skill.Description)
	}
	return (bytes + bytesPerToken - 1) / bytesPerToken
}

// nobodyHadIt is about a skill in no session of the filter. Other sessions can have it.
func (a *adviser) nobodyHadIt() string {
	switch {
	case len(a.filter.Projects) == 1 && len(a.filter.Machines) == 0:
		return "No session of this project had it."
	case len(a.filter.Projects)+len(a.filter.Machines) > 0:
		return "No session that you are looking at had it."
	default:
		return "No session that Continua knows had it."
	}
}

// onlyName says since when Claude Code leaves the description of a skill out. Codex does that with all of
// them, so there it is nothing to repair.
func (a *adviser) onlyName(seen *coding.SkillSeen, described bool, behindComment string, add func(kind, says, do string, proof ...coding.Proof)) {
	for _, only := range seen.OnlyName {
		on := ""
		if only.Model != "" {
			on = " with " + command(only.Model)
		}
		switch {
		case !described && seen.Described == 0 && behindComment != "":
			add(SkillNoDescription, fmt.Sprintf("It has a description, but a comment stands before it. So the agent saw only its name in the last %s%s and cannot know when to open it.", sessions(only.Sessions), on),
				moveComment(behindComment))
		case !described && seen.Described == 0: // Else the agent took another part of the text for it.
			add(SkillNoDescription, fmt.Sprintf("It has no description, so the agent saw only its name in the last %s%s and cannot know when to open it.", sessions(only.Sessions), on),
				"Write in its `description` in one sentence when to use it.")
		case only.OpenedBefore > 0:
			add(SkillOnlyName, fmt.Sprintf("Since %s the agent sees only its name%s, in %s so far. Before that it saw the description, and opened the skill in %s.",
				day(only.Since), on, sessions(only.Sessions), sessions(only.OpenedBefore)), makeRoom)
		}
	}
}

func moveComment(file string) string {
	return fmt.Sprintf("Move the comment at the start of %s below the part with the description.", command(file))
}

const makeRoom = "Claude Code leaves out the descriptions of the skills that you use least when the list gets too long. Switch off skills that you do not need, or make long descriptions shorter."

func (a *adviser) isPicked(agent agentlog.Agent) bool {
	return len(a.filter.Agents) == 0 || slices.Contains(a.filter.Agents, agent)
}

// settle takes the answer to what no session used from the clean-up, so that both say the same.
func (a *adviser) settle(cleaning *Cleaning) {
	for i := range cleaning.Items {
		item := &cleaning.Items[i]
		if item.Reason != SetupUnused {
			continue
		}
		do := cmp.Or(item.ByHand, "Switch it off and see if you miss it. One click brings it back. Agents can also overlook a skill that would help, so keep it when you know what it is for.")
		if item.Kind == KindPlugin {
			do = cmp.Or(item.ByHand, "Switch the whole plugin off and see if you miss it. One click brings it back.")
		}
		for _, advice := range a.about(item) {
			has := func(f SkillFact) bool { return f.Agent == item.Agent && f.Kind == SkillUnused }
			if slices.ContainsFunc(advice.Facts, has) {
				continue // The same skill can go from several projects.
			}
			advice.CleanUp = advice.CleanUp || item.Change != ""
			advice.replace(&SkillFact{Kind: SkillUnused, Agent: item.Agent, Says: item.Says, Do: do})
		}
	}
	for i := range cleaning.Done {
		item := &cleaning.Done[i]
		if item.State != coding.SetupKept {
			continue
		}
		says := "No session used it, and you said that you keep it."
		if item.Kind == KindPlugin {
			says = fmt.Sprintf("No session used the plugin %s, and you said that you keep it.", command(item.Name))
		}
		for _, advice := range a.about(item) {
			advice.replace(&SkillFact{Kind: SkillKept, Agent: item.Agent, Says: says})
		}
	}
}

// about returns the skills that a part of the clean-up is about: one, or all those of a plugin. A skill that
// something loads in another project keeps the sentence about that.
func (a *adviser) about(item *SetupItem) (skills []*SkillAdvice) {
	for name, advice := range a.byName {
		isIt := item.Kind == string(agentlog.Skill) && name == item.Name ||
			item.Kind == KindPlugin && agentsetup.IsOfPlugin(item.Name, agentlog.Skill, name)
		if isIt && !advice.HiddenUse && a.isPicked(item.Agent) && slices.ContainsFunc(advice.Facts, func(f SkillFact) bool { return f.Agent == item.Agent }) {
			skills = append(skills, advice)
		}
	}
	return skills
}

// replace puts a fact in the place of what the counts alone say about the same agent.
func (s *SkillAdvice) replace(fact *SkillFact) {
	s.Facts = append(slices.DeleteFunc(s.Facts, func(f SkillFact) bool {
		return f.Agent == fact.Agent && (f.Kind == SkillNotOpened || f.Kind == SkillTooEarly)
	}), *fact)
}

// notes says what is so for the list of an agent as a whole.
func (a *adviser) notes() {
	listed, onlyName := map[agentlog.Agent]int{}, map[agentlog.Agent]int{}
	for _, advice := range a.byName {
		for i := range advice.Seen {
			seen := &advice.Seen[i]
			listed[seen.Agent]++
			if len(seen.OnlyName) == 0 || seen.OnlyName[0].Model != "" || advice.wantsOnlyName {
				continue
			}
			onlyName[seen.Agent]++
		}
	}
	if n := onlyName[agentlog.ClaudeCode]; n >= roomSkills {
		a.Notes = append(a.Notes, SkillFact{
			Kind: SkillOnlyName, Agent: agentlog.ClaudeCode, Do: makeRoom,
			Says: fmt.Sprintf("Claude Code shows the agent only the name of %d of your %s, without the description that says when to use them.", n, counted(listed[agentlog.ClaudeCode], "skill")),
		})
	}
	// A new skill is not counted yet, so no number is right here.
	if n, all := onlyName[agentlog.Codex], listed[agentlog.Codex]; 2*n > all {
		which := "your skills"
		if n < all {
			which = "most of your skills"
		}
		a.Notes = append(a.Notes, SkillFact{
			Kind: SkillOnlyName, Agent: agentlog.Codex, Do: "Give a skill for Codex a name that says when to use it, such as `write-release-notes`.",
			Says: fmt.Sprintf("Codex shows the agent only the names of %s. It sees a description after it opened the skill.", which),
		})
	}
}

// groupOf returns the group for each kind of fact.
var groupOf = map[string]SkillGroup{
	SkillUnused: SkillTryWithout, SkillGone: SkillFix, SkillCommandFails: SkillFix, SkillOnlyName: SkillFix, SkillNoDescription: SkillFix,
	SkillNoResult: SkillWorthATest, SkillHurts: SkillTryWithout, SkillNotNeeded: SkillTryWithout,
}

// list gives each skill its group. A skill that nobody uses does not need a repair. One that another agent
// uses, or that helps another model, is no skill to try without.
func (a *adviser) list() *SkillList {
	for _, advice := range a.byName {
		isUsed := slices.ContainsFunc(advice.Seen, func(s coding.SkillSeen) bool { return s.Opened > 0 })  //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		helps := slices.ContainsFunc(advice.Facts, func(f SkillFact) bool { return f.Kind == SkillHelps }) //nolint:gocritic // As above.
		order := []SkillGroup{SkillTryWithout, SkillFix, SkillWorthATest, SkillFine}
		if isUsed {
			order = skillGroups
		}
		rank := func(f SkillFact) int {
			if isUsed && f.Kind == SkillUnused || helps && (f.Kind == SkillHurts || f.Kind == SkillNotNeeded) {
				return slices.Index(order, SkillFine)
			}
			return slices.Index(order, cmp.Or(groupOf[f.Kind], SkillFine))
		}
		slices.SortStableFunc(advice.Facts, func(x, y SkillFact) int { return cmp.Compare(rank(x), rank(y)) })
		advice.Group = order[rank(advice.Facts[0])]
		a.Skills = append(a.Skills, *advice)
	}
	slices.SortFunc(a.Skills, func(x, y SkillAdvice) int {
		return cmp.Or(cmp.Compare(slices.Index(skillGroups, x.Group), slices.Index(skillGroups, y.Group)), cmp.Compare(y.opened(), x.opened()), cmp.Compare(x.Name, y.Name))
	})
	return &a.SkillList
}

func (s *SkillAdvice) opened() (n int) {
	for i := range s.Seen {
		n += s.Seen[i].Opened
	}
	return n
}

// MissedOpenings looks for prompts of the last weeks that a skill was maybe made for. looked is how many
// prompts it compared.
func MissedOpenings(ctx context.Context, db *coding.DB, scope *SetupScope, name string, filter *coding.Filter, limit int, now time.Time) (missed []coding.Missed, looked int, err error) {
	folders := make([]string, len(scope.Projects))
	for i := range scope.Projects {
		folders[i] = scope.Projects[i].Path
	}
	description := ""
	for _, item := range agentsetup.ReadItems(scope.Places, folders).Items { //nolint:gocritic // rangeValCopy: a few items.
		if item.Kind == agentlog.Skill && item.Name == name {
			description = cmp.Or(description, item.Skill.Description)
		}
	}
	return db.MissedOpenings(ctx, name, description, filter, limit, now)
}
