package coding

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/shell"
)

func TestEarlierRequests(t *testing.T) {
	db := openTestDB(t)
	const piped = "go test ./cart | tail -5"
	good := func(daysAgo int, prompt string) *history {
		return day(daysAgo, prompt).edits("cart.go").sh("go test ./cart", passOutput, agentlog.OK)
	}
	hidden := func(daysAgo int, prompt string) *history {
		return day(daysAgo, prompt).edits("cart.go").sh(piped, failOutput, agentlog.OK).edits("cart.go").sh("go test ./cart", passOutput, agentlog.OK)
	}
	histories := []*history{
		hidden(9, "Add a discount to the cart"),
		hidden(10, "Add a coupon to the cart").sh(piped, failOutput, agentlog.OK),
		hidden(8, "Round the price of the cart"),
		good(7, "Show the tax in the cart"),
		good(6, "Rename the total of the cart"),
		good(5, "Rename the total of the cart"),
		// These can't run again.
		good(4, "Go on"),
		good(4, "Read https://example.com and build it"),
		good(4, "/fix the cart of the shop"),
		good(4, "Copy the logo in ~/Desktop/logo.png into the shop"),
		day(4, "Look at the cart and explain it").sh("go test ./cart", passOutput, agentlog.OK),
		day(4, "Change the cart without a test run").edits("cart.go"),
		day(4, "Change the cart after the last test").edits("a.go").sh("go test ./cart", passOutput, agentlog.OK).edits("cart.go"),
		day(4, "Leave the cart with a failed test").edits("cart.go").sh("go test ./cart", failOutput, agentlog.Failed),
		good(4, "Look the ticket up and do it").call("mcp__tracker__search", agentlog.OK),
		good(4, "Push the cart to the server").sh("git push", "", agentlog.OK),
		good(4, "Do it without what I refused").sh("rm -rf cart", "", agentlog.Denied),
		good(4, "Work on the cart for a long time").command(sh("sleep 900", "", agentlog.OK), agentlog.OK, 15*time.Minute),
	}
	storeAll(t, db, histories...)
	finding := theFinding(t, db, FindingUnmarked)
	change := &SetupChange{
		Agent: agentlog.ClaudeCode, Kind: "advice", Name: "Use pipefail", Item: "x", Project: "/home/dev/shop", Subject: finding.ID, At: time.Now(),
		Edit: agentsetup.Advice("", filepath.Join(t.TempDir(), "CLAUDE.md"), "Use pipefail"),
	}
	id, err := db.SwitchOff(t.Context(), change)
	require.NoError(t, err)
	change, err = db.SetupChange(t.Context(), id)
	require.NoError(t, err)
	_, err = db.SetupChange(t.Context(), "change_99")
	require.ErrorIs(t, err, ErrNotFound)

	list := func(change *SetupChange, most int) (prompts []string, past *Past) {
		past, err := db.EarlierRequests(t.Context(), change, func(r *EarlierRequest) (bool, error) {
			assert.Equal(t, len(prompts) < 2, r.HadProblem, r.Prompt)
			prompts = append(prompts, r.Prompt)
			return len(prompts) == most, nil
		})
		require.NoError(t, err)
		return prompts, past
	}
	prompts, past := list(change, 0)
	assert.Equal(t, []string{"Round the price of the cart", "Add a discount to the cart", "Rename the total of the cart", "Show the tax in the cart"}, prompts,
		"the ones with the problem first, then the newest, and none twice")
	assert.Equal(t, []Fault{{Kind: "unmarked_failures", Key: "go test"}}, past.Faults)
	assert.Equal(t, []int{7, 3, 3}, []int{past.Sessions, past.Showed, len(past.With)}, "the ones that ran a test")
	prompts, _ = list(change, 1)
	assert.Len(t, prompts, 1)

	other := *change
	other.At = today.AddDate(0, 0, -9).Add(time.Hour)
	_, past = list(&other, 2)
	assert.Equal(t, []int{2, 2}, []int{past.Sessions, past.Showed}, "only what was before the change")
	other = *change
	other.Project = "/home/dev/other"
	prompts, _ = list(&other, 0)
	assert.Empty(t, prompts)
	hasCheck, err := db.HasPassedCheck(t.Context(), &other)
	require.NoError(t, err)
	assert.False(t, hasCheck)
	hasCheck, err = db.HasPassedCheck(t.Context(), change)
	require.NoError(t, err)
	assert.True(t, hasCheck)
	other = *change
	other.Agent = agentlog.Codex
	prompts, _ = list(&other, 0)
	assert.Empty(t, prompts)
}

