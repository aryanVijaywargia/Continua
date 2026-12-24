package shell

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheck_RanNothing(t *testing.T) {
	for _, tt := range []struct {
		line, output string
		want         bool
	}{
		{"go test ./cmd", "?   \texample.com/shop/cmd\t[no test files]", true},
		{"go test -run Tide ./...", "ok  \texample.com/shop\t0.005s [no tests to run]\nok  \texample.com/shop/cart\t(cached) [no tests to run]", true},
		{"go test -v -run Tide .", "testing: warning: no tests to run\nPASS\nok  \texample.com/shop\t0.005s [no tests to run]", true},
		{"go test ./...", "?   \texample.com/shop/cmd\t[no test files]\nok  \texample.com/shop\t0.005s", false},
		{"go test ./... | tail -1", "?   \texample.com/shop/cmd\t[no test files]", false}, // The packages above it can have tests.
		{"go test ./...", "", false},
		{"pytest -k tide", "============ 12 deselected in 0.03s ============", true},
		{"pytest tests/none", "no tests ran in 0.01s", true},
		{"pytest -q", "2 skipped in 0.02s", true},
		{"pytest -q", "3 passed, 2 skipped in 0.02s", false},
		{"pytest -q | tail -1", "no tests ran in 0.01s", true},
		{"python3 -m unittest", "\n----------\nRan 0 tests in 0.000s\n\nOK", true},
		{"python3 -m unittest", "\n----------\nRan 4 tests in 0.010s\n\nOK", false},
		{"npx vitest run tide", "No test files found, exiting with code 1", true},
		{"npx vitest run -t tide", " Test Files  2 skipped (2)\n      Tests  15 skipped (15)", true},
		{"npx vitest run", " Test Files  2 passed (2)\n      Tests  15 passed (15)", false},
		{"npx jest tide", "No tests found, exiting with code 1", true},
		{"npx jest -t tide", "Test Suites: 2 skipped, 0 of 2 total\nTests:       5 skipped, 5 total", true},
		{"npx mocha", "\n\n  0 passing (1ms)\n", true},
		{"cargo test tide", "running 0 tests\n\ntest result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 9 filtered out; finished in 0.00s", true},
		{
			"cargo test", "test result: ok. 9 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.10s\n   Doc-tests shop\n" +
				"test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s", false,
		},
		{"bundle exec rspec", "0 examples, 0 failures", true},
		{"npx playwright test tide", "Error: No tests found", true},
		{"go test ./cmd; go test ./cart", "?   \texample.com/shop/cmd\t[no test files]", false},
		{"go test ./cmd && make check", "?   \texample.com/shop/cmd\t[no test files]", false},
		{"for d in cmd cart; do go test ./$d; done", "?   \texample.com/shop/cmd\t[no test files]", false},
		{"cd shop && go test ./cmd", "?   \texample.com/shop/cmd\t[no test files]", true},
		{"go vet ./...", "?   \texample.com/shop/cmd\t[no test files]", false},
	} {
		check := Parse(tt.line).Check(Result{Output: tt.output})
		require.NotNil(t, check, tt.line)
		assert.Equal(t, tt.want, check.RanNothing, "%s\n%s", tt.line, tt.output)
		if tt.want {
			assert.NotEqual(t, Passed, check.Verdict, "%s\n%s", tt.line, tt.output)
		}
	}
	// What is not here can have tests, and what is here passed.
	piped := Parse("cargo test | tail -5").Check(Result{Output: "test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 0 filtered out; finished in 0.00s"})
	assert.Equal(t, Passed, piped.Verdict)
	assert.False(t, piped.RanNothing)
	failed := Parse("go test ./...").Check(Result{Output: "?   \tx/cmd\t[no test files]\n" + goFailed, Marked: true})
	assert.Equal(t, Failed, failed.Verdict)
	assert.False(t, failed.RanNothing)
}

