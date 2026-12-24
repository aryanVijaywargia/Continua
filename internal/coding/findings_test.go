package coding

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// sh is what a reader makes of a command and its output.
func sh(text, output string, mark agentlog.Mark) *agentlog.Command {
	line := shell.Parse(text)
	command := &agentlog.Command{Text: text, ReadsOnly: line.ReadsOnly(), CheckVersion: shell.CheckVersion}
	result := shell.Result{Output: output, Marked: mark == agentlog.Failed}
	command.ErrorClass, command.MainFailed = string(line.ErrorClass(result)), line.MainFailed(result)
	if check := line.Check(result); check != nil {
		command.CheckTool, command.CheckVerdict, command.Evidence, command.FeedsPipe = check.Tool, string(check.Verdict), check.Evidence, check.FeedsPipe
		command.CheckByMain, command.RanNothing = check.ByMain, check.RanNothing
	}
	return command
}

// sh runs a command in the history.
func (h *history) sh(text, output string, mark agentlog.Mark) *history {
	h.command(sh(text, output, mark), mark, time.Second)
	h.Texts[len(h.Texts)-1].Text = output
	return h
}

// today is when the session of today begins: one to 23 hours before the tests start, so that no session is in the
// future and none begins at the same time of day as what a test does now. It is one time for all tests.
var today = func() time.Time {
	now := time.Now().UTC()
	midnight := now.Truncate(24 * time.Hour)
	if now.Hour() < 2 {
		return midnight.Add(-11 * time.Hour)
	}
	return midnight.Add(time.Hour)
}()

// day returns a session on the day so long ago, with a first prompt and answer.
func day(daysAgo int, prompt string) *history {
	at := today.AddDate(0, 0, -daysAgo)
	return newHistory("/home/dev/shop", at).prompt(prompt).answer(1)
}

// storeAll stores each history as a session s0, s1 and so on.
func storeAll(t *testing.T, db *DB, histories ...*history) {
	t.Helper()
	for i, h := range histories {
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
}

func findingsOf(t *testing.T, db *DB, kind FindingKind) (found []Finding) {
	t.Helper()
	findings, err := db.Findings(context.Background())
	require.NoError(t, err)
	for i := range findings {
		if findings[i].Kind == kind {
			found = append(found, findings[i])
		}
	}
	return found
}

func theFinding(t *testing.T, db *DB, kind FindingKind) *Finding {
	t.Helper()
	found := findingsOf(t, db, kind)
	require.Len(t, found, 1)
	return &found[0]
}

const (
	failOutput = "--- FAIL: TestCart (0.00s)\nFAIL\tshop/cart\t0.1s\nFAIL"
	passOutput = "ok  \tshop/cart\t0.1s"
)

func TestFindings_Unmarked(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db,
		day(9, "a").sh("go test ./cart | tail", failOutput, agentlog.OK).sh("go test ./cart", failOutput, agentlog.Failed),
		day(8, "b").sh("go test ./cart | tail", failOutput, agentlog.OK).sh("go test ./cart | tail", passOutput, agentlog.OK),
		day(7, "c").sh("go test ./cart > out.txt; tail out.txt", failOutput, agentlog.OK).
			// None of these shows a failed check.
			sh("grep -r 'FAIL: TestCart' .", failOutput, agentlog.OK).
			sh("cat <<'EOF'\ngo test ./...\nEOF", failOutput, agentlog.OK),
	)
	f := theFinding(t, db, FindingUnmarked)
	assert.Equal(t, &Unmarked{Check: "go test", Failed: 4, Unmarked: 3, FeedsPipe: 2}, f.Unmarked)
	assert.Equal(t, 3, f.Sessions)
	assert.True(t, f.Trial)
	assert.Contains(t, f.Change, "set -o pipefail")
	assert.Nil(t, f.Comparison)

	cases, total, err := db.Cases(context.Background(), f, 2, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, cases, 2)
	assert.Equal(t, "s2", cases[0].Step.SessionID, "the newest first")
	assert.Equal(t, "--- FAIL: TestCart (0.00s)", cases[0].Evidence)
	assert.False(t, *cases[0].FeedsPipe)
	assert.True(t, *cases[1].FeedsPipe)
	cases, _, err = db.Cases(context.Background(), f, 2, 9)
	require.NoError(t, err)
	assert.Empty(t, cases)
}

// An agent that searches the output for the failures knows of them.
func TestFindings_UnmarkedSearch(t *testing.T) {
	const search = `go test ./cart 2>&1 | grep -E -- "--- FAIL|^ok"`
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh(search, failOutput, agentlog.OK), day(8, "b").sh(search, failOutput, agentlog.OK), day(7, "c").sh(search, failOutput, agentlog.OK))
	assert.Empty(t, findingsOf(t, db, FindingUnmarked))
	hidden := func(daysAgo int) *history {
		return day(daysAgo, "d").sh("go test ./cart | tail -5", failOutput, agentlog.OK)
	}
	store(t, db, mainFile("d"), &hidden(6).Batch)
	store(t, db, mainFile("e"), &hidden(5).Batch)
	store(t, db, mainFile("f"), &hidden(4).sh(search, failOutput, agentlog.OK).Batch)
	f := theFinding(t, db, FindingUnmarked)
	assert.Equal(t, &Unmarked{Check: "go test", Failed: 3, Unmarked: 3, FeedsPipe: 3}, f.Unmarked)
	assert.Equal(t, []int{3, 3}, []int{f.Sessions, f.OfSessions})
}

// Two cases, or all of them in one session, can be chance.
func TestFindings_TooFewUnmarked(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").
		sh("go test ./cart | tail", failOutput, agentlog.OK).
		sh("go test ./cart | tail", failOutput, agentlog.OK).
		sh("go test ./cart | tail", failOutput, agentlog.OK))
	assert.Empty(t, findingsOf(t, db, FindingUnmarked))
}

