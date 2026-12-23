package coding

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

const (
	// onlyNameSessions is in how many sessions in a row an agent saw only the name of a skill until
	// Continua says so. One session with a small model can have less room for the list.
	onlyNameSessions = 5
	// skillFailures is in how many sessions a command of a skill has to fail.
	skillFailures = 2
)

// SkillSeen is what the sessions say about a skill of one agent.
type SkillSeen struct {
	Agent agentlog.Agent
	Name  string
	// BuiltIn is true for a skill that comes with the agent.
	BuiltIn bool
	// Listed counts the sessions that could use it, and Opened those that did: the user started it in
	// ByUser of them, and the agent opened it itself in ByAgent. For a few, nothing says who it was.
	Listed, Opened, ByUser, ByAgent int
	// Described counts the listed sessions in which the agent saw the description.
	Described int
	// Lately is true when one of the last sessions of the agent had it.
	Lately                              bool
	FirstListed, LastListed, LastOpened time.Time
	// OnlyName has the time since which the agent sees no description of it: for all models, or for
	// some of them.
	OnlyName []OnlyName
	// Models has the model with the most sessions first.
	Models []SkillOnModel

	ran []*run
}

// OnlyName says that an agent saw only the name of a skill in each of its last sessions.
type OnlyName struct {
	// Model is "" for all of them.
	Model    string
	Since    time.Time
	Sessions int
	// OpenedBefore is in how many sessions the agent opened it itself while it saw the description.
	OpenedBefore int
}

// SkillOnModel counts the sessions of a skill in which this model did most of the work.
type SkillOnModel struct {
	Model            string
	Sessions, Opened int
}

// skillIn is a skill in one session.
type skillIn struct {
	session *Session
	model   string
	// described is -1 when the history does not say it.
	described       int64
	opened          bool
	byUser, byAgent bool
}

// SkillsSeen says for each skill of each agent how the sessions that the filter picks had it. The
// period of the filter does not count.
func (db *DB) SkillsSeen(ctx context.Context, filter *Filter) ([]SkillSeen, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	picked := map[int64]*Session{}
	last := map[agentlog.Agent][]*Session{}
	for i := range all {
		if s := &all[i]; filter.hasProject(s) && filter.hasAgent(s) && filter.hasMachine(s) {
			picked[s.row.ID] = s
			last[s.Agent] = append(last[s.Agent], s)
		}
	}
	rows, err := db.readSkillRows(ctx)
	if err != nil {
		return nil, err
	}
	models := mainModels(rows.models)
	plugins := pluginSkillsOf(picked, rows.listed)
	found := map[extensionOf]map[int64]*skillIn{}
	in := func(s *Session, name string) *skillIn {
		key := extensionOf{s.Agent, extensionKey{agentlog.Skill, name}}
		if found[key] == nil {
			found[key] = map[int64]*skillIn{}
		}
		if found[key][s.row.ID] == nil {
			found[key][s.row.ID] = &skillIn{session: s, model: models[s.row.ID].Model, described: -1}
		}
		return found[key][s.row.ID]
	}
	type listed struct {
		session int64
		name    string
	}
	isListed := map[listed]bool{}
	for _, row := range rows.listed {
		if s := picked[row.Session]; s != nil && agentlog.ExtensionKind(row.Kind) == agentlog.Skill {
			in(s, row.Name).described = row.Described
			isListed[listed{row.Session, row.Name}] = true
		}
	}
	// A history can have only the name of the folder of a skill. When that can be the skill of a plugin,
	// both count as opened, unless the session had only the other one.
	names := func(s *Session, name string) []string {
		all := []string{name}
		for _, plugin := range plugins[extensionOf{s.Agent, extensionKey{agentlog.Skill, name}}] {
			if isListed[listed{s.row.ID, plugin}] || !isListed[listed{s.row.ID, name}] {
				all = append(all, plugin)
			}
		}
		return all
	}
	opened := map[extensionOf]time.Time{}
	open := func(s *Session, name string, at time.Time) (skills []*skillIn) {
		for _, name := range names(s, name) {
			skill := in(s, name)
			skill.opened = true
			skills = append(skills, skill)
			if key := (extensionOf{s.Agent, extensionKey{agentlog.Skill, name}}); at.After(opened[key]) {
				opened[key] = at
			}
		}
		return skills
	}
	for _, row := range rows.openings {
		if s := picked[row.Session]; s != nil {
			for _, skill := range open(s, deref(row.Skill), timeOf(row.StartedAt)) {
				byUser := agentlog.Kind(row.Kind) == agentlog.Answer
				skill.byUser, skill.byAgent = skill.byUser || byUser, skill.byAgent || !byUser
			}
		}
	}
	for _, row := range rows.invoked {
		if s := picked[row.Session]; s != nil {
			open(s, row.Name, timeOf(row.LastAt))
		}
	}
	ran := map[extensionOf][]*run{}
	for i := range rows.commands {
		row := &rows.commands[i]
		if s := picked[row.Session]; s != nil {
			r := &run{
				session: s, source: row.Source, request: row.Request, at: timeOf(row.StartedAt), mark: agentlog.Mark(deref(row.Mark)),
				ref:  StepRef{ID: publicID(row.Source, row.Seq), SessionID: s.ID, SubagentID: row.SubagentID, Seq: row.Seq},
				text: row.Command, class: shell.ErrorClass(deref(row.ErrorClass)),
			}
			for _, name := range names(s, deref(row.Skill)) {
				key := extensionOf{s.Agent, extensionKey{agentlog.Skill, name}}
				ran[key] = append(ran[key], r)
			}
		}
	}
	skills := make([]SkillSeen, 0, len(found))
	for key, sessions := range found {
		skill := seen(slices.Collect(maps.Values(sessions)))
		skill.Agent, skill.Name, skill.BuiltIn, skill.LastOpened, skill.ran = key.agent, key.name, key.isBuiltIn(), opened[key], ran[key]
		// The last sessions come first.
		skill.Lately = slices.ContainsFunc(last[key.agent][:min(lateSessions, len(last[key.agent]))], func(s *Session) bool { return sessions[s.row.ID] != nil })
		skills = append(skills, skill)
	}
	slices.SortFunc(skills, func(a, b SkillSeen) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Agent, b.Agent)) })
	return skills, nil
}