func TestFault(t *testing.T) {
	t.Parallel()
	large := strings.Repeat("x", largeOutput)
	code := 127
	for name, tt := range map[string]struct {
		fault Fault
		call  FaultCall
		want  bool
	}{
		"a check in a pipe":           {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... | tail -3", Output: passOutput}, true},
		"a check on its own":          {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./...", Output: passOutput}, false},
		"the shell sees the failure":  {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "set -o pipefail; go test ./... | tail -3", Output: passOutput}, false},
		"another command returns":     {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... ; echo done", Output: passOutput}, true},
		"the error is thrown away":    {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... || true", Output: passOutput}, true},
		"a file has the output":       {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... > out.txt 2>&1; tail out.txt", Output: passOutput}, true},
		"the first of two checks":     {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./...; go vet ./...", Output: passOutput}, true},
		"both have to pass":           {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... && go vet ./...", Output: passOutput}, false},
		"a failure without a mark":    {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./...", Output: failOutput}, true},
		"a failure with one":          {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./...", Output: failOutput, Failed: true}, false},
		"a search for failures":       {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "go test ./... | grep FAIL", Output: failOutput}, false},
		"another check":               {Fault{"unmarked_failures", "go test"}, FaultCall{Tool: "Bash", Line: "npx eslint . | tail -3"}, false},
		"the command fails again":     {Fault{"worked_instead", "yarn test not_found"}, FaultCall{Tool: "Bash", Line: "yarn test", Output: "sh: yarn: command not found", Failed: true, ExitCode: &code}, true},
		"it works now":                {Fault{"worked_instead", "yarn test not_found"}, FaultCall{Tool: "Bash", Line: "yarn test", Output: "ok"}, false},
		"a large result":              {Fault{"large_output", workOf(shell.Parse("cat data.json"))}, FaultCall{Tool: "Bash", Line: "cat data.json", Output: large}, true},
		"by its whole path":           {Fault{"large_output", workOf(shell.Parse("cat /p/data.json"))}, FaultCall{Tool: "Bash", Line: "cat /run/data.json", Output: large}, true},
		"a small one":                 {Fault{"large_output", workOf(shell.Parse("cat data.json"))}, FaultCall{Tool: "Bash", Line: "cat data.json", Output: "x"}, false},
		"a large one of another file": {Fault{"large_output", workOf(shell.Parse("cat data.json"))}, FaultCall{Tool: "Bash", Line: "cat b.json", Output: large}, false},
		"a large file":                {Fault{"large_output", "Read /p/a/data.json"}, FaultCall{Tool: "Read", File: "/run/a/data.json", Output: large}, true},
		"another file":                {Fault{"large_output", "Read /p/a/data.json"}, FaultCall{Tool: "Read", File: "/run/data.json", Output: large}, false},
		"a kind without a rule":       {Fault{"long_sessions", ""}, FaultCall{Tool: "Bash", Line: "ls", Output: large}, false},
	} {
		assert.Equal(t, tt.want, tt.fault.CameUp(&tt.call, "/p", "/run"), name)
	}
	test := Fault{"unmarked_failures", "go test"}
	assert.True(t, test.CouldShow(&FaultCall{Tool: "Bash", Line: "go vet ./... && go test ./...", Output: passOutput}))
	assert.False(t, test.CouldShow(&FaultCall{Tool: "Bash", Line: "go vet ./...", Output: ""}), "a run without that check says nothing")
	assert.False(t, test.CouldShow(&FaultCall{Tool: "Edit"}))
	assert.True(t, (&Fault{"large_output", "cat data.json"}).CouldShow(&FaultCall{Tool: "Edit"}))
	for _, tt := range []struct {
		fault Fault
		want  bool
	}{
		{Fault{"unmarked_failures", "go test"}, true},
		{Fault{"worked_instead", "yarn test not_found"}, true},
		{Fault{"large_output", "cat data.json"}, true},
		{Fault{"large_output", "Read /p/data.json"}, true},
		{Fault{"large_output", "Read /other/data.json"}, false},
		{Fault{"large_output", "WebFetch https://example.com"}, false},
		{Fault{"large_output", "mcp__computer_use__get_app_state"}, false},
		{Fault{"large_output", "gh api"}, false},
		{Fault{"long_sessions", ""}, false},
		{Fault{"said_passed", ""}, false},
	} {
		assert.Equal(t, tt.want, tt.fault.CanCount("/p"), tt.fault.Key)
	}
}

func TestWork(t *testing.T) {
	t.Parallel()
	w := &Work{}
	w.Did("Edit", "", false, "")
	assert.Equal(t, Work{}, *w, "a change that failed is none")
	w.Did("Bash", "sed -i s/a/b/ cart.go", true, "")
	w.Did("Bash", "go test ./...", true, shell.Passed)
	w.Did("Bash", "git status", true, "")
	w.Did("Bash", "npx eslint .", true, shell.Unknown)
	assert.Equal(t, Work{Changed: true, Check: shell.Passed, Line: "go test ./..."}, *w)
	w.Did("Bash", "cat > a.go <<'E'\nx\nE", true, "")
	assert.Equal(t, Work{Changed: true}, *w, "nothing looked at the last change")
}

// TestPast_Counts has a check that a script runs, so only its output has the name of the check.
func TestPast_Counts(t *testing.T) {
	db := openTestDB(t)
	const jestPassed, jestFailed = "PASS src/cart.test.js\nTests:       3 passed, 3 total", "FAIL src/cart.test.js\nTests:       1 failed, 2 passed, 3 total"
	const piped, plain = "npm test 2>&1 | tail -5", "npm test"
	histories := []*history{}
	add := func(daysAgo int, line, output string) {
		histories = append(histories, day(daysAgo, fmt.Sprintf("Work on part %d of the cart", len(histories))).edits("cart.js").sh(line, output, agentlog.OK))
	}
	for i := range 4 {
		add(5+i, piped, jestFailed)
	}
	for i := range 5 {
		add(9+i, piped, jestPassed)
	}
	for i := range 3 {
		add(14+i, plain, jestPassed)
	}
	add(130, piped, jestFailed) // Their text is gone.
	add(131, piped, jestFailed)
	add(132, plain, jestPassed)
	storeAll(t, db, histories...)
	expire(t, db)
	finding := theFinding(t, db, FindingUnmarked)
	change := &SetupChange{Agent: agentlog.ClaudeCode, Project: "/home/dev/shop", Subject: finding.ID, At: time.Now()}
	past, err := db.past(t.Context(), change)
	require.NoError(t, err)
	assert.Equal(t, []int{12, 9}, []int{past.Sessions, past.Showed})
}