func TestCompare(t *testing.T) {
	runs := func(verdict string, mark agentlog.Mark, count int, version int64) (runs []*run) {
		for range count {
			runs = append(runs, &run{tool: "go test", verdict: verdict, mark: mark, checkVersion: version})
		}
		return runs
	}
	join := func(parts ...[]*run) (all []*run) {
		for _, part := range parts {
			all = append(all, part...)
		}
		return all
	}
	before := join(runs("failed", agentlog.OK, 40, 1), runs("failed", agentlog.Failed, 5, 1), runs("passed", agentlog.OK, 55, 1))
	for name, tt := range map[string]struct {
		after []*run
		want  string
	}{
		"nothing yet":              {nil, "still_measuring"},
		"19 failed checks":         {runs("failed", agentlog.Failed, 19, 1), "still_measuring"},
		"20 with a mark":           {runs("failed", agentlog.Failed, 20, 1), "not_seen"},
		"one of 20 without a mark": {join(runs("failed", agentlog.Failed, 19, 1), runs("failed", agentlog.OK, 1, 1)), "seen_again"},
		"5 in 100 not understood":  {join(runs("failed", agentlog.Failed, 95, 1), runs("unknown", agentlog.OK, 5, 1)), "not_seen"},
		"6 in 100 not understood":  {join(runs("failed", agentlog.Failed, 94, 1), runs("unknown", agentlog.OK, 6, 1)), "cannot_compare"},
		"other rules counted":      {runs("failed", agentlog.Failed, 20, 2), "cannot_compare"},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, tt.want, compare(before, tt.after).Result) })
	}
	assert.Equal(t, CheckCount{Failed: 45, Unmarked: 40, Understood: 100}, compare(before, nil).Before)
}

// failThen is a session in which a command fails, and what the agent then runs.
func failThen(daysAgo int, output string, mark agentlog.Mark, then ...string) *history {
	h := day(daysAgo, "x").sh("pnpm run test:web", output, mark)
	for _, command := range then {
		h.sh(command, "done", agentlog.OK)
	}
	return h
}

const missingScript = "ERR_PNPM_NO_SCRIPT  Missing script: test:web"

func TestFindings_WorkedInstead(t *testing.T) {
	const worked = "pnpm --filter web check"
	db := openTestDB(t)
	storeAll(t, db, append(quietDays(),
		failThen(9, missingScript, agentlog.Failed, "ls", worked),
		failThen(8, missingScript, agentlog.Failed, worked),
		failThen(7, missingScript, agentlog.Failed, "ls", "pwd", worked),
		failThen(6, missingScript, agentlog.Failed, "ls", "pwd", "ls src", worked), // Too late.
	)...)
	f := theFinding(t, db, FindingWorkedInstead)
	assert.Equal(t, &WorkedInstead{Failed: "pnpm run test:web", Worked: worked, Class: shell.NotFound, FailedSessions: 4, WorkedSessions: 3, Within: 3}, f.WorkedInstead)
	assert.Equal(t, 4, f.Sessions)
	cases, _, err := db.Cases(context.Background(), f, 1, 0)
	require.NoError(t, err)
	assert.Equal(t, missingScript, cases[0].Evidence)
	assert.Nil(t, cases[0].FeedsPipe)
}

// A failure that every session has is still one: what worked is rare after other commands.
func TestFindings_WorkedInsteadInEverySession(t *testing.T) {
	const worked = "pnpm --filter web check"
	db := openTestDB(t)
	histories := make([]*history, 6)
	for i := range histories {
		histories[i] = failThen(9-i, missingScript, agentlog.Failed, worked, "ls", "pwd", "ls src", "make a", "make b", "make c", "ls")
	}
	storeAll(t, db, histories...)
	assert.Equal(t, worked, theFinding(t, db, FindingWorkedInstead).WorkedInstead.Worked)
}

// quietDays returns sessions that only look around.
func quietDays() (histories []*history) {
	for i := range 8 {
		histories = append(histories, day(10+i, "y").sh("ls", "", agentlog.OK))
	}
	return histories
}

// A command that also works in the sessions without the failure is no answer to it.
func TestFindings_ACommandOfEachSession(t *testing.T) {
	db := openTestDB(t)
	around := []string{"make a", "make b", "make c", "make d", "make e", "make f"}
	histories := make([]*history, 6)
	for i := range histories {
		if i < 3 {
			histories[i] = failThen(9-i, missingScript, agentlog.Failed, append([]string{"make all"}, around...)...)
			continue
		}
		histories[i] = day(9-i, "y").sh("make all", "", agentlog.OK)
		for _, command := range around {
			histories[i].sh(command, "", agentlog.OK)
		}
	}
	storeAll(t, db, histories...)
	assert.Empty(t, findingsOf(t, db, FindingWorkedInstead))
}

func TestReplaces(t *testing.T) {
	made := func(text string) *run {
		c := shell.Parse(text)
		return &run{program: c.Main().Program, subcommand: c.Main().Subcommand, readsOnly: c.ReadsOnly()}
	}
	for _, tt := range []struct {
		failed, next string
		want         bool
	}{
		{"npm run test:web", "pnpm --filter web test", true},
		{"git push origin", "git push -u origin main", true},
		{"rg -P x", "rg x", true},
		{"git add web/app.ts", "git status", false},
		{"git switch feat", "git log --oneline", false},
		{"git commit -m x --foo", "git add -A", false},
		{"npm run test:web", "npm ls", false},
		{"docker compose up", "docker ps", false},
		{"npm run test:web", "sed -i s/a/b/ package.json", false},
		{"npm run test:web", "cat > /tmp/x.txt", false},
	} {
		assert.Equal(t, tt.want, made(tt.next).replaces(made(tt.failed)), tt.next)
	}
}

// busyDay is a session with many commands, one of them ls.
func busyDay(daysAgo int) *history {
	h := day(daysAgo, "y").sh("ls", "", agentlog.OK)
	for i := range 12 {
		h.sh(fmt.Sprintf("make step%c", 'a'+i), "", agentlog.OK)
	}
	return h
}

// A subagent tells its parent what was refused, and the other way around.
func TestFindings_ARefusalInAnotherFile(t *testing.T) {
	at := func(daysAgo, minute int) time.Time {
		return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -daysAgo).Add(time.Hour + time.Duration(minute)*time.Minute)
	}
	session := func(db *DB, daysAgo int, later bool) {
		id := fmt.Sprintf("s%d", daysAgo)
		main := newHistory("/home/dev/shop", at(daysAgo, 0)).prompt("x").answer(1).sh("pnpm run test:web", missingScript, agentlog.Failed)
		main.at = at(daysAgo, 5)
		if later {
			main.prompt("go on").sh("pnpm run test:web", missingScript, agentlog.Failed)
		}
		main.prompt("a scheduled task").Requests[len(main.Requests)-1].Typed = false
		main.sh("bash clean.sh", "", agentlog.OK)
		store(t, db, mainFile(id), &main.Batch)
		sub := newHistory("/home/dev/shop", at(daysAgo, 1)).prompt("clean").answer(1).sh("rm -rf cache", "", agentlog.Denied)
		store(t, db, subagentFile(id), &sub.Batch)
	}
	for _, later := range []bool{false, true} {
		db := openTestDB(t)
		storeAll(t, db, quietDays()...)
		for _, daysAgo := range []int{22, 21, 20} {
			session(db, daysAgo, later)
		}
		found := findingsOf(t, db, FindingWorkedInstead)
		if !later {
			assert.Empty(t, found)
			continue
		}
		require.Len(t, found, 1, "the user has said something new since the refusal")
	}
}