type skillRows struct {
	listed   []codingsqlite.ListListedRow
	openings []codingsqlite.ListSkillOpeningsRow
	invoked  []codingsqlite.ListInvokedSkillsRow
	models   []codingsqlite.ListModelOutputRow
	commands []codingsqlite.ListCommandsAfterSkillsRow
}

func (db *DB) readSkillRows(ctx context.Context) (*skillRows, error) {
	rows := &skillRows{}
	var reads errgroup.Group
	reads.Go(func() (err error) { rows.listed, err = db.q.ListListed(ctx); return err })
	reads.Go(func() (err error) { rows.openings, err = db.q.ListSkillOpenings(ctx); return err })
	reads.Go(func() (err error) { rows.invoked, err = db.q.ListInvokedSkills(ctx); return err })
	reads.Go(func() (err error) { rows.models, err = db.q.ListModelOutput(ctx); return err })
	reads.Go(func() (err error) { rows.commands, err = db.q.ListCommandsAfterSkills(ctx); return err })
	if err := reads.Wait(); err != nil {
		return nil, fmt.Errorf("read what the sessions say about skills: %w", err)
	}
	return rows, nil
}

// mainModels returns the model that wrote the most in each session. The subagents of a session can have
// another one, and a session must not count for both.
func mainModels(rows []codingsqlite.ListModelOutputRow) map[int64]codingsqlite.ListModelOutputRow {
	most := map[int64]codingsqlite.ListModelOutputRow{}
	for _, row := range rows {
		if before, ok := most[row.Session]; !ok || row.OutputTokens > before.OutputTokens {
			most[row.Session] = row
		}
	}
	return most
}

