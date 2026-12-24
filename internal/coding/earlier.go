package coding

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// EarlierRequest is a request of the past that can run again on its own.
type EarlierRequest struct {
	SessionID string
	Prompt    string
	// Branch is that of the session, or "".
	Branch string
	At     time.Time
	// HadProblem is true when what the change is for came up while the agent worked on it.
	HadProblem bool
	// Check is the command of the last check, which passed.
	Check string
}

// Fault is what a change is for, in a form in which a run can be searched for it.
type Fault struct {
	// Kind is a FindingKind or a HabitKind.
	Kind string
	// Key is the check of FindingUnmarked, the command and its error of FindingWorkedInstead, and the call of
	// HabitLargeOutput.
	Key string
}

// FaultCall is one call of a tool in a run.
type FaultCall struct {
	Tool string
	// Line is the command of the shell, and File what another tool read.
	Line, File string
	Output     string
	Failed     bool
	ExitCode   *int
}

// fileTools read one file.
const fileTool = "Read "

// CanCount reports whether a run in a copy of the project can show the problem. It has no MCP servers there, no internet
// and no hooks. folder is that of the project.
func (p *Fault) CanCount(folder string) bool {
	switch p.Kind {
	case string(FindingUnmarked), string(FindingWorkedInstead):
		return p.Key != ""
	case string(HabitLargeOutput):
		if name, isFile := strings.CutPrefix(p.Key, fileTool); isFile {
			return nameIn(folder, name) != ""
		}
		line := shell.Parse(p.Key)
		return !strings.HasPrefix(p.Key, "mcp__") && len(line.Commands) > 0 && !reachesOut(line) && line.Commands[0].Program == strings.ToLower(line.Commands[0].Program)
	}
	return false
}

// nameIn is the name of a file in the folder, or "".
func nameIn(folder, name string) string {
	if !filepath.IsAbs(name) {
		return ""
	}
	rel, err := filepath.Rel(folder, name)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return rel
}

// CouldShow reports whether the problem could come up in the call. Of a check that hides its error, a run without that
// check says nothing. For the other kinds each call will do.
func (p *Fault) CouldShow(call *FaultCall) bool {
	if p.Kind != string(FindingUnmarked) {
		return true
	}
	if call.Line == "" {
		return false
	}
	ran, _ := shell.Parse(call.Line).Ran(p.Key, call.Output)
	return ran
}

// CameUp reports whether the call has the problem. project is the folder of the sessions, and run that of the run.
func (p *Fault) CameUp(call *FaultCall, project, run string) bool {
	if p.Kind == string(HabitLargeOutput) {
		if len(call.Output) < largeOutput {
			return false
		}
		if name, isFile := strings.CutPrefix(p.Key, fileTool); isFile {
			read := nameIn(run, call.File)
			return call.Tool+" " == fileTool && read != "" && read == nameIn(project, name)
		}
		return call.Line != "" && workOf(ParseCommand(strings.ReplaceAll(call.Line, run, project))) == p.Key
	}
	if call.Line == "" {
		return false
	}
	line := shell.Parse(call.Line)
	result := shell.Result{Output: call.Output, Marked: call.Failed, ExitCode: call.ExitCode}
	switch p.Kind {
	case string(FindingUnmarked): // The run can have no failed check. What counts is that one could hide.
		if line.LooksForFailures() {
			return false
		}
		_, hides := line.Ran(p.Key, call.Output)
		check := line.Check(result)
		return !call.Failed && (hides || check != nil && check.Tool == p.Key && check.Verdict == shell.Failed)
	case string(FindingWorkedInstead):
		main := line.Main()
		return main != nil && strings.TrimSpace(main.Program+" "+main.Subcommand)+" "+string(line.ErrorClass(result)) == p.Key
	}
	return false
}