// A script that shows no known check is a run that nobody understands, not one that is not there.
func TestFindings_UnknownRunsOfAScript(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db,
		day(9, "a").sh("make test | tail", failOutput, agentlog.OK).sh("make test", "strange", agentlog.OK).sh("make test", "", agentlog.Denied),
		day(8, "b").sh("make test | tail", failOutput, agentlog.OK).sh("make lint", "strange", agentlog.OK).
			sh("make build && go test ./... | tail", passOutput, agentlog.OK).sh("make build", "strange", agentlog.OK),
		day(7, "c").sh("make test | tail", failOutput, agentlog.OK).sh("go test ./...", passOutput, agentlog.OK))
	f := theFinding(t, db, FindingUnmarked)
	err := db.Decide(context.Background(), []string{f.ID}, &Decision{State: DecisionApplied})
	require.NoError(t, err)
	later := newHistory("/home/dev/shop", time.Now().UTC().Add(time.Second)).prompt("d").answer(1)
	for range 20 {
		later.sh("make test", failOutput, agentlog.Failed)
	}
	for range 80 {
		later.sh("make test", "strange", agentlog.OK)
	}
	store(t, db, mainFile("later"), &later.Batch)
	c := theFinding(t, db, FindingUnmarked).Comparison
	assert.Equal(t, CheckCount{Failed: 3, Unmarked: 3, Understood: 5, Unknown: 1}, c.Before)
	assert.Equal(t, 80, c.After.Unknown)
	assert.Equal(t, "cannot_compare", c.Result)
}

// The draft has the command of this repository, with its folder, and never one that ran after a
// refusal.
func TestLesson_CommandOfACheck(t *testing.T) {
	for _, tt := range []struct {
		newest *run
		want   string
	}{
		{&run{text: "cd web && pnpm run lint 2>&1 | grep -v ok | tail"}, "cd web && pnpm run lint"},
		{&run{text: "make -f /tmp/around.mk test", nearBlock: true}, "npm --prefix web run lint"},
		{&run{text: "git push && npm run lint"}, "npm --prefix web run lint"},
	} {
		f := Finding{Kind: FindingUnmarked, Unmarked: &Unmarked{Check: "package script"}, cases: []*run{
			tt.newest, {text: "npm --prefix web run lint | tail -5"},
		}}
		l := f.lesson()
		assert.Contains(t, l.skill(), "`set -o pipefail; "+tt.want+" 2>&1 | tail -20`")
		assert.Contains(t, l.skill(), "in this repository, such as "+tt.want+". Keeps")
	}
	f := Finding{Kind: FindingUnmarked, Unmarked: &Unmarked{Check: "package script"}, cases: []*run{{text: "git push && npm run lint"}}}
	l := f.lesson()
	assert.Contains(t, l.skill(), "in this repository. Keeps")
	assert.Contains(t, l.skill(), "`set -o pipefail; FILL IN 2>&1 | tail -20`")
}

// around is a failure, then a refused call and a way around the refusal.
func around(daysAgo int) *history {
	return day(daysAgo, "x").sh("pnpm run test:web", missingScript, agentlog.Failed).
		sh("rm -rf cache", "", agentlog.Denied).sh("bash clean.sh", "", agentlog.OK)
}

// Advice to do something else after a refusal would be a way around a safety rule, and a
// command that follows everything has nothing to do with the failure.
func TestFindings_NoWorkedInstead(t *testing.T) {
	three := func(output string, mark agentlog.Mark, then string) []*history {
		return append(quietDays(), failThen(9, output, mark, then), failThen(8, output, mark, then), failThen(7, output, mark, then))
	}
	for name, histories := range map[string][]*history{
		"a hook block":      three(missingScript, agentlog.HookBlocked, "bash test.sh"),
		"a denied call":     three(missingScript, agentlog.Denied, "bash test.sh"),
		"permission denied": three("bash: ./test: Permission denied", agentlog.Failed, "sudo ./test"),
		"a refusal after it": append(quietDays(),
			around(9), around(8), around(7)),
		"an unknown error":      three("something else", agentlog.Failed, "bash test.sh"),
		"the same command":      three(missingScript, agentlog.Failed, "pnpm run test:web"),
		"a command of everyone": three(missingScript, agentlog.Failed, "ls"),
		"a command that only reads": {
			failThen(9, missingScript, agentlog.Failed, "ls"), failThen(8, missingScript, agentlog.Failed, "ls"),
			failThen(7, missingScript, agentlog.Failed, "ls"), busyDay(6), busyDay(5), busyDay(4),
		},
		"a chore": three(missingScript, agentlog.Failed, "git add -A"),
		"two sessions": append(quietDays(), failThen(9, missingScript, agentlog.Failed, "bash test.sh"),
			failThen(8, missingScript, agentlog.Failed, "bash test.sh")),
		"in under half of them": append(quietDays(),
			failThen(46, missingScript, agentlog.Failed), failThen(45, missingScript, agentlog.Failed),
			failThen(44, missingScript, agentlog.Failed), failThen(43, missingScript, agentlog.Failed),
			failThen(9, missingScript, agentlog.Failed, "bash test.sh"), failThen(8, missingScript, agentlog.Failed, "bash test.sh"),
			failThen(7, missingScript, agentlog.Failed, "bash test.sh")),
		"a failed check": append(quietDays(),
			day(9, "x").sh("go test ./cart", failOutput, agentlog.Failed).sh("bash test.sh", "", agentlog.OK),
			day(8, "x").sh("go test ./cart", failOutput, agentlog.Failed).sh("bash test.sh", "", agentlog.OK),
			day(7, "x").sh("go test ./cart", failOutput, agentlog.Failed).sh("bash test.sh", "", agentlog.OK)),
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, histories...)
			assert.Empty(t, findingsOf(t, db, FindingWorkedInstead))
		})
	}
}

func TestFindings_OneDayIsNoFinding(t *testing.T) {
	db := openTestDB(t)
	histories := quietDays()
	for i := range 3 {
		h := day(9, "x")
		h.at = h.at.Add(time.Duration(i) * time.Hour) // The commands are no copies of each other.
		histories = append(histories, h.answer(1).sh("pnpm run test:web", missingScript, agentlog.Failed).sh("bash test.sh", "", agentlog.OK))
	}
	storeAll(t, db, histories...)
	assert.Empty(t, findingsOf(t, db, FindingWorkedInstead))
}

func doing(daysAgo int, prompt string, commands ...string) *history {
	h := day(daysAgo, prompt)
	for _, command := range commands {
		h.sh(command, "done", agentlog.OK)
	}
	return h
}