// seen counts the sessions of one skill.
func seen(sessions []*skillIn) (skill SkillSeen) {
	slices.SortFunc(sessions, func(a, b *skillIn) int {
		return cmp.Or(a.session.StartedAt.Compare(b.session.StartedAt), cmp.Compare(a.session.ID, b.session.ID))
	})
	skill.Listed = len(sessions)
	skill.FirstListed, skill.LastListed = sessions[0].session.StartedAt, sessions[len(sessions)-1].session.StartedAt
	byModel := map[string][]*skillIn{}
	for _, one := range sessions {
		skill.Opened += int(flag(one.opened))
		skill.ByUser += int(flag(one.byUser))
		skill.ByAgent += int(flag(one.byAgent))
		skill.Described += int(flag(one.described == 1))
		if one.model != "" {
			byModel[one.model] = append(byModel[one.model], one)
		}
	}
	for model, of := range byModel {
		on := SkillOnModel{Model: model, Sessions: len(of)}
		for _, one := range of {
			on.Opened += int(flag(one.opened))
		}
		skill.Models = append(skill.Models, on)
	}
	slices.SortFunc(skill.Models, func(a, b SkillOnModel) int {
		return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Model, b.Model))
	})
	if only := lastOnlyName(sessions); only != nil {
		skill.OnlyName = []OnlyName{*only}
		return skill
	}
	for _, on := range skill.Models {
		of := byModel[on.Model]
		isOld := skill.LastListed.Sub(of[len(of)-1].session.StartedAt) > quietFor
		if only := lastOnlyName(of); only != nil && len(byModel) > 1 && !isOld {
			only.Model = on.Model
			skill.OnlyName = append(skill.OnlyName, *only)
		}
	}
	return skill
}

// lastOnlyName looks at the last sessions, or returns nil when the agent saw the description in one of them.
func lastOnlyName(sessions []*skillIn) *OnlyName {
	known := slices.DeleteFunc(slices.Clone(sessions), func(one *skillIn) bool { return one.described < 0 })
	first := len(known)
	for first > 0 && known[first-1].described == 0 {
		first--
	}
	if len(known)-first < onlyNameSessions {
		return nil
	}
	only := &OnlyName{Since: known[first].session.StartedAt, Sessions: len(known) - first}
	for _, one := range known[:first] {
		only.OpenedBefore += int(flag(one.byAgent && one.described == 1))
	}
	return only
}

// SkillFailure is a command that a skill says to run, and that fails.
type SkillFailure struct {
	// Line is the command as the skill has it.
	Line     string
	Class    shell.ErrorClass
	Sessions int
	Last     time.Time
	// Proof has the last sessions first.
	Proof []Proof
}

// Fails returns which of these commands, that the text of the skill has, did not work after the skill
// was opened. Each has to fail as a command and not as a check, in more than one session, and also the
// last time that it ran.
func (s *SkillSeen) Fails(lines []string) (failures []SkillFailure) {
	for _, line := range lines {
		var runs []*run
		for _, r := range s.ran {
			if isLine(r.text, line) && !slices.ContainsFunc(runs, func(other *run) bool { return other.ref == r.ref }) {
				runs = append(runs, r)
			}
		}
		if len(runs) == 0 {
			continue
		}
		slices.SortStableFunc(runs, func(a, b *run) int { return b.at.Compare(a.at) })
		var failed []*run
		for _, r := range runs {
			if !r.isWrong() || r.class != runs[0].class {
				break
			}
			failed = append(failed, r)
		}
		if sessions := len(sessionsOf(failed)); sessions >= skillFailures {
			failures = append(failures, SkillFailure{Line: line, Class: runs[0].class, Sessions: sessions, Last: runs[0].at, Proof: proofOf(failed, 3)})
		}
	}
	return failures
}

// isWrong is true for a command that cannot work as it is written.
func (r *run) isWrong() bool {
	return r.mark == agentlog.Failed && slices.Contains([]shell.ErrorClass{shell.NotFound, shell.UnknownFlag, shell.NoSuchFile}, r.class)
}

var (
	inFolderFirst = regexp.MustCompile(`^cd\s+\S+\s*&&\s*`)
	outputOnly    = regexp.MustCompile(`^\s*(?:$|\d?>|\|)`)
)

// isLine reports whether an agent ran a line as it is, after a cd or with another place for the output.
func isLine(command, line string) bool {
	command = strings.TrimSpace(command)
	if strings.Contains(command, "\n") {
		return false
	}
	rest, ok := strings.CutPrefix(inFolderFirst.ReplaceAllString(strings.Join(strings.Fields(command), " "), ""), line)
	return ok && outputOnly.MatchString(rest)
}