// SetupChange returns a stored change, or ErrNotFound.
func (db *DB) SetupChange(ctx context.Context, id string) (*SetupChange, error) {
	all, err := db.SetupChanges(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(all, func(c SetupChange) bool { return c.ID() == id }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
	if i < 0 {
		return nil, ErrNotFound
	}
	return &all[i], nil
}

// Past is what the sessions before a change say of what it is for.
type Past struct {
	Faults []Fault
	// Sessions are those of the project that ran the command or could have had the problem, and Showed the ones of them in
	// which it came up or could have been hidden. Both count only the faults that a run can show, and only sessions whose
	// text is stored.
	Sessions, Showed int
	// With are the times of the sessions with the problem.
	With []SessionTime
	// Prompts are the first requests of the sessions before the change whose text is stored, by their session.
	Prompts map[string]string

	// in are the first requests in which the problem came up, by their source.
	in map[int64]bool
}

// SessionTime is when a session began and ended.
type SessionTime struct{ From, To time.Time }

// past reads what the change is for.
func (db *DB) past(ctx context.Context, change *SetupChange) (*Past, error) {
	found, err := db.findAll(ctx)
	if err != nil {
		return nil, err
	}
	past := &Past{Prompts: map[string]string{}, in: map[int64]bool{}}
	sessions, showed, had := map[*Session]bool{}, map[*Session]bool{}, map[*Session]bool{}
	add := func(fault Fault, cases, uses []*run, among []*Session) {
		past.Faults = append(past.Faults, fault)
		for _, r := range cases {
			had[r.session] = true
			if r.request == 1 {
				past.in[r.source] = true
			}
		}
		if !fault.CanCount(change.Project) {
			return
		}
		for _, s := range among {
			sessions[s] = sessions[s] || s.StartedAt.Before(change.At)
		}
		for _, r := range slices.Concat(uses, cases) {
			// Without the text nobody knows how a command ran. Only the sessions with a problem would count then.
			isKnown := r.text != ""
			if among != nil {
				isKnown = sessions[r.session]
			}
			if !isKnown || !r.at.Before(change.At) {
				continue
			}
			sessions[r.session] = true
			line := shell.Parse(r.text)
			hides := fault.Kind == string(FindingUnmarked) && line.Hides(fault.Key) && !line.LooksForFailures()
			showed[r.session] = showed[r.session] || hides || slices.Contains(cases, r)
		}
	}
	subjects := strings.Fields(change.Subject)
	for i := range found.findings {
		f := &found.findings[i]
		if !slices.Contains(subjects, f.ID) || len(f.cases) == 0 {
			continue
		}
		fault := Fault{Kind: string(f.Kind)}
		switch f.Kind {
		case FindingUnmarked:
			fault.Key = f.Unmarked.Check
		case FindingWorkedInstead:
			fault.Key = f.cases[0].failure()
		}
		add(fault, f.cases, f.uses, nil)
	}
	for _, h := range slices.Concat(found.habits, found.rare) { //nolint:gocritic // rangeValCopy: a few.
		if !slices.Contains(subjects, h.ID) || len(h.cases) == 0 {
			continue
		}
		fault := Fault{Kind: string(h.Kind)}
		if h.Kind == HabitLargeOutput {
			fault.Key = h.cases[0].normalized
		}
		add(fault, h.cases, nil, h.among)
	}
	for _, is := range sessions {
		past.Sessions += int(flag(is))
	}
	for _, is := range showed {
		past.Showed += int(flag(is))
	}
	for s := range had {
		past.With = append(past.With, SessionTime{From: s.StartedAt, To: s.LastActivity})
	}
	return past, nil
}

const (
	// mostAnswers and longestRequest leave out what would take a run too long.
	mostAnswers    = 40
	longestRequest = 10 * time.Minute
	// fewestWords leaves out a prompt that says nothing alone, such as "go on".
	fewestWords = 4
)

var (
	// notAlone is in a prompt that needs something which a run does not have: a page, a picture, or a file outside of the
	// project. A command of the agent starts with a slash.
	notAlone = regexp.MustCompile(`(?i)https?://|\[(image|pasted|file|attach)|(^|[\s"'(\x60])(~|/Users|/home|/tmp|/var|/private|[A-Z]:\\)[/\\]|^\s*[/!#]`)
	// ofCopy are the tools that a run has too, and mayChange those of them that change a file.
	ofCopy = []string{
		"Agent", "Bash", "BashOutput", "Edit", "ExitPlanMode", "EnterPlanMode", "Glob", "Grep", "KillShell", "LS", "MultiEdit", "NotebookEdit", "Read",
		"Skill", "Task", "TaskCreate", "TaskGet", "TaskList", "TaskOutput", "TaskStop", "TaskUpdate", "TodoWrite", "ToolSearch", "Write",
	}
	mayChange = []string{"Edit", "MultiEdit", "NotebookEdit", "Write"}
	// outside are programs that need the network or something else that is not in the copy.
	outside = []string{
		"aws", "az", "curl", "docker", "docker-compose", "fly", "gcloud", "gh", "glab", "heroku", "helm", "kubectl", "open", "osascript", "podman", "psql",
		"rsync", "scp", "sftp", "ssh", "terraform", "vercel", "wget", "xcrun",
	}
	loads = map[string][]string{
		"git": {"clone", "fetch", "ls-remote", "pull", "push"}, "npm": {"add", "ci", "i", "install", "publish", "update"}, "pnpm": {"add", "i", "install", "update"},
		"yarn": {"add", "install", "up", "upgrade"}, "bun": {"add", "i", "install", "update"}, "pip": {"install", "download"}, "pip3": {"install", "download"},
		"uv": {"add", "lock", "sync"}, "poetry": {"add", "install", "lock", "update"}, "go": {"get", "install"}, "brew": {"install", "upgrade", "update"},
	}
)

// reachesOut reports whether a line has a command that a run without the network can't do.
func reachesOut(line *shell.Line) bool {
	return slices.ContainsFunc(line.Commands, func(c shell.Command) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return slices.Contains(outside, c.Program) || slices.Contains(loads[c.Program], c.Subcommand)
	})
}

// Work is what the calls of a request came to, in their order.
type Work struct {
	// Changed is true when the agent changed a file.
	Changed bool
	// Check is the last result of a check after the last change, or "" when there is none, and Line its command.
	Check shell.Verdict
	Line  string
}

// Did adds a call that worked, or a check that did not.
func (w *Work) Did(tool, line string, worked bool, check shell.Verdict) {
	switch {
	case line == "" && worked && slices.Contains(mayChange, tool), line != "" && worked && shell.Parse(line).EditsFiles():
		w.Changed, w.Check, w.Line = true, "", ""
	case check == shell.Passed, check == shell.Failed:
		w.Check, w.Line = check, line
	}
}

// earlierSessions are the main sessions of the agent of a change at the top of its project, from before it.
func (db *DB) earlierSessions(ctx context.Context, change *SetupChange) (sessions map[int64]*Session, ids []int64, err error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, nil, err
	}
	sessions = map[int64]*Session{}
	for i := range all {
		s := &all[i]
		if s.Agent == change.Agent && s.Repository.Path == change.Project && change.Project != "" && s.ContinuedFrom == nil && !s.inTemporary &&
			s.StartedAt.Before(change.At) && s.startedAtTop() {
			sessions[s.row.ID] = s
			ids = append(ids, s.row.ID)
		}
	}
	return sessions, ids, nil
}