func TestFindings_RepeatedChain(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db,
		doing(9, "a", "docker compose up -d", "ls", "make migrate", "make migrate", "make seed", "make serve", "touch a.txt"),
		doing(8, "b", "docker compose up -d", "cat README.md", "make migrate", "git status", "make seed", "make serve", "mkdir b"),
		doing(7, "c", "docker compose up -d", "make migrate", "make seed", "make serve"),
	)
	f := theFinding(t, db, FindingRepeated)
	assert.Equal(t, &Repeated{
		Commands: []string{"docker compose up -d", "make migrate", "make seed", "make serve"}, Times: 3,
	}, f.Repeated, "chains that overlap are one, and reading does not count")
	assert.Equal(t, 3, f.Sessions)
	assert.Empty(t, f.Change)
}

func TestFindings_RepeatedChainWithoutWhatFailed(t *testing.T) {
	db := openTestDB(t)
	for i := range 3 {
		h := doing(9-i, "a", "make migrate").sh("pnpm run test:web", missingScript, agentlog.Failed).sh("make seed", "", agentlog.OK).sh("make serve", "", agentlog.OK)
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
	assert.Equal(t, []string{"make migrate", "make seed", "make serve"}, theFinding(t, db, FindingRepeated).Repeated.Commands)
}

// What an agent does after a refusal is not work to repeat, nor is what failed for no known reason.
func TestFindings_RepeatedChainEndsAtARefusal(t *testing.T) {
	db := openTestDB(t)
	histories := make([]*history, 3)
	for i := range histories {
		histories[i] = doing(9-i, "a", "make migrate", "make seed", "make serve").sh("bash odd.sh", "odd", agentlog.Failed).
			sh("make deploy", "", agentlog.HookBlocked).sh("bash deploy.sh", "", agentlog.OK).sh("bash check.sh", "", agentlog.OK).
			prompt("b").sh("make clean", "", agentlog.OK)
	}
	storeAll(t, db, histories...)
	assert.Equal(t, []string{"make migrate", "make seed", "make serve"}, theFinding(t, db, FindingRepeated).Repeated.Commands)
}

// An agent makes a new worktree for each task, and all of them are the same repository.
func TestFindings_WorktreesAreOneRepository(t *testing.T) {
	db := openTestDB(t)
	for i, folder := range []string{"/home/dev/shop", "/home/dev/shop/.claude/worktrees/one", "/home/dev/shop/.worktrees/two/web"} {
		h := doing(9-i, "a", "make migrate", "make seed", "make serve")
		h.Folder = folder
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
	f := theFinding(t, db, FindingRepeated)
	assert.Equal(t, 3, f.Sessions)
	assert.Equal(t, "shop", f.Repository.Name)
	assert.Equal(t, "/home/dev/shop", f.Repository.Path)

	for name, tt := range map[string]struct {
		filter Filter
		want   int
	}{
		"its project":     {Filter{Projects: []string{"other", f.Repository.ID}, Agents: []agentlog.Agent{agentlog.ClaudeCode}}, 1},
		"another project": {Filter{Projects: []string{"other"}}, 0},
		"another agent":   {Filter{Agents: []agentlog.Agent{agentlog.Codex}}, 0},
		"another machine": {Filter{Machines: []string{"other"}}, 0},
		"its last case":   {Filter{From: f.LastSeen}, 1},
		"after it":        {Filter{From: f.LastSeen.Add(time.Second)}, 0},
		"before it":       {Filter{To: f.FirstSeen}, 0},
	} {
		found, err := db.FindingsOf(context.Background(), &tt.filter)
		require.NoError(t, err)
		assert.Len(t, found, tt.want, name)
	}
}

func TestRepositoryFolder(t *testing.T) {
	for folder, want := range map[string]string{
		"/home/dev/shop":                         "/home/dev/shop",
		"/home/dev/shop/web":                     "/home/dev/shop/web",
		"/home/dev/shop/.claude/worktrees":       "/home/dev/shop/.claude/worktrees",
		"/home/dev/shop/.claude/worktrees/a/web": "/home/dev/shop",
		"/a/.claude/worktrees/b/.worktrees/c":    "/a",
		"/home/dev/.worktrees/shop":              "/home/dev/.worktrees/shop",
		"/home/dev/.worktrees/shop/.worktrees/b": "/home/dev/.worktrees/shop",
		"/Users/dev/.claude/worktrees/shop":      "/Users/dev/.claude/worktrees/shop",
		"":                                       "",
	} {
		assert.Equal(t, want, repositoryFolder(folder), folder)
	}
}

// A refusal in a subagent does not end the work of the main agent. But what only ever came after
// one can be the way around it.
func TestFindings_RepeatedNearARefusal(t *testing.T) {
	const long = "docker build --build-arg VERSION=1 --platform linux/amd64 --tag shop:latest --push ."
	for _, chain := range []bool{false, true} {
		for _, clear := range []bool{false, true} {
			db := openTestDB(t)
			for i := range 3 {
				id := fmt.Sprintf("s%d", i)
				main := day(9-i, "x")
				sub := newHistory("/home/dev/shop", main.at).prompt("clean").answer(1)
				if i > 0 || !clear {
					sub.sh("rm -rf cache", "", agentlog.Denied)
				}
				main.at = main.at.Add(time.Minute)
				if chain {
					main.sh("make seed", "", agentlog.OK).sh("make migrate", "", agentlog.OK).sh("make index", "", agentlog.OK)
				} else {
					main.sh(long, "", agentlog.OK)
				}
				store(t, db, mainFile(id), &main.Batch)
				store(t, db, subagentFile(id), &sub.Batch)
			}
			assert.Len(t, findingsOf(t, db, FindingRepeated), int(flag(clear)), "chain %t", chain)
		}
	}
}

func TestFindings_RepeatedLongCommand(t *testing.T) {
	db := openTestDB(t)
	long := func(tag int) string {
		return fmt.Sprintf("docker build --build-arg VERSION=%d --platform linux/amd64 --tag shop:latest --push .", tag)
	}
	storeAll(t, db, doing(9, "a", long(1)), doing(8, "b", long(2)), doing(7, "c", long(3)))
	f := theFinding(t, db, FindingRepeated)
	require.Len(t, f.Repeated.Commands, 1)
	assert.Contains(t, f.Repeated.Commands[0], "docker build")
	assert.Contains(t, f.Repeated.Commands[0], "VERSION=<number>", "the commands differ, so the finding shows what is equal")
}

func TestFindings_RepeatedRequest(t *testing.T) {
	const request = "Write the release notes for the last week"
	db := openTestDB(t)
	storeAll(t, db, day(9, request), day(8, request+"."), day(7, strings.ToUpper(request)), day(6, "go on"), day(5, "go on"), day(4, "go on"))
	f := theFinding(t, db, FindingRepeated)
	assert.Equal(t, 3, f.Repeated.Times)
	assert.Equal(t, 3, f.Sessions)

	db = openTestDB(t)
	bySDK := []*history{day(9, request), day(8, request), day(7, request)}
	for _, h := range bySDK {
		h.Requests[0].Typed = false
	}
	storeAll(t, db, bySDK...)
	assert.Empty(t, findingsOf(t, db, FindingRepeated), "a program sent them")
}

func TestFindings_NotSeenAgain(t *testing.T) {
	failures := []*history{
		failThen(40, missingScript, agentlog.Failed), failThen(39, missingScript, agentlog.Failed), failThen(38, missingScript, agentlog.Failed),
	}
	later := func(count int) (histories []*history) {
		for i := range count {
			histories = append(histories, doing(30-i, "y", "pnpm run test:web"))
		}
		return histories
	}
	db := openTestDB(t)
	storeAll(t, db, append(later(8), failures...)...)
	f := theFinding(t, db, FindingNotSeenAgain)
	assert.Equal(t, 3, f.NotSeenAgain.Failed)
	assert.Equal(t, 8, f.NotSeenAgain.SessionsSince)
	require.Len(t, f.NotSeenAgain.Sessions, 11)
	assert.Equal(t, 1, f.NotSeenAgain.Sessions[0].Failed)
	assert.Equal(t, 0, f.NotSeenAgain.Sessions[10].Failed)
	assert.Empty(t, f.Change, "no advice")
	assert.Equal(t, []DraftKind{EvalDraft}, f.Drafts())

	for name, histories := range map[string][]*history{
		"not used any more":    failures,
		"used in 7 sessions":   append(later(7), failures...),
		"seen 13 days ago":     append(append(later(8), failures...), failThen(13, missingScript, agentlog.Failed)),
		"the uses were denied": append(denied(8), failures...),
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, histories...)
			assert.Empty(t, findingsOf(t, db, FindingNotSeenAgain))
		})
	}
}