func TestCanTest(t *testing.T) {
	for want, lines := range map[CanTest][]string{
		NoTest: {
			"git status --short", "cat a.go | head", "ls && rg berth", "go build ./...", "go vet ./... && gofmt -l .", "npx tsc --noEmit", "eslint .",
			"sed -i s/a/b/ a.go", "npm install", "pnpm add zod", "mkdir -p out", "gh pr create --title 'All tests pass'", "echo 'go test ./...'",
			"grep -rn 'go test' Makefile", "rm -rf out", "npm ci", "source .venv/bin/activate && ls", ". ~/.nvm/nvm.sh", "git log --oneline -3", "git stash pop",
		},
		ByHook: {"git commit -m 'Fix it'", "git add . && git push", "git rebase main", "git cherry-pick 1a2b"},
		MayTest: {
			"go test ./...", "make", "make lint test", "npm test", "npm run check", "pnpm verify", "./gradlew build", "mvn package", "bash check.sh", "./check.sh",
			"python3 run.py", "docker compose up", "gh run view 12", "ssh box ls", "git status && ./all.sh", `bash -c "$CMD"`, "cat $(./check.sh)", "",
			"./gradlew clean test", "./gradlew clean", "mvn clean install", "make install", "git rebase -x 'go test ./...' main", "git rebase main --exec=make",
			"git bisect run ./check.sh", "source check.sh", ". ./all.sh", "yarn ci", "pnpm run ci", "trap 'make test' EXIT", "tail -20 test.log", "cat /tmp/out", "docker logs app", `awk 'BEGIN{system("make test")}'`, "cat build/reports/tests.xml",
			"git submodule foreach make",
			"find . -name '*.sh' -exec {} ;",
		},
	} {
		for _, line := range lines {
			assert.Equal(t, want, Parse(line).CanTest(), line)
		}
	}
}

func TestChangesFiles(t *testing.T) {
	for _, line := range []string{"go test ./...", "cd shop && go test ./... 2>&1 | tail -5", "git diff | head", "cat a.go", "eslint ."} {
		assert.False(t, Parse(line).ChangesFiles(), line)
	}
	for _, line := range []string{"git stash && go test ./cart; git stash pop", "sed -i s/a/b/ a.go && pytest -q", "./fix.sh", "eslint . --fix", "echo a > b", ""} {
		assert.True(t, Parse(line).ChangesFiles(), line)
	}
}

func TestRunsTests(t *testing.T) {
	for _, name := range []string{"go test", "pytest", "vitest"} {
		assert.True(t, RunsTests(name), name)
	}
	for _, name := range []string{"", "go build", "tsc", "make test"} {
		assert.False(t, RunsTests(name), name)
	}
}

func TestEditsFiles(t *testing.T) {
	for _, line := range []string{"go test ./... > /tmp/out", "cat a.go", "echo a > /dev/null", "echo a > /tmp/b", "echo a > /private/tmp/b", "echo a > $TMPDIR/b", `echo a > "${TMPDIR}/b"`, "git diff", "go test ./... | tee out.txt", ""} {
		assert.False(t, Parse(line).EditsFiles(), line)
	}
	for _, line := range []string{"sed -i s/a/b/ a.go", "echo a > b", "cd shop && printf x >> a.go", "cat > a.go <<'EOF'\npackage a\nEOF"} {
		assert.True(t, Parse(line).EditsFiles(), line)
	}
}

func TestRan(t *testing.T) {
	t.Parallel()
	for line, hides := range map[string]bool{
		"go test ./...":                                     false,
		"cd shop && timeout 60 go test ./...":               false,
		"set -o pipefail; go test ./... | tail":             false,
		"set -e; go test ./...; date":                       false,
		"go test ./... | tail; exit ${PIPESTATUS[0]}":       false,
		"go test ./... > out; rc=$?; tail out; exit $rc":    false,
		"go test ./... || exit 1; date":                     false,
		"go test ./... > out || { tail out; exit 1; }":      false,
		"if ! go test ./...; then exit 1; fi":               false,
		"go test ./... | tail; test ${PIPESTATUS[0]} -eq 0": false,
		"go test ./... | tail":                              true,
		"go test ./...; date":                               true,
		"go test ./... | tail; exit 0":                      true,
		"go test ./... || true":                             true,
		"go test ./...; echo $?":                            true,
		"for d in a b; do go test ./$d; done":               true,
	} {
		ran, got := Parse(line).Ran("go test", "ok  \tshop/cart\t0.1s")
		assert.True(t, ran, line)
		assert.Equal(t, hides, got, line)
	}
	ran, _ := Parse("go vet ./...").Ran("go test", "")
	assert.False(t, ran)
}