// HasPassedCheck reports whether a test, build or lint passed in a session at the top of the project before the change.
// Without one, nobody could tell if a run is right.
func (db *DB) HasPassedCheck(ctx context.Context, change *SetupChange) (bool, error) {
	_, ids, err := db.earlierSessions(ctx, change)
	if err != nil {
		return false, err
	}
	checked, err := inParts(ctx, "sessions with a check", ids, db.q.ListCheckedSessions)
	return len(checked) > 0, err
}

// EarlierRequests gives the earlier requests that can run again to take, the ones with the problem first and then the
// newest, until take says that it has enough. In each, one person asked for something in the first prompt, and the agent
// changed files with nothing but the tools and commands of a run, and its last check passed.
func (db *DB) EarlierRequests(ctx context.Context, change *SetupChange, take func(*EarlierRequest) (enough bool, err error)) (*Past, error) {
	past, err := db.past(ctx, change)
	if err != nil {
		return nil, err
	}
	sessions, ids, err := db.earlierSessions(ctx, change)
	if err != nil {
		return nil, err
	}
	rows, err := inParts(ctx, "first requests", ids, db.q.ListFirstRequests)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b codingsqlite.ListFirstRequestsRow) int {
		return 2*int(flag(past.in[b.Source])-flag(past.in[a.Source])) + compareInt(b.StartedAt, a.StartedAt)
	})
	for i := range rows {
		past.Prompts[sessions[rows[i].Session].ID] = strings.TrimSpace(rows[i].Prompt)
	}
	seen := map[string]bool{}
	for i := range rows {
		row := &rows[i]
		prompt := strings.TrimSpace(row.Prompt)
		if sessions[row.Session].Live || seen[prompt] || !StandsAlone(prompt) || microseconds(row.EndedAt-row.StartedAt) > longestRequest {
			continue
		}
		check, err := db.checkOf(ctx, row)
		if err != nil {
			return nil, err
		}
		if check == "" {
			continue
		}
		seen[prompt] = true
		s := sessions[row.Session]
		enough, err := take(&EarlierRequest{SessionID: s.ID, Prompt: prompt, Branch: s.Branch, At: timeOf(row.StartedAt), HadProblem: past.in[row.Source], Check: check})
		if err != nil {
			return nil, err
		}
		if enough {
			break
		}
	}
	return past, nil
}

