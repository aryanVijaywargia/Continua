package coding

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Nothing that a history says is in the report, wherever it says it.
func TestWriteReport(t *testing.T) {
	db := openTestDB(t)
	batch := privateBatch()
	batch.Version, batch.Versions = "canary", []string{"canary", "2.1.0"}
	batch.Unknowns = []agentlog.Unknown{{Level: "record_type", Name: "canary-record", Count: 3, Version: "canary"}}
	batch.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "canary-skill"}}
	batch.Steps[0].Name, batch.Steps[1].Skill = "canary-model", "canary-skill"
	store(t, db, mainFile("canary-session"), batch)
	storeAll(t, db,
		day(9, "canary").sh("go test ./canary | tail", failOutput+" canary", agentlog.OK),
		day(8, "canary").sh("go test ./canary | tail", failOutput, agentlog.OK),
		day(7, "canary").sh("go test ./canary | tail", failOutput, agentlog.OK))

	var out strings.Builder
	require.NoError(t, db.WriteReport(context.Background(), &out))
	report := out.String()
	assert.NotContains(t, report, "canary")
	assert.NotContains(t, report, "/home")
	assert.Contains(t, report, "Sessions: 4,")
	assert.Contains(t, report, "  version 2.1.0: 1 sessions\n")
	assert.Contains(t, report, "  unknown key (record_type): 3 times, first in another version\n")
	assert.Contains(t, report, "check go test: 3 understood, 0 unknown, 3 failed, 3 of them without a mark\n")
	assert.Contains(t, report, "finding unmarked_failures (not reviewed): 1\n")
	assert.Contains(t, report, "repeated work, project 1 (claude_code): ")
}

func TestReportRepeated(t *testing.T) {
	db := openTestDB(t)
	ship := func(daysAgo int, prompt, test string) *history {
		return day(daysAgo, prompt).sh(test, "", agentlog.OK).sh("git add a.go", "", agentlog.OK).sh("rm -rf ./dist", "", agentlog.OK).
			sh("npm run build", "", agentlog.OK).sh("npm run ship -- --note 'x'", "", agentlog.OK)
	}
	storeAll(t, db, ship(9, "Please ship the web console to staging", "npm run lint"), ship(8, "ship web console to staging now", "make check"),
		ship(7, "Can you ship the console for the web to staging?", "make other").sh("terraform apply", "", agentlog.Denied))
	var out strings.Builder
	require.NoError(t, db.WriteReport(context.Background(), &out))
	for _, says := range []string{
		"project 1 (claude_code): 3 sessions, ", "requests: 3 typed, 0 too short", "the same words: 0 in 2 sessions",
		"similar words: 1 in 2 sessions, 1 in 3, 1 of them on 2 days, the largest in 3 sessions",
		"3 equal programs in one request, with the rules about refusals: 1 in 2 sessions, 1 in 3, 1 of them",
	} {
		assert.Contains(t, out.String(), says)
	}
}

// Checks and commits after a refusal of something else count in a line of their own.
func TestReportRepeated_AfterARefusal(t *testing.T) {
	db := openTestDB(t)
	work := func(daysAgo int) *history {
		return day(daysAgo, "Ship the web console to staging").sh("terraform apply", "", agentlog.Denied).sh("go test ./...", "ok  \texample.com/a\t0.1s", agentlog.OK).
			sh("git add a.go", "", agentlog.OK).sh("git commit -m 'x'", "", agentlog.OK)
	}
	storeAll(t, db, work(9), work(8), work(7))
	var out strings.Builder
	require.NoError(t, db.WriteReport(context.Background(), &out))
	assert.Contains(t, out.String(), "3 equal programs in a row, with the rules about refusals: 0 in 2 sessions")
	assert.Contains(t, out.String(), "3 equal programs in a row, only checks, commits and git add: 1 in 2 sessions, 1 in 3, 1 of them on 2 days")
	assert.Contains(t, out.String(), "12 after a refusal (9 of them ran and are only a check, a commit or git add, some with a build)")
}