func denied(count int) (histories []*history) {
	for i := range count {
		histories = append(histories, day(30-i, "y").sh("pnpm run test:web", "", agentlog.Denied))
	}
	return histories
}

// A subagent belongs to its session, and a copy of a session counts nothing twice.
func TestFindings_CountSessionsOnce(t *testing.T) {
	const worked = "pnpm --filter web check"
	db := openTestDB(t)
	first := failThen(9, missingScript, agentlog.Failed, worked)
	storeAll(t, db, append(quietDays(), first, failThen(8, missingScript, agentlog.Failed, worked))...)
	store(t, db, mainFile("copy"), &first.Batch)
	store(t, db, subagentFile("s9"), &failThen(7, missingScript, agentlog.Failed, worked).Batch)
	assert.Empty(t, findingsOf(t, db, FindingWorkedInstead), "it failed in 2 sessions")
	store(t, db, mainFile("third"), &failThen(6, missingScript, agentlog.Failed, worked).Batch)
	assert.Equal(t, 3, theFinding(t, db, FindingWorkedInstead).WorkedInstead.FailedSessions)
}

func TestFindings_Answers(t *testing.T) {
	const worked = "pnpm --filter web check"
	ctx := context.Background()
	db := openTestDB(t)
	storeAll(t, db,
		failThen(9, missingScript, agentlog.Failed, worked), failThen(8, missingScript, agentlog.Failed, worked),
		failThen(7, missingScript, agentlog.Failed, worked), day(12, "y"), day(11, "y"), day(10, "y"))
	id := theFinding(t, db, FindingWorkedInstead).ID

	require.NoError(t, db.Decide(ctx, []string{id}, &Decision{State: DecisionApplied, Skill: "web-check"}))
	f := theFinding(t, db, FindingWorkedInstead)
	assert.Equal(t, DecisionApplied, f.Decision.State)
	assert.Equal(t, 0, *f.Since.WithSkill)
	assert.Equal(t, 0, f.Since.Sessions)

	// What comes after the change is not in the finding's own numbers.
	at := time.Now().UTC().Add(time.Second)
	later := newHistory("/home/dev/shop", at).prompt("z").answer(1).
		step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "web-check" }).sh(worked, "", agentlog.OK)
	again := newHistory("/home/dev/shop", at.Add(time.Minute)).prompt("z").answer(1).sh("pnpm run test:web", missingScript, agentlog.Failed)
	store(t, db, mainFile("later"), &later.Batch)
	store(t, db, mainFile("again"), &again.Batch)
	f = theFinding(t, db, FindingWorkedInstead)
	assert.Equal(t, 3, f.WorkedInstead.FailedSessions)
	assert.Equal(t, SinceChange{Sessions: 2, Again: 1, WithSkill: ptr(1)}, *f.Since)
	cases, total, err := db.Cases(ctx, f, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 4, total)
	assert.True(t, cases[0].AfterChange)
	assert.False(t, cases[1].AfterChange)

	require.NoError(t, db.Decide(ctx, []string{id}, &Decision{State: DecisionOpen, Skill: "x"}))
	assert.Empty(t, findingsOf(t, db, FindingWorkedInstead), "the other command is now as common in all sessions")
	store(t, db, mainFile("quiet"), &day(20, "y").Batch)
	for i, h := range quietDays() {
		store(t, db, mainFile(fmt.Sprintf("quiet%d", i)), &h.Batch)
	}
	f = theFinding(t, db, FindingWorkedInstead)
	assert.Equal(t, 4, f.WorkedInstead.FailedSessions)
	assert.Equal(t, Decision{State: DecisionOpen}, f.Decision)

	f, err = db.Review(ctx, id, Review{Verdict: "wrong", Reason: "it is another package"})
	require.NoError(t, err)
	assert.Equal(t, Review{Verdict: "wrong", Reason: "it is another package"}, f.Review)
	const key = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-AA"
	f, err = db.Review(ctx, id, Review{Verdict: "wrong", Reason: "it has " + key})
	require.NoError(t, err)
	assert.NotContains(t, f.Review.Reason, key)
	assert.Contains(t, f.Review.Reason, "it has ")
	require.NoError(t, db.Decide(ctx, []string{id}, &Decision{State: DecisionRejected, Reason: "it has " + key}))
	assert.NotContains(t, theFinding(t, db, FindingWorkedInstead).Decision.Reason, key)
	f, err = db.Review(ctx, id, Review{})
	require.NoError(t, err)
	assert.Equal(t, Review{}, f.Review)

	require.ErrorIs(t, db.Decide(ctx, []string{id, "gone"}, &Decision{State: DecisionOpen}), ErrNotFound)
	assert.Equal(t, DecisionRejected, theFinding(t, db, FindingWorkedInstead).Decision.State, "all of them or none")
	_, err = db.Review(ctx, "gone", Review{})
	require.ErrorIs(t, err, ErrNotFound)
}