// startedAtTop is false for a session that began in a folder inside of the project, because a run begins at its top.
func (s *Session) startedAtTop() bool {
	inside, err := filepath.Rel(s.Repository.Path, s.folder)
	return err != nil || inside == "." || !filepath.IsLocal(inside)
}

func compareInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// StandsAlone reports whether a text says enough to work on it, without a page, a picture or a file from elsewhere.
func StandsAlone(prompt string) bool {
	return len(strings.Fields(prompt)) >= fewestWords && !notAlone.MatchString(prompt)
}

// checkOf looks at what the agent did for the request. It gives the command of the check that passed at the end, or "" when
// the request can't run again.
func (db *DB) checkOf(ctx context.Context, row *codingsqlite.ListFirstRequestsRow) (string, error) {
	steps, err := db.q.ListStepsOfFirstRequest(ctx, codingsqlite.ListStepsOfFirstRequestParams{
		Session: row.Session, StartedAt: row.StartedAt, EndedAt: row.EndedAt,
	})
	if err != nil {
		return "", fmt.Errorf("read the steps of a request: %w", err)
	}
	answers, work := 0, &Work{}
	for i := range steps {
		step := &steps[i]
		switch step.Kind {
		case string(agentlog.Answer):
			answers++
			continue
		case string(agentlog.Tool):
		default: // Its context was full.
			return "", nil
		}
		mark := agentlog.Mark(step.Mark)
		if !slices.Contains(ofCopy, step.Name) || mark != agentlog.OK && mark != agentlog.Failed || step.IsCommand == 1 && step.Command == nil {
			return "", nil
		}
		line := deref(step.Command)
		if line != "" && reachesOut(shell.Parse(line)) {
			return "", nil
		}
		work.Did(step.Name, line, mark == agentlog.OK, shell.Verdict(deref(step.CheckVerdict)))
	}
	if answers > mostAnswers || !work.Changed || work.Check != shell.Passed {
		return "", nil
	}
	return work.Line, nil
}
