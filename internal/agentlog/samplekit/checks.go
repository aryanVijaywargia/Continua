package samplekit

import "time"

// checkOutput has what one tool prints when it passes and when it fails.
type checkOutput struct {
	tool, command string
	passed        string
	// failed is the whole output, and failedTail is what `| tail` leaves of it.
	failed, failedTail string
}

var checkOutputs = []checkOutput{
	{
		tool: "go test", command: "go test ./...",
		passed:     "ok  \texample.com/quill\t0.312s\nok  \texample.com/quill/table\t0.104s",
		failed:     "--- FAIL: TestNestedTable (0.00s)\n    table_test.go:41: got 2 rows, want 3\nFAIL\nFAIL\texample.com/quill/table\t0.108s\nFAIL",
		failedTail: "FAIL\nFAIL\texample.com/quill/table\t0.108s\nFAIL",
	},
	{
		tool: "pytest", command: "pytest -q",
		passed:     "........                                                                 [100%]\n8 passed in 0.42s",
		failed:     "..F.....                                                                 [100%]\n=================================== FAILURES ===================================\nE       assert 2 == 3\n=========================== short test summary info ============================\nFAILED tests/test_table.py::test_nested - assert 2 == 3\n1 failed, 7 passed in 0.51s",
		failedTail: "FAILED tests/test_table.py::test_nested - assert 2 == 3\n1 failed, 7 passed in 0.51s",
	},
	{
		tool: "vitest", command: "npx vitest run",
		passed:     " ✓ src/radar.test.ts (4)\n\n Test Files  1 passed (1)\n      Tests  4 passed (4)",
		failed:     " ❯ src/radar.test.ts (4)\n   × draws the coast\n     → expected 11 to be 12\n\n Test Files  1 failed (1)\n      Tests  1 failed | 3 passed (4)",
		failedTail: " Test Files  1 failed (1)\n      Tests  1 failed | 3 passed (4)",
	},
	{
		// tsc prints nothing when it finds no error, so its output cannot show a pass.
		tool: "tsc", command: "npx tsc --noEmit",
		failed:     "src/radar.ts(18,7): error TS2322: Type 'string' is not assignable to type 'number'.",
		failedTail: "src/radar.ts(18,7): error TS2322: Type 'string' is not assignable to type 'number'.",
	},
	{
		tool: "eslint", command: "npx eslint src",
		failed:     "/home/dev/projects/weather.kiosk/src/radar.ts\n  18:7  error  'coast' is never used  no-unused-vars\n\n✖ 1 problem (1 error, 0 warnings)",
		failedTail: "✖ 1 problem (1 error, 0 warnings)",
	},
	{
		tool: "golangci-lint", command: "golangci-lint run",
		passed:     "0 issues.",
		failed:     "table.go:88:2: ineffectual assignment to row (ineffassign)\n\trow = next\n\t^\n1 issues:\n* ineffassign: 1",
		failedTail: "1 issues:\n* ineffassign: 1",
	},
}

// checkTook is how long each check takes.
const checkTook = 4 * time.Second

// markedCheck is a check whose failure the log marks.
func markedCheck(tool, command, output string) call {
	c := failedBash(command, output, checkTook)
	c.check = &Check{Tool: tool, Verdict: "failed"}
	return c
}

// pipedCheck is a check that failed and whose pipe gave the shell the result of the next
// command, so the log has no error mark.
func pipedCheck(tool, command, output string) call {
	c := bash(command, output, checkTook)
	c.check = &Check{Tool: tool, Verdict: "failed", Unmarked: true, FeedsPipe: true}
	return c
}

// check is a check without an error mark whose output has this verdict.
func check(tool, verdict, command, output string) call {
	c := bash(command, output, checkTook)
	c.check = &Check{Tool: tool, Verdict: verdict, Unmarked: verdict == "failed"}
	return c
}

// checks has one session with every result of every check, and commands that only look like
// a failed check.
func (b *builder) checks() {
	s, t := b.session("checks that failed with and without a mark", parserFolder, "main", 2*time.Hour)
	s.Title = "Get all checks green."
	s.Facts = []string{"unmarked_failures"}
	run := func(calls ...call) {
		t.answer(&answer{tokens: tokens(3, 400, 20_000, 60), calls: calls})
	}

	t.prompt(s.Title)
	for _, c := range checkOutputs {
		passed := "passed"
		if c.passed == "" {
			passed = "unknown"
		}
		run(check(c.tool, passed, c.command, c.passed))
		run(markedCheck(c.tool, c.command, c.failed))
		run(pipedCheck(c.tool, c.command+" 2>&1 | tail -5", c.failedTail))
	}

	t.wait(time.Minute)
	t.prompt("Some of these look strange. Look again.")
	goTest := checkOutputs[0]
	// The options and a wrapper around the same check.
	run(markedCheck("go test", "set -o pipefail; go test ./... | tail -5", goTest.failedTail))
	run(pipedCheck("go test", "bash -lc 'go test ./... | tail -5'", goTest.failedTail))
	run(pipedCheck("go test", "cd table && go test ./... 2>&1 | tee out.log", goTest.failed))
	// The failure is hidden, but not by a pipe.
	run(check("go test", "failed", "go test ./...; echo finished", goTest.failed+"\nfinished"))
	run(check("go test", "unknown", "go test ./... > out.log 2>&1 || true", ""))
	// None of these runs a check.
	run(bash(`grep -rn "FAIL" .`, "./table_test.go:12:// FAIL when the row is short", 30*time.Millisecond))
	run(bash(`echo "run go test ./... and look for FAIL"`, "run go test ./... and look for FAIL", 5*time.Millisecond))
	run(bash("cat > notes.md <<'EOF'\ngo test ./...\n--- FAIL: TestNestedTable (0.00s)\nEOF\ncat notes.md",
		"go test ./...\n--- FAIL: TestNestedTable (0.00s)", 8*time.Millisecond))
	run(bash("tail -5 out.log", goTest.failedTail, 5*time.Millisecond))
	t.answer(&answer{text: "Six checks still fail.", tokens: tokens(3, 300, 21_000, 40)})
	b.add(t)
}