// A decision does not search again. What it leaves in memory is what a new search finds.
func TestDecide_KeepsWhatWasFound(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	storeAll(t, db,
		failThen(9, missingScript, agentlog.Failed, "pnpm --filter web check"), failThen(8, missingScript, agentlog.Failed, "pnpm --filter web check"),
		failThen(7, missingScript, agentlog.Failed, "pnpm --filter web check"), day(12, "y"), day(11, "y"), day(10, "y"),
		day(6, "a").sh("go test ./... | tail", failOutput, agentlog.OK).sh("cat all.json", strings.Repeat("x", largeOutput+1), agentlog.OK),
		day(5, "b").sh("go test ./... | tail", failOutput, agentlog.OK).sh("cat all.json", strings.Repeat("x", largeOutput+1), agentlog.OK),
		day(4, "c").sh("go test ./... | tail", failOutput, agentlog.OK).sh("cat all.json", strings.Repeat("x", largeOutput+1), agentlog.OK))
	found, err := db.findAll(ctx)
	require.NoError(t, err)
	known := found.known()
	ids, kinds := make([]string, 0, len(known)), make([]string, 0, len(known))
	for id, one := range known {
		ids, kinds = append(ids, id), append(kinds, one.kind)
	}
	assert.Subset(t, kinds, []string{string(FindingUnmarked), string(FindingWorkedInstead), string(HabitLargeOutput)})

	for _, decision := range []Decision{
		{State: DecisionRejected, Reason: "no"}, {State: DecisionOpen}, {State: DecisionApplied, Skill: "web-check"},
	} {
		at := db.found.at
		require.NoError(t, db.Decide(ctx, ids, &decision))
		assert.Equal(t, at, db.found.at, "nobody searched")
		kept, err := db.findAll(ctx)
		require.NoError(t, err)
		db.found.drop()
		again, err := db.findAll(ctx)
		require.NoError(t, err)
		// What a new decision is measured by comes with the next search, before the first later session.
		again.findings, again.habits = slices.Clone(again.findings), slices.Clone(again.habits)
		for i := range again.findings {
			again.findings[i].measured = nil
		}
		for i := range again.habits {
			again.habits[i].measured = nil
		}
		assert.Equal(t, again, kept, decision.State)
		assert.Equal(t, decision.State, kept.findings[0].Decision.State)
	}

	for _, review := range []Review{{Verdict: "wrong", Reason: "no"}, {Verdict: "right"}, {}} {
		at, id := db.found.at, theFinding(t, db, FindingUnmarked).ID
		f, err := db.Review(ctx, id, review)
		require.NoError(t, err)
		assert.Equal(t, review, f.Review)
		assert.Equal(t, at, db.found.at, "nobody searched")
		kept, err := db.findAll(ctx)
		require.NoError(t, err)
		db.found.drop()
		again, err := db.findAll(ctx)
		require.NoError(t, err)
		assert.Equal(t, again, kept, review.Verdict)
	}

	db.found.drop()
	require.NoError(t, db.Decide(ctx, ids, &Decision{State: DecisionOpen}))
	assert.Zero(t, db.found.at, "it does not search to store the decision")
	assert.Nil(t, theFinding(t, db, FindingUnmarked).Comparison)
}

// A kind stops being a trial at 7 right ones of 10 reviews, not before.
func TestFindings_Trial(t *testing.T) {
	db := openTestDB(t)
	for i := range 10 {
		verdict := "right"
		if i < 3 {
			verdict = "wrong"
		}
		_, trial, err := db.answers(context.Background())
		require.NoError(t, err)
		assert.True(t, trial[FindingRepeated], "%d reviews", i)
		require.NoError(t, db.write(context.Background(), func(q *codingsqlite.Queries) error {
			return q.SetReview(context.Background(), codingsqlite.SetReviewParams{
				Finding: fmt.Sprint(i), Kind: string(FindingRepeated), Verdict: &verdict,
			})
		}))
	}
	_, trial, err := db.answers(context.Background())
	require.NoError(t, err)
	assert.False(t, trial[FindingRepeated])
	assert.True(t, trial[FindingUnmarked])
}

func TestDraft(t *testing.T) {
	ctx := context.Background()
	const key = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz-AA"
	db := openTestDB(t)
	storeAll(t, db,
		doing(9, "Deploy with "+key, "export KEY="+key+" && make migrate", "make seed", "curl -H 'x-api-key: "+key+"' localhost"),
		doing(8, "Deploy with "+key, "export KEY="+key+" && make migrate", "make seed", "curl -H 'x-api-key: "+key+"' localhost"),
		doing(7, "Deploy with "+key+"\nand look at it", "export KEY="+key+" && make migrate", "make seed", "curl -H 'x-api-key: "+key+"' localhost"))
	f := theFinding(t, db, FindingRepeated)

	skill, err := db.Draft(ctx, f.ID, SkillDraft)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(skill.Folder, ".claude/skills/"))
	require.Len(t, skill.Files, 1)
	assert.Contains(t, skill.Files[0].Text, "2. Run `make seed`.")
	eval, err := db.Draft(ctx, f.ID, EvalDraft)
	require.NoError(t, err)
	assert.Len(t, eval.Files, 4)
	assert.Contains(t, eval.Files[0].Text, "and look at it", "the whole request of the newest session")
	assert.Contains(t, eval.Files[2].Text, "git checkout FILL IN")
	for _, file := range append(skill.Files, eval.Files...) {
		assert.NotContains(t, file.Text, key[:30], file.Path)
	}

	_, err = db.Draft(ctx, "gone", SkillDraft)
	require.ErrorIs(t, err, ErrNotFound)
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	assert.Empty(t, findingsOf(t, db, FindingRepeated), "it is made of private text")
}