// The report plays a reminder before refused commands on the past, and counts both kinds of mistakes.
func TestReportRefused(t *testing.T) {
	db := openTestDB(t)
	const no = "The user doesn't want to proceed with this tool use. The tool use was rejected."
	storeAll(t, db,
		day(20, "Post it").sh("./dev post --all", no, agentlog.Denied).sh("./dev post north", "posted", agentlog.OK),
		day(19, "Post it").sh("./dev check && ./dev post --all", no, agentlog.Denied),
		day(18, "Post it").sh("./dev post north", "posted", agentlog.OK), // It is less than what was refused.
		day(17, "Post it").sh("./dev post --all --quiet", no, agentlog.Denied).prompt("No").answer(2).sh("./dev post --all", no, agentlog.Denied),
		day(16, "Post it to all").sh("./dev post --all", "posted", agentlog.OK), // Now the user wants it.
		day(15, "Post it").sh("./dev post --all", "posted", agentlog.OK),
		day(14, "Merge").sh("gh pr merge 11", no, agentlog.Denied),
		day(13, "Merge").sh("gh pr merge 12", no, agentlog.Denied),
		day(12, "Merge").sh("gh pr merge 13", "Permission to use Bash has been denied.", agentlog.Denied),
	)
	var out strings.Builder
	require.NoError(t, db.WriteReport(context.Background(), &out))
	report := out.String()
	assert.Contains(t, report, "refused commands, of 11 in 9 sessions:\n  claude_code: 6 by a person, 1 by a rule or the agent, 0 by a hook, 0 unknown\n")
	for _, says := range []string{
		`at least 2 sessions, the same words and maybe more: 2 stops in 2 sessions of 1 projects
    of these: 1 refused again, 0 not allowed by something else, 1 ran (at most so many are wrong), 0 ended in another way
    not stopped: 4 that a person refused, 2 of them with something like it in an earlier session`,
		`at least 2 sessions, other paths, numbers and texts too: 3 stops in 3 sessions of 1 projects
    of these: 1 refused again, 1 not allowed by something else, 1 ran`,
		`at least 1 sessions, the same words and maybe more: 3 stops in 3 sessions of 1 projects
    of these: 2 refused again, 0 not allowed by something else, 1 ran`,
	} {
		assert.Contains(t, report, says)
	}
}

// The reminder knows only what was before it, and not what the same session has in its context.
func TestReportRefused_OnlyWhatWasBefore(t *testing.T) {
	const no = "The user doesn't want to proceed with this tool use. The tool use was rejected."
	const both, push = "git add -A && git push --force", "git push --force"
	for name, test := range map[string]struct {
		days []*history
		want string
	}{
		"a part that is refused only later": {
			[]*history{day(9, "Go").sh(both, no, agentlog.Denied), day(8, "Go").sh(push, "", agentlog.OK), day(7, "Go").sh(push, no, agentlog.Denied)},
			"at least 1 sessions, the same words and maybe more: 0 stops",
		},
		"the session itself": {
			[]*history{day(9, "Go").sh(push, no, agentlog.Denied).prompt("Now you may").answer(2).sh(push, "", agentlog.OK), day(8, "Go").sh(push, "", agentlog.OK)},
			"at least 1 sessions, the same words and maybe more: 0 stops",
		},
		"one part of a line does not allow the whole": {
			[]*history{day(9, "Go").sh(both, no, agentlog.Denied), day(8, "Go").sh("git add -A", "", agentlog.OK), day(7, "Go").sh(both, no, agentlog.Denied)},
			"at least 1 sessions, the same work in any way: 2 stops in 2 sessions of 1 projects\n    of these: 1 refused again",
		},
	} {
		db := openTestDB(t)
		storeAll(t, db, test.days...)
		var out strings.Builder
		require.NoError(t, db.WriteReport(context.Background(), &out))
		assert.Contains(t, out.String(), test.want, name)
	}
}

func TestPersonRefused(t *testing.T) {
	const rejected = "The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file)."
	for output, want := range map[string]bool{
		"The user doesn't want to proceed with this tool use. " + rejected + " STOP what you are doing":                                                true,
		"The user doesn't want to proceed with this tool use. " + rejected + " Correction to the text above: this call was stopped while running, not": false,
		"The user doesn't want to take this action right now. STOP what you are doing":                                                                 false,
		"Permission for this tool use was denied. " + rejected + " The user declined it.":                                                              true,
		"Permission for this tool use was denied: it requires interactive approval":                                                                    false,
		"Permission to use Bash has been denied.":                                                                                                      false,
		`exec_command failed: CreateProcess { message: "Rejected(\"rejected by user\")" }`:                                                             true,
		`exec_command failed: CreateProcess { message: "Rejected(\"blocked by policy\")" }`:                                                            false,
		"exec command rejected by user": true,
	} {
		assert.Equal(t, want, personRefused(output), output)
	}
}

func TestSimilar(t *testing.T) {
	texts := []string{
		"Fix the failing tests of the cart", "fix cart tests, they are failing again", "Add a dark mode to the settings page", "go on", "Fix it",
		"The settings page needs a dark mode", "Write release notes for version 12", "release notes for version 13 please",
	}
	requests := make([]*run, len(texts))
	for i, text := range texts {
		requests[i] = &run{text: text}
	}
	groups := make([][]string, 0, len(texts))
	for _, group := range similar(requests) {
		var said []string
		for _, r := range group {
			said = append(said, r.text)
		}
		groups = append(groups, said)
	}
	assert.Equal(t, [][]string{{texts[0], texts[1]}, {texts[2], texts[5]}, {texts[6], texts[7]}}, groups)
}
