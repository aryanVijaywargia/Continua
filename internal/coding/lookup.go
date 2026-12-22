package coding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// ErrNoProject is the answer to a question about the home folder, which is no project.
var ErrNoProject = errors.New("this folder is no project")

// ProjectAt returns the project that a folder of this machine is in. It fails with ErrNotFound
// when no session was there.
func (db *DB) ProjectAt(ctx context.Context, folder string) (*Repository, error) {
	folder = repositoryFolder(folder)
	project, there := db.folders.projectOf(folder)
	if there && project == "" {
		return nil, ErrNoProject
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	for i := range all { // Also one that the user joined with another.
		if s := &all[i]; s.own.ID == repositoryID(project) || s.Repository.ID == repositoryID(project) {
			return &s.Repository, nil
		}
	}
	if there {
		// A Mac finds a folder also by a name in another case. Only the server learned these names.
		looked := map[string]bool{}
		for i := range all {
			r := &all[i].own
			if r.Path != "" && !looked[r.Path] && sameFolder(r.Path, project) {
				return &all[i].Repository, nil
			}
			looked[r.Path] = true
		}
		// Sessions of another project were here before, such as in a worktree of it.
		return nil, ErrNotFound
	}
	// The folder is gone, and can be a part of a project that is only known by its id.
	for i := range all {
		if s := &all[i]; s.row.Repository != nil && *s.row.Repository == repositoryID(folder) && s.Repository.ID != "" {
			return &s.Repository, nil
		}
	}
	return nil, ErrNotFound
}

// ParseCommand parses a line as the import does, so that it can be compared with the stored ones.
func ParseCommand(text string) *shell.Line {
	// The secrets go first: with other digits they are no known pattern any more.
	return shell.Parse(redact.NewSecrets().Redact(text))
}

// workOf returns what is the same in two lines that do the same work. For a line that only reads,
// that is what it reads: two files are not the same work.
func workOf(line *shell.Line) string {
	if main := line.Main(); main != nil && line.ReadsOnly() {
		return strings.Join(append([]string{main.Program}, main.Args...), " ")
	}
	return line.Normalized()
}

// sameWork reports whether a run did what the line does: with other paths and numbers, with
// another option of the same subcommand, or as the same check.
func (r *run) sameWork(work string, line *shell.Line) bool {
	main := line.Main()
	if main == nil {
		return false
	}
	if r.program == "" || line.ReadsOnly() {
		return r.normalized == work || r.text != "" && r.program != "" && workOf(shell.Parse(r.text)) == work
	}
	if r.normalized == work || main.Subcommand != "" && r.program == main.Program && r.subcommand == main.Subcommand {
		return true
	}
	if main.Subcommand == "" && r.program == main.Program && r.text != "" && line.SameMain(shell.Parse(r.text)) {
		return true
	}
	check := line.Check(shell.Result{})
	return check != nil && r.tool == check.Tool
}

func concerns(cases []*run, line *shell.Line) bool {
	work := workOf(line)
	return slices.ContainsFunc(cases, func(r *run) bool { return r.sameWork(work, line) })
}

// Concerns reports whether the finding came from what the line does.
func (f *Finding) Concerns(line *shell.Line) bool { return concerns(f.cases, line) }

// Concerns reports whether the habit came from what the line does.
func (h *Habit) Concerns(line *shell.Line) bool { return concerns(h.cases, line) }

// CommandHistory is how a command went before.
type CommandHistory struct {
	// Exact is false when only the program and its subcommand are the same.
	Exact           bool
	Times, Sessions int
	// Same is how many of these had the same words, and not other paths, numbers or texts.
	Same int
	// Failed counts the checks that failed without an error too, and Unknown those without a result.
	Failed, Unknown int
	// Refused counts what the user, a rule or a hook refused, and NotPermitted what the system did.
	Refused, NotPermitted int
	// AfterRefusal is how many runs came after a refused call, before the user typed again. They can
	// be a way around it, so nothing else says how they went.
	AfterRefusal int
	Last         time.Time
	// LastFailed is nil when it never failed, and LastError "" when its text is gone too.
	LastFailed *Proof
	LastError  string
}

// History says how a line went before in a project, without the sessions that still run. It is
// nil when no session ran it, or when the text of those that did is gone.
func (db *DB) History(ctx context.Context, project string, line *shell.Line) (*CommandHistory, error) {
	main := line.Main()
	if main == nil {
		return nil, nil
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	sessions := map[int64]*Session{}
	for i := range all {
		if s := &all[i]; s.Repository.ID == project && !s.Live {
			sessions[s.row.ID] = s
		}
	}
	ids := slices.Sorted(maps.Keys(sessions))
	rows, err := inParts(ctx, "runs of a command", ids, func(ctx context.Context, part []int64) ([]codingsqlite.ListRunsOfProgramRow, error) {
		return db.q.ListRunsOfProgram(ctx, codingsqlite.ListRunsOfProgramParams{Program: &main.Program, Subcommand: main.Subcommand, Sessions: part})
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(rows, func(a, b codingsqlite.ListRunsOfProgramRow) int {
		return cmp.Or(cmp.Compare(b.StartedAt, a.StartedAt), cmp.Compare(a.Source, b.Source))
	})
	blocks, err := db.blocks(ctx, ids)
	if err != nil {
		return nil, err
	}
	work, reads := workOf(line), line.ReadsOnly()
	var exact, alike []*run
	words, lines := 0, map[string]*shell.Line{}
	for i := range rows {
		row := &rows[i]
		s := sessions[row.Session]
		if s == nil {
			continue
		}
		r := &run{
			session: s, source: row.Source, request: row.Request, at: timeOf(row.StartedAt), mark: agentlog.Mark(row.Mark),
			ref:      StepRef{ID: publicID(row.Source, row.Seq), SessionID: s.ID, SubagentID: row.SubagentID, Seq: row.Seq},
			evidence: deref(row.Evidence), class: shell.ErrorClass(deref(row.ErrorClass)), verdict: deref(row.CheckVerdict),
		}
		_, r.nearBlock = blocks.cover(row.Session, row.Source, row.Request, row.Seq, row.StartedAt)
		same := deref(row.Normalized) == work
		var before *shell.Line
		if same || reads || main.Subcommand == "" {
			if before = lines[deref(row.Command)]; before == nil {
				before = shell.Parse(deref(row.Command))
				lines[deref(row.Command)] = before
			}
			same = same && !reads || reads && workOf(before) == work
		}
		if same {
			exact = append(exact, r)
			if m := before.Main(); m != nil && m.Program == main.Program && slices.Equal(m.Args, main.Args) {
				words++
			}
		} else if !reads && (main.Subcommand != "" || line.SameMain(before)) {
			alike = append(alike, r)
		}
	}
	runs := exact
	if len(exact) == 0 {
		runs = alike
	}
	if len(runs) == 0 {
		return nil, nil
	}
	history := &CommandHistory{Exact: len(exact) > 0, Same: words, Times: len(runs), Sessions: len(sessionsOf(runs)), Last: runs[0].at}
	for _, r := range runs { // The newest is first.
		switch {
		case r.class == shell.Permission:
			history.NotPermitted++
		case r.blocked():
			history.Refused++
		case r.nearBlock:
			history.AfterRefusal++
		case r.mark == agentlog.Failed || r.unmarked():
			history.Failed++
			if history.LastFailed == nil {
				history.LastFailed = &Proof{Step: r.ref, At: r.at, Project: project}
				if history.LastError, err = db.errorOf(ctx, r); err != nil {
					return nil, err
				}
			}
		case r.mark != agentlog.OK:
			history.Unknown++
		}
	}
	return history, nil
}

// errorOf returns the line of the output that shows why a run failed.
func (db *DB) errorOf(ctx context.Context, r *run) (string, error) {
	if r.evidence != "" {
		return r.evidence, nil
	}
	output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
	if err != nil {
		return "", err
	}
	return shorten(shell.ErrorLine(output.Text), titleLimit), nil
}

// MaxWords is how many words SearchWords takes.
const MaxWords = 6

// WordQuery picks what SearchWords finds.
type WordQuery struct {
	Filter *Filter
	Words  []string
	// Any finds the sessions with at least one of the words, those with the most and rarest ones first.
	Any bool
	// Limit is how many sessions come back, and Matches how many texts of each.
	Limit, Matches int
}

// WordsPage is what SearchWords found.
type WordsPage struct {
	Sessions []WordsFound
	Total    int
	// Each says for each word in how many sessions it is.
	Each []int
}

// WordsFound is a session with the words of a search. They can be in different texts of it.
type WordsFound struct {
	Session Session
	// Total is how many texts have at least one of the words, without the title.
	Total int
	// Best has the texts with the most words, the newest first. It is empty when only the title
	// has them.
	Best []Match
}

// SearchWords finds the sessions that have each of the words, in any order, those with the most
// words in one text first and then the newest. It leaves out the sessions that still run: one of
// them is asking.
func (db *DB) SearchWords(ctx context.Context, query *WordQuery) (*WordsPage, error) {
	words := query.Words
	if len(words) == 0 || len(words) > MaxWords {
		return nil, fmt.Errorf("search for %d words", len(words))
	}
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	picked, err := db.pick(ctx, all, query.Filter)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for id, s := range picked {
		if !s.Live {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	params := codingsqlite.SearchWordsParams{}
	for i, at := range []struct{ word, escaped **string }{
		{&params.Word1, &params.Escaped1}, {&params.Word2, &params.Escaped2}, {&params.Word3, &params.Escaped3},
		{&params.Word4, &params.Escaped4}, {&params.Word5, &params.Escaped5}, {&params.Word6, &params.Escaped6},
	}[:len(words)] {
		word := needleOf(words[i])
		*at.word, *at.escaped = &word.plain, word.escaped
	}
	hits := map[int64][]codingsqlite.SearchWordsRow{}
	texts, err := inParts(ctx, "texts", ids, func(ctx context.Context, part []int64) ([]codingsqlite.SearchWordsRow, error) {
		params := params
		params.Sessions = part
		return db.q.SearchWords(ctx, params)
	})
	if err != nil {
		return nil, err
	}
	for i := range texts {
		hits[texts[i].Session] = append(hits[texts[i].Session], texts[i])
	}
	type found struct {
		session *Session
		has     int64
		most    int
		rows    []codingsqlite.SearchWordsRow
	}
	page := &WordsPage{Each: make([]int, len(words))}
	var sessions []found
	for id, rows := range hits {
		f := found{session: picked[id], rows: rows}
		for i := range rows {
			f.has |= rows[i].Has
			f.most = max(f.most, bits.OnesCount64(uint64(rows[i].Has)))
		}
		for i := range words {
			page.Each[i] += int(f.has >> i & 1)
		}
		if query.Any || f.has == 1<<len(words)-1 {
			sessions = append(sessions, f)
		}
	}
	page.Total = len(sessions)
	// telling is how much a text with these words tells. A word that is in all sessions tells nothing.
	telling := func(has int64) (sum float64) {
		for i, each := range page.Each {
			if query.Any && has&(1<<i) != 0 {
				sum += math.Log(float64(len(ids)+1) / float64(each+1))
			}
		}
		return sum
	}
	slices.SortFunc(sessions, func(a, b found) int {
		return cmp.Or(cmp.Compare(telling(b.has), telling(a.has)), cmp.Compare(b.most, a.most),
			b.session.LastActivity.Compare(a.session.LastActivity), cmp.Compare(a.session.ID, b.session.ID))
	})
	for _, f := range sessions[:min(query.Limit, len(sessions))] {
		rows := slices.DeleteFunc(f.rows, func(row codingsqlite.SearchWordsRow) bool { return row.Role == string(agentlog.Title) })
		slices.SortStableFunc(rows, func(a, b codingsqlite.SearchWordsRow) int {
			return cmp.Or(cmp.Compare(telling(b.Has), telling(a.Has)), cmp.Compare(bits.OnesCount64(uint64(b.Has)), bits.OnesCount64(uint64(a.Has))))
		})
		one := WordsFound{Session: *f.session, Total: len(rows)}
		for i := range rows[:min(query.Matches, len(rows))] {
			row := &rows[i]
			least := math.MaxInt // The rarest word of a text says why it is here.
			for i, each := range page.Each {
				if row.Has&(1<<i) != 0 {
					least = min(least, each)
				}
			}
			shown := longestOf(words, row.Has, func(i int) bool { return !query.Any || page.Each[i] == least })
			match, err := db.match(ctx, f.session.ID, needleOf(shown), &codingsqlite.SearchSessionRow{
				Source: row.Source, Role: row.Role, N: row.N, Name: row.Name, Kind: row.Kind, SubagentID: row.SubagentID,
			})
			if err != nil {
				return nil, err
			}
			if match.Text != "" {
				one.Best = append(one.Best, match)
			}
		}
		page.Sessions = append(page.Sessions, one)
	}
	return page, nil
}

// longestOf returns the longest of the words that has and may say, which is the one that says the most.
func longestOf(words []string, has int64, may func(int) bool) (longest string) {
	for i, word := range words {
		if has&(1<<i) != 0 && may(i) && len(word) > len(longest) {
			longest = word
		}
	}
	return longest
}

// Whose returns the session of a step or a request, and the subagent, or "".
func (db *DB) Whose(ctx context.Context, id string) (session, subagent string, err error) {
	source, _, ok := parseID(strings.TrimSpace(id))
	if !ok {
		return "", "", ErrNotFound
	}
	row, err := db.q.SessionOfSource(ctx, source)
	return row.PublicID, row.SubagentID, notFound(err)
}

// Step reads one step without its text.
func (db *DB) Step(ctx context.Context, id string) (*Step, error) {
	session, subagent, err := db.Whose(ctx, id)
	if err != nil {
		return nil, err
	}
	_, seq, _ := parseID(id)
	page, err := db.Steps(ctx, &StepQuery{SessionID: session, SubagentID: subagent, After: seq - 1, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(page.Steps) == 0 || page.Steps[0].Ref.Seq != seq {
		return nil, ErrNotFound
	}
	return &page.Steps[0], nil
}