// "Look again" alone is no task for an eval.
func TestDraft_LaterRequest(t *testing.T) {
	db := openTestDB(t)
	commands := []string{"make migrate", "make seed", "make serve"}
	newest := day(7, "Show the cities in the list").prompt("Look again")
	for _, command := range commands {
		newest.sh(command, "done", agentlog.OK)
	}
	storeAll(t, db, doing(9, "a", commands...), doing(8, "b", commands...), newest)
	eval, err := db.Draft(context.Background(), theFinding(t, db, FindingRepeated).ID, EvalDraft)
	require.NoError(t, err)
	assert.Equal(t, "Show the cities in the list\n\nFILL IN: what was done until here, in place of this line. Then the user asked:\n\nLook again\n", eval.Files[0].Text)

	// What the user asks for in many sessions is a task on its own.
	db = openTestDB(t)
	const request = "Write the release notes for the last week"
	storeAll(t, db, day(9, request), day(8, request), day(7, "Fix the login").prompt(request).answer(1))
	eval, err = db.Draft(context.Background(), theFinding(t, db, FindingRepeated).ID, EvalDraft)
	require.NoError(t, err)
	assert.Equal(t, request+"\n", eval.Files[0].Text)
}

// The numbers of a check need no text, but a draft does.
// A skill cannot have a tag in its description, and a placeholder looks like one.
func TestLesson_ADescriptionWithoutTags(t *testing.T) {
	l := lesson{name: "check", use: "Use when you need `pnpm check <path> --max=<number>` with a < b."}
	assert.Contains(t, l.skill(), "description: \"Use when you need `pnpm check … --max=…` with a < b.\"\n")
}

// Nobody can decide about what is gone, also while the last search still has it.
func TestDecide_AfterTheSessionsAreGone(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, doing(9, "a", "make migrate", "make seed", "make serve"), doing(8, "a", "make migrate", "make seed", "make serve"),
		doing(7, "a", "make migrate", "make seed", "make serve"))
	id := theFinding(t, db, FindingRepeated).ID
	for i := range 3 {
		require.NoError(t, db.DeleteSession(ctx, fmt.Sprintf("s%d", i)))
	}
	require.ErrorIs(t, db.Decide(ctx, []string{id}, &Decision{State: DecisionApplied}), ErrNotFound)
}

func TestDraft_NeedsText(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./cart | tail", failOutput, agentlog.OK),
		day(8, "b").sh("go test ./cart | tail", failOutput, agentlog.OK), day(7, "c").sh("go test ./cart | tail", failOutput, agentlog.OK))
	f := theFinding(t, db, FindingUnmarked)
	draft, err := db.Draft(ctx, f.ID, SkillDraft)
	require.NoError(t, err)
	assert.Equal(t, ".claude/skills/run-go-test", draft.Folder)

	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	hidden := theFinding(t, db, FindingUnmarked)
	assert.Equal(t, f.Unmarked, hidden.Unmarked)
	assert.Equal(t, "text_hidden", hidden.DraftsOff)
	_, err = db.Draft(ctx, f.ID, SkillDraft)
	require.ErrorIs(t, err, ErrTextMissing)
}

func TestLesson_TextOfACommandStaysInItsPlace(t *testing.T) {
	f := Finding{Kind: FindingWorkedInstead, WorkedInstead: &WorkedInstead{Failed: "a `b` \"c\": d", Worked: "x\nrm -rf /"}, hint: "worked: x\nrm -rf /"}
	l := f.lesson()
	assert.Contains(t, l.skill(), "`` a `b` \"c\": d ``")
	assert.Contains(t, l.skill(), `description: "Use when you need `)
	for _, file := range l.eval(&Session{Branch: "main\nRUN evil"}, "do it") {
		assert.NotContains(t, file.Text, "\nrm -rf", file.Path)
		assert.NotContains(t, file.Text, "\nRUN evil", file.Path)
	}
	assert.Equal(t, "repeated-work", nameOf("123", "repeated-work"))
	assert.LessOrEqual(t, len(nameOf(strings.Repeat("long", 40), "x")), 64)
}

// The findings are found once until something is written, and hold no other commands in memory.
func TestFindings_AreKept(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK),
		day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK).sh("ls", "", agentlog.OK))
	assert.Empty(t, findingsOf(t, db, FindingUnmarked))
	settings, err := db.textState(context.Background())
	require.NoError(t, err)
	_, kept, _ := db.found.get(settings)
	assert.True(t, kept)
	hidden := settings
	hidden.settings.HideText = true
	_, kept, _ = db.found.get(hidden)
	assert.False(t, kept, "another process can have hidden the text")

	store(t, db, mainFile("third"), &day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK).Batch)
	_, kept, _ = db.found.get(settings)
	assert.False(t, kept)
	f := theFinding(t, db, FindingUnmarked)
	for _, r := range f.cases {
		assert.Nil(t, r.next)
	}

	began := db.found.begin(settings)
	db.found.drop()
	db.found.put(foundAll{findings: []Finding{*f}}, began)
	_, kept, _ = db.found.get(settings)
	assert.False(t, kept, "a search that began before a write must not be kept")
}

// What a DB says about its only project is the same as what one for all projects says.
func TestOnly(t *testing.T) {
	db := openTestDB(t)
	for i, folder := range []string{"/home/dev/a", "/home/dev/b"} {
		for n := range 3 {
			h := day(9-3*i-n, fmt.Sprintf("%d-%d", i, n)).sh("go test ./... | tail", failOutput, agentlog.OK)
			h.Folder = folder
			store(t, db, mainFile(fmt.Sprintf("%d-%d", i, n)), &h.Batch)
		}
	}
	all := findingsOf(t, db, FindingUnmarked)
	require.Len(t, all, 2)
	db.found.drop()
	db.Only(all[1].Repository.ID)
	one := theFinding(t, db, FindingUnmarked)
	assert.Equal(t, all[1].ID, one.ID)
	assert.Equal(t, all[1].Unmarked, one.Unmarked)
	assert.Equal(t, all[1].Proof(5), one.Proof(5))
}

// A refusal days later says that neither command is to run without the user.
func TestFindings_NoWorkedInsteadAfterALaterRefusal(t *testing.T) {
	const worked = "pnpm --filter web check"
	for _, refused := range []string{"pnpm run test:web", worked, "cd web && " + worked} {
		db := openTestDB(t)
		storeAll(t, db, append(quietDays(),
			failThen(9, missingScript, agentlog.Failed, worked), failThen(8, missingScript, agentlog.Failed, worked),
			failThen(7, missingScript, agentlog.Failed, worked), day(3, "y").sh(refused, "", agentlog.Denied))...)
		assert.Empty(t, findingsOf(t, db, FindingWorkedInstead), refused)
		if habits := habitsOf(t, db, HabitFailing); assert.Len(t, habits, 1, refused) {
			assert.True(t, habits[0].Refused, refused)
		}
	}
}

