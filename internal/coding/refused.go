package coding

import (
	"cmp"
	"context"
	"maps"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// passedSessions is in how many later sessions everyday work has to pass before the refusal of a
// line with it no longer counts.
const passedSessions = 3

// refusal is a line that an agent was not allowed to run.
type refusal struct {
	line  *shell.Line
	agent agentlog.Agent
	// byHook is true when a hook refused it. A hook refuses a line for its words, and a person or
	// the system for what it does.
	byHook  bool
	session int64
	at      time.Time
}

type refusedLine struct {
	text   string
	agent  agentlog.Agent
	byHook bool
}

func (r *run) refusedLine() refusedLine {
	return refusedLine{r.text, r.session.Agent, r.mark == agentlog.HookBlocked && r.class != shell.Permission}
}

func refusedRun(s *Session, row *codingsqlite.ListRefusedCommandsRow) *run {
	return &run{
		session: s, at: timeOf(row.StartedAt), text: row.Command, mark: agentlog.Mark(row.Mark), class: shell.ErrorClass(deref(row.ErrorClass)),
		ref: StepRef{ID: publicID(row.Source, row.Seq), SessionID: s.ID, SubagentID: row.SubagentID, Seq: row.Seq},
	}
}

func (r *run) refusal() *refusal {
	of := r.refusedLine()
	return &refusal{line: shell.Parse(of.text), agent: of.agent, byHook: of.byHook, session: r.session.row.ID, at: r.at}
}

// passes has when each kind of everyday work last passed in each session.
type passes map[string][]pass

type pass struct {
	agent   agentlog.Agent
	session int64
	at      time.Time
}

// add notes a run that shows that nothing refuses its everyday work. One near a refusal can be a way
// around it, and of a line that failed only the checks count. A commit before a pipe can have failed
// without a mark, but the hook of the agent let it run. kinds is shell.Line.Kinds of its line.
func (p passes) add(r *run, kinds func(failed bool) []string) {
	failed := r.mark == agentlog.Failed
	if r.nearBlock || r.blocked() || r.mark != agentlog.OK && !failed {
		return
	}
	id := r.session.row.ID
	for _, kind := range kinds(failed) {
		all := p[kind]
		i := slices.IndexFunc(all, func(one pass) bool { return one.session == id })
		switch {
		case i < 0:
			p[kind] = append(all, pass{r.session.Agent, id, r.at})
		case r.at.After(all[i].at):
			all[i].at = r.at
		}
	}
}

// sort puts the newest first.
func (p passes) sort() {
	for _, all := range p {
		slices.SortFunc(all, func(a, b pass) int { return cmp.Or(b.at.Compare(a.at), cmp.Compare(a.session, b.session)) })
	}
}

// allow reports whether the refusal no longer counts for the line: a hook refused it, the line
// shares only everyday work with it, and each kind of it passed in enough later sessions of the same
// agent. The hooks of one agent say nothing about those of another one.
func (p passes) allow(line *shell.Line, r *refusal) bool {
	if !r.byHook {
		return false
	}
	kinds, ok := line.Everyday(r.line)
	return ok && !slices.ContainsFunc(kinds, func(kind string) bool {
		later := 0
		for _, one := range p[kind] {
			if !one.at.After(r.at) {
				break
			}
			if one.agent == r.agent && one.session != r.session {
				later++
				if later == passedSessions {
					return false
				}
			}
		}
		return true
	})
}

// project is what the groups of one repository share.
type project struct {
	groups []*group
	// refused has what any agent was not allowed to run. For each line that is the last time.
	refused map[refusedLine]*refusal
	// was and stays have the answers of wasRefused and staysRefused by the command.
	was, stays map[string]bool
	// similar has those of mayBeRefused that wasRefused does not have.
	similar map[string]bool
	// harmless has shell.Line.IsHarmless by the command. The parsed lines are not kept: they are many
	// times as large as the commands, and a project can have very many.
	harmless map[string]bool
	// passed has the runs that passed, once it was needed.
	passed passes
}

func newProject() *project {
	return &project{refused: map[refusedLine]*refusal{}, was: map[string]bool{}, stays: map[string]bool{}, similar: map[string]bool{}, harmless: map[string]bool{}}
}

// kinds are what shell.Line.Kinds returns for a line that passed, and for one that failed.
type kinds struct{ passed, failed []string }

// readAll parses all commands once, on all processors, and keeps what the project asks of most of
// them. It returns the kinds of everyday work of each.
func (p *project) readAll() map[string]kinds {
	type facts struct {
		kinds
		wasRefused, isHarmless bool
	}
	all := map[string]bool{}
	for _, g := range p.groups {
		for _, lane := range g.lanes {
			for _, r := range lane {
				if r.text != "" {
					all[r.text] = true
				}
			}
		}
	}
	for _, r := range p.refused {
		r.line.IsHarmless() // What a line remembers must be there before several goroutines compare it.
	}
	commands := slices.Collect(maps.Keys(all))
	found := make([]facts, len(commands))
	var reads sync.WaitGroup
	for first, parts := 0, runtime.GOMAXPROCS(0); first < parts; first++ {
		reads.Go(func() {
			for n := first; n < len(commands); n += parts {
				line := shell.Parse(commands[n])
				found[n] = facts{kinds{line.Kinds(false), line.Kinds(true)}, p.sharesRefusedWork(line), line.IsHarmless()}
			}
		})
	}
	reads.Wait()
	everyday := map[string]kinds{}
	for i, command := range commands {
		p.was[command], p.harmless[command] = found[i].wasRefused, found[i].isHarmless
		if len(found[i].passed) > 0 {
			everyday[command] = found[i].kinds
		}
	}
	return everyday
}

func (p *project) refuse(r *run) {
	last := p.refused[r.refusedLine()]
	switch {
	case last == nil:
		p.refused[r.refusedLine()] = r.refusal()
	case r.at.After(last.at):
		last.at, last.session = r.at, r.session.row.ID
	}
}

// wasRefused reports whether the command, or one that does the same work, was refused in any
// session of the project. Then neither it nor another one in its place is good advice.
func (p *project) wasRefused(command string) bool {
	return p.remember(p.was, command, p.sharesRefusedWork)
}

func (p *project) sharesRefusedWork(line *shell.Line) bool {
	for _, r := range p.refused {
		if line.SharesWork(r.line) {
			return true
		}
	}
	return false
}

// mayBeRefused is wasRefused also for a command that only resembles a refused one. It is for a
// command that would take the place of another.
func (p *project) mayBeRefused(command string) bool {
	return p.wasRefused(command) || p.remember(p.similar, command, func(line *shell.Line) bool {
		for _, r := range p.refused {
			if line.Resembles(r.line) {
				return true
			}
		}
		return false
	})
}

// staysRefused is wasRefused without the refusals of everyday work that no longer count. It is for
// work that the agents do again and again, and not for a command that takes the place of another.
func (p *project) staysRefused(command string) bool {
	return p.wasRefused(command) && p.remember(p.stays, command, func(line *shell.Line) bool {
		for _, r := range p.refused {
			if line.SharesWork(r.line) && !p.passes().allow(line, r) {
				return true
			}
		}
		return false
	})
}

func (p *project) remember(answers map[string]bool, command string, find func(*shell.Line) bool) bool {
	if len(p.refused) == 0 || command == "" {
		return false
	}
	answer, known := answers[command]
	if !known {
		answer = find(shell.Parse(command))
		answers[command] = answer
	}
	return answer
}

// isHarmless is shell.Line.IsHarmless of a command.
func (p *project) isHarmless(command string) bool {
	answer, known := p.harmless[command]
	if !known {
		answer = shell.Parse(command).IsHarmless()
		p.harmless[command] = answer
	}
	return answer
}

// passes reads all the lines, which only a project with refused everyday work needs.
func (p *project) passes() passes {
	if p.passed == nil {
		everyday := p.readAll()
		p.passed = passes{}
		for _, g := range p.groups {
			for _, lane := range g.lanes {
				for _, r := range lane {
					p.passed.add(r, func(failed bool) []string {
						if failed {
							return everyday[r.text].failed
						}
						return everyday[r.text].passed
					})
				}
			}
		}
		p.passed.sort()
	}
	return p.passed
}

// withoutWaysAround cuts a lane where a command beside everyday work that a hook refused before does
// anything else: it can switch off the hook. The other parts stay as they are.
func (p *project) withoutWaysAround(lane []*run) [][]*run {
	free := func(r *run) bool { return p.wasRefused(r.text) }
	if !slices.ContainsFunc(lane, free) {
		return [][]*run{lane}
	}
	var lanes [][]*run
	var others []*run
	for len(lane) > 0 {
		end := slices.IndexFunc(lane, func(r *run) bool { return !p.isHarmless(r.text) })
		if end < 0 {
			end = len(lane)
		}
		if part := lane[:end]; slices.ContainsFunc(part, free) {
			lanes = append(lanes, others, part)
			others = nil
		} else {
			others = append(others, part...)
		}
		if end < len(lane) {
			others = append(others, lane[end])
			end++
		}
		lane = lane[end:]
	}
	return append(lanes, others)
}

// Refused is what an agent was not allowed to run in a project.
type Refused struct {
	// Same is false when nothing shows that the command does the same work: only its program is the
	// same, and this package does not know what that one does.
	Same  bool
	Times int
	// Last is the newest one, and Command its text, or "" when no answer may have it.
	Last    Proof
	Command string
}

// add counts a refusal one time, also when copies of it are in other sessions.
func (f *Refused) add(r *run, row *codingsqlite.ListRefusedCommandsRow) {
	if row.Copied == 0 {
		f.Times++
	}
	if f.Last.At.IsZero() || r.at.After(f.Last.At) {
		f.Last, f.Command = Proof{Step: r.ref, At: r.at, Project: r.session.Repository.ID}, oneLine(deref(row.Shown))
	}
}

func (f *Refused) found() bool {
	f.Times = max(1, f.Times) // The session that has the first one can be deleted.
	return !f.Last.At.IsZero()
}

// WasRefused returns what was refused in any session of the project that does the same work as a
// command of the line, also in one that still runs, or else what can be similar. It is nil when
// there is none. Everyday work that a hook refused is free again after it passed in several later
// sessions.
func (db *DB) WasRefused(ctx context.Context, project string, line *shell.Line) (*Refused, error) {
	in, err := db.sessionsOfProject(ctx, project)
	if err != nil {
		return nil, err
	}
	rows, err := inParts(ctx, "refused commands", slices.Sorted(maps.Keys(in)), db.q.ListRefusedCommands)
	if err != nil {
		return nil, err
	}
	same, similar := Refused{Same: true}, Refused{}
	type everyday struct {
		run     *run
		row     *codingsqlite.ListRefusedCommandsRow
		refusal *refusal
	}
	var free []everyday
	for i := range rows {
		row := &rows[i]
		s := in[row.Session]
		if s == nil {
			continue
		}
		run := refusedRun(s, row)
		r := run.refusal()
		if !line.SharesWork(r.line) {
			if line.Resembles(r.line) {
				similar.add(run, row)
			}
			continue
		}
		if _, ok := line.Everyday(r.line); ok && r.byHook {
			free = append(free, everyday{run, row, r})
			continue
		}
		same.add(run, row)
	}
	if len(free) > 0 {
		passed, err := db.passes(ctx, in, line)
		if err != nil {
			return nil, err
		}
		for _, one := range free {
			if !passed.allow(line, one.refusal) {
				same.add(one.run, one.row)
			}
		}
	}
	switch {
	case same.found():
		return &same, nil
	case similar.found():
		return &similar, nil
	default:
		return nil, nil
	}
}

// passes returns when the everyday work of a line passed in these sessions.
func (db *DB) passes(ctx context.Context, sessions map[int64]*Session, line *shell.Line) (passes, error) {
	ids := slices.Sorted(maps.Keys(sessions))
	blocks, err := db.blocks(ctx, ids)
	if err != nil {
		return nil, err
	}
	passed := passes{}
	for _, program := range line.EverydayPrograms() {
		rows, err := inParts(ctx, "runs of a program", ids, func(ctx context.Context, part []int64) ([]codingsqlite.ListRunsWithRow, error) {
			return db.q.ListRunsWith(ctx, codingsqlite.ListRunsWithParams{Word: program, Sessions: part})
		})
		if err != nil {
			return nil, err
		}
		for i := range rows {
			row := &rows[i]
			s := sessions[row.Session]
			if s == nil {
				continue
			}
			r := &run{session: s, at: timeOf(row.StartedAt), mark: agentlog.Mark(row.Mark), text: row.Command, class: shell.ErrorClass(deref(row.ErrorClass))}
			_, r.nearBlock = blocks.cover(row.Session, row.Source, row.Request, row.Seq, row.StartedAt)
			passed.add(r, shell.Parse(r.text).Kinds)
		}
	}
	passed.sort()
	return passed, nil
}

// refusedAgainSessions is in how many sessions a person has to refuse a command before agents hear
// of it without asking.
const refusedAgainSessions = 2

// RefusedAgain reports whether a person refused a command in at least two sessions of a project, and
// it did not run since.
func (db *DB) RefusedAgain(ctx context.Context, project string) (bool, error) {
	in, err := db.sessionsOfProject(ctx, project)
	if err != nil {
		return false, err
	}
	ids := slices.Sorted(maps.Keys(in))
	rows, err := inParts(ctx, "refused commands", ids, db.q.ListRefusedCommands)
	if err != nil {
		return false, err
	}
	slices.SortFunc(rows, func(a, b codingsqlite.ListRefusedCommandsRow) int { return cmp.Compare(b.StartedAt, a.StartedAt) })
	var refused []*refusal
	for i := range rows {
		row := &rows[i]
		if row.Shown == nil || row.Copied != 0 {
			continue
		}
		r := refusedRun(in[row.Session], row)
		r.source = row.Source
		by, err := db.refusedBy(ctx, r)
		if err != nil {
			return false, err
		}
		if by == byPerson {
			refused = append(refused, r.refusal())
		}
	}
	runs := laterRuns{db: db, sessions: ids, with: map[string][]codingsqlite.ListRunsWithRow{}, lines: map[string]*shell.Line{}}
	for _, one := range refused {
		var last time.Time
		sessions := map[int64]bool{}
		for _, r := range refused {
			if r.line.Covers(one.line) {
				sessions[r.session] = true
				last = later(last, r.at)
			}
		}
		if len(sessions) < refusedAgainSessions {
			continue
		}
		if ran, err := runs.cover(ctx, one.line, last); err != nil || !ran {
			return err == nil, err
		}
	}
	return false, nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// laterRuns are the commands that ran in some sessions. It reads those of a program once.
type laterRuns struct {
	db       *DB
	sessions []int64
	with     map[string][]codingsqlite.ListRunsWithRow
	lines    map[string]*shell.Line
}

// cover reports whether a command ran after this time that does all of the line.
func (l *laterRuns) cover(ctx context.Context, line *shell.Line, after time.Time) (bool, error) {
	word := line.ProgramOrScript()
	rows, known := l.with[word]
	if !known {
		var err error
		rows, err = inParts(ctx, "runs of a refused command", l.sessions, func(ctx context.Context, part []int64) ([]codingsqlite.ListRunsWithRow, error) {
			return l.db.q.ListRunsWith(ctx, codingsqlite.ListRunsWithParams{Word: word, Sessions: part})
		})
		if err != nil {
			return false, err
		}
		l.with[word] = rows
	}
	for i := range rows {
		if !timeOf(rows[i].StartedAt).After(after) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		ran := l.lines[rows[i].Command]
		if ran == nil {
			ran = shell.Parse(rows[i].Command)
			l.lines[rows[i].Command] = ran
		}
		if ran.Covers(line) {
			return true, nil
		}
	}
	return false, nil
}

func (db *DB) sessionsOfProject(ctx context.Context, project string) (map[int64]*Session, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	in := map[int64]*Session{}
	for i := range all {
		if all[i].Repository.ID == project {
			in[all[i].row.ID] = &all[i]
		}
	}
	return in, nil
}