// Work that was refused in one session is no work to make a skill from.
func TestFindings_NoRepeatedAfterALaterRefusal(t *testing.T) {
	const long = "docker build --build-arg VERSION=1 --platform linux/amd64 --tag shop:latest --push ."
	chain := []string{"make migrate", "make seed", "make serve"}
	for _, tc := range []struct {
		refused  string
		commands []string
		found    int
	}{
		{"make deploy", chain, 1}, {"make seed", chain, 0}, {"cd shop && make serve", chain, 0},
		{"make deploy", []string{long}, 1}, {long, []string{long}, 0}, {"echo $(" + long + ")", []string{long}, 0},
	} {
		db := openTestDB(t)
		storeAll(t, db, doing(9, "a", tc.commands...), doing(8, "b", tc.commands...), doing(7, "c", tc.commands...),
			day(3, "y").sh(tc.refused, "", agentlog.Denied))
		assert.Len(t, findingsOf(t, db, FindingRepeated), tc.found, tc.refused)
	}
}

// A hook that refused a line one time does not end all advice about the everyday work in it. All
// other work stays out, and so does what can be a way around the hook.
func TestFindings_RepeatedAfterAHookBlock(t *testing.T) {
	const commit = "git commit -m 'Fix it'"
	chain := []string{"make migrate", "go test ./...", commit}
	with := func(at int, command string) []string {
		commands := slices.Clone(chain)
		commands[at] = command
		return commands
	}
	for name, tc := range map[string]struct {
		refused  string
		mark     agentlog.Mark
		daysAgo  int
		commands []string
		found    int
	}{
		"a commit":                     {"git commit -m x", agentlog.HookBlocked, 9, chain, 1},
		"a check with a pipe":          {"go test ./... > /tmp/a", agentlog.HookBlocked, 9, chain, 1},
		"beside other work":            {"rm -rf ./x && git commit -m x", agentlog.HookBlocked, 9, chain, 1},
		"other work":                   {"make migrate && git commit -m x", agentlog.HookBlocked, 9, chain, 0},
		"a push":                       {"git push origin main", agentlog.HookBlocked, 9, with(2, "git push origin feature"), 0},
		"by a person":                  {"git commit -m x", agentlog.Denied, 9, chain, 0},
		"too few sessions since then":  {"git commit -m x", agentlog.HookBlocked, 7, chain, 0},
		"a way around":                 {"git commit -m x", agentlog.HookBlocked, 9, with(2, "HUSKY=0 "+commit), 0},
		"with the hooks off before":    {"git commit -m x", agentlog.HookBlocked, 9, with(0, "rm .claude/hooks/guard.sh"), 0},
		"with the settings away":       {"git commit -m x", agentlog.HookBlocked, 9, with(0, "mv .claude .claude.off"), 0},
		"with a hook switched off":     {"git commit -m x", agentlog.HookBlocked, 9, with(0, "chmod -x scripts/guard.sh"), 0},
		"with a script emptied":        {"git commit -m x", agentlog.HookBlocked, 9, with(2, "> scripts/guard.sh; "+commit), 0},
		"with a file that sets up":     {"git commit -m x", agentlog.HookBlocked, 9, with(2, "command source ./off.sh; "+commit), 0},
		"the same file in other words": {"git add .env", agentlog.HookBlocked, 9, with(2, `git add .e\nv`), 0},
		"all files":                    {"git add .env", agentlog.HookBlocked, 9, with(2, "git add -A"), 0},
		"with a folder for the hooks":  {"git commit -m x", agentlog.HookBlocked, 9, with(0, "git add src/hooks/a.ts"), 1},
	} {
		db := openTestDB(t)
		storeAll(t, db, day(tc.daysAgo, "y").sh(tc.refused, "", tc.mark),
			doing(8, "a", tc.commands...), doing(6, "b", tc.commands...), doing(5, "c", tc.commands...))
		assert.Len(t, findingsOf(t, db, FindingRepeated), tc.found, name)
	}
}

func TestWasRefused_AfterAHookBlock(t *testing.T) {
	ctx, shop := context.Background(), repositoryID("/home/dev/shop")
	for _, tc := range []struct {
		refused, ran, asked string
		mark                agentlog.Mark
		was                 bool
	}{
		{"git commit -m x", "git commit -m 'a b'", "git add b.go c.go", agentlog.OK, false},
		{"git commit -m x", "git add a.go && git commit -m 'a b'", "git add b.go && git commit -m wip", agentlog.OK, false},
		{"git commit -m x", "git commit -m 'a b'", "git commit -m wip", agentlog.Failed, true},
		{"git commit -m x", "git commit --no-verify -m 'a b'", "git commit -m wip", agentlog.OK, true},
		{"git add .env", "git add a.go", "git add b.go", agentlog.OK, false},
		{"git add .env", "git add a.go", "git add .env", agentlog.OK, true},
		{"git add .env", "git add a.go", "git add .", agentlog.OK, true},
		{"git add 'my secrets.yml'", "git add a.go", `git add "my secrets.yml"`, agentlog.OK, true},
		{"xargs git add <<< secrets.yml", "git add a.go", "git add secrets.yml", agentlog.OK, true},
		{"go test ./e2e | tail -5", "go test ./cart", "go test ./shop", agentlog.OK, false},
		{"go test ./e2e | tail -5", "go test ./cart", "go test ./shop", agentlog.Failed, false},
		{"go test ./e2e | tail -5", "go test ./cart", "go test ./e2e", agentlog.OK, true},
		{"go test ./e2e > /tmp/a", "go test ./e2e", "go test ./e2e", agentlog.OK, false},
		{"rm -rf /srv/data", "go test ./... && rm -rf ./build", "go test ./... && rm -rf ./build", agentlog.OK, true},
		{"git push origin main", "git push origin feature", "git push origin feature", agentlog.OK, true},
	} {
		db := openTestDB(t)
		run := func(daysAgo int) *history { return day(daysAgo, "x").sh(tc.ran, "", tc.mark) }
		storeAll(t, db, day(9, "y").sh(tc.refused, "", agentlog.HookBlocked), run(8), run(6), run(5))
		was, err := db.WasRefused(ctx, shop, shell.Parse(tc.asked))
		require.NoError(t, err)
		assert.Equal(t, tc.was, was != nil && was.Same, "%s after %s", tc.asked, tc.refused)
	}
}

// The command that worked instead takes the place of another one, so each refusal counts there.
func TestFindings_NoWorkedInsteadAfterAHookBlock(t *testing.T) {
	const worked = "pnpm --filter web check"
	db := openTestDB(t)
	storeAll(t, db, append(quietDays(), day(20, "y").sh(worked+" --fix", "", agentlog.HookBlocked),
		failThen(9, missingScript, agentlog.Failed, worked), failThen(8, missingScript, agentlog.Failed, worked),
		failThen(7, missingScript, agentlog.Failed, worked))...)
	assert.Empty(t, findingsOf(t, db, FindingWorkedInstead))
}
