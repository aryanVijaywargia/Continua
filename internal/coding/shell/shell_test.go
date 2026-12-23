package shell

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain_FindsTheProgramThatDoesTheWork(t *testing.T) {
	for line, want := range map[string][2]string{
		"go test ./...":                                             {"go", "test"},
		"cd api && CI=1 go -C tools vet ./...":                      {"go", "vet"},
		"git -C ../quill status":                                    {"git", "status"},
		"cat a.txt | grep x; git commit -m 'go test ./... | tail'":  {"git", "commit"},
		"npm run db:seed":                                           {"npm", "run db:seed"},
		"pnpm --filter api db:seed":                                 {"pnpm", "db:seed"},
		"pnpm --filter web exec vitest run":                         {"vitest", ""},
		"npx --yes tsc --noEmit":                                    {"tsc", ""},
		"env -u HOME A=1 timeout -k 5 60 uv run --with x pytest -q": {"pytest", ""},
		"python3 -m pytest tests":                                   {"pytest", ""},
		"python scripts/load.py --all":                              {"python", "load.py"},
		"node -e 'console.log(1)'":                                  {"node", ""},
		"docker compose -f dev.yml up -d":                           {"docker", "compose up"},
		"gh pr view 12 --json title":                                {"gh", "pr view"},
		"make -j 4 V=1 lint":                                        {"make", "lint"},
		"./gradlew :app:build":                                      {"gradlew", ":app:build"},
		`bash -lc "cd api && go build ./..."`:                       {"go", "build"},
		"ls -la | head":                                             {"ls", ""},
		"sudo":                                                      {"sudo", ""},
		"for f in a b; do deploy $f; done":                          {"deploy", ""},
		"if [ -f x ]; then rm x; fi":                                {"rm", ""},
		"(cd web; vite build) 2>&1 | tail -3":                       {"vite", "build"},
		"cat <<'EOF' > run.sh\ngo test ./...\nEOF\nchmod +x run.sh": {"cat", ""},
		"\\ls": {"ls", ""},
		// The folder of a program can have a version.
		"env GOFLAGS=-v /go/toolchain@v0.0.1-go1.26.0/bin/go test ./...": {"go", "test"},
		"npx vitest@latest run":          {"vitest", ""},
		"npx --yes @scope/tool@1.2 init": {"tool", ""},
		// A variable that the line sets.
		"H=/opt/tools/bin/herder; $H list":                     {"herder", ""},
		"export H=/opt/bin/go && cd api && \"$H\" test ./...":  {"go", "test"},
		"D=/opt/tools; H=$D/bin/go\ntimeout 60 ${H} vet ./...": {"go", "vet"},
		`T="npx --yes tsc"; $T --noEmit`:                       {"tsc", ""},
		`T="/opt/My Tools/lint"; "$T" --all`:                   {"lint", ""},
		"GO=$(which go) && $GO build ./...":                    {"go", "build"},
		"L=$(git rev-parse --show-toplevel)/bin/lint; $L all":  {"lint", ""},
		"A=/opt/bin/go; B=$A; (cd api; $B test)":               {"go", "test"},
		"$(git rev-parse --show-toplevel)/bin/lint all":        {"lint", ""},
		"H=/a/go; $H test; H=/a/go; $H vet":                    {"go", "test"},
		"$H list":                                              {"$H", ""},
		"$(dirname /a/b) list":                                 {"$(dirname /a/b)", ""},
		"H=/a/x; [ -x /b/y ] && H=/b/y; $H list":               {"$H", ""},
		"H=$(cat tool || echo go); $H list":                    {"$H", ""},
		"H=${1:-/a/x}; $H list":                                {"$H", ""},
		"H=/a/x; H+=y; $H list":                                {"$H", ""},
		`T="FOO=word go build"; $T`:                            {"$T", ""},
		`S="all my words"; "$S"`:                               {"$S", ""},
		`H=/a/x; ""$H list`:                                    {"$H", ""},
		"f() { H=rm; }; H=/a/ls; $H x":                         {"$H", ""},
		"H=/a/ls; (( H = 1 )); $H x":                           {"$H", ""},
		"H=/a/ls; printf -vH rm; $H x":                         {"$H", ""},
		`H=/a/x; "\$H" list`:                                   {"$H", ""},
		"H=/a/x; unset H; $H list":                             {"$H", ""},
		"H=/a/x; H=; $H list":                                  {"$H", ""},
		"H=/a/x; H=(npm run); $H list":                         {"$H", ""},
		"H=/a/x; read -r H; $H list":                           {"read", ""},
		"H=/a/ls; for H in rm mv; do $H x; done":               {"$H", ""},
		"H=/a/x; source env.sh; $H list":                       {"$H", ""},
		"H=/a/x; bash -c '$H list'":                            {"$H", ""},
		"bash -c 'H=/a/x'; $H list":                            {"$H", ""},
		"H=/a/" + strings.Repeat("x", 2000) + "; $H list":      {"$H", ""},
		"H=/a/x go; $H list":                                   {"go", ""},
	} {
		main := Parse(line).Main()
		if assert.NotNil(t, main, line) {
			assert.Equal(t, want, [2]string{main.Program, main.Subcommand}, line)
		}
	}
}

func TestParse_CutOffLine(t *testing.T) {
	for _, line := range []string{
		"python -m", "python3 -W ignore -m", "python -m unittest", "bash -o", "bash -c", "xargs -n", "git -C", "docker compose -f", "env -u",
		"timeout -s", "make -j", "npm -w", "yarn workspace", "npx -p", "node -e", "sed -e", "go test ./... | tail -n", "echo",
	} {
		words := strings.Fields(line)
		for n := range words {
			parsed := Parse(strings.Join(words[:n+1], " "))
			parsed.Main()
			parsed.ReadsOnly()
			parsed.Normalized()
			parsed.Check(Result{Output: goFailed, Marked: true})
		}
	}
	assert.NotNil(t, Parse("python3 -m").Main())
}

func TestParse_LineThatIsNoShell(t *testing.T) {
	for _, text := range []string{"", "   ", "echo 'half", "a && ", "# only a comment", strings.Repeat("a ", maxLine)} {
		line := Parse(text)
		assert.Nil(t, line.Main(), text[:min(len(text), 20)])
		assert.Nil(t, line.Check(Result{Output: "--- FAIL: TestA"}))
		assert.Empty(t, line.Normalized())
	}
}

const (
	goFailed = "--- FAIL: TestNestedTable (0.00s)\n    table_test.go:41: got 2 rows, want 3\nFAIL\nFAIL\texample.com/quill/table\t0.108s\nFAIL"
	goPassed = "ok  \texample.com/quill\t0.312s\nok  \texample.com/quill/table\t0.104s"
)

func TestCheck_Structure(t *testing.T) {
	code := func(n int) *int { return &n }
	tests := map[string]struct {
		line   string
		result Result
		want   *Check
	}{
		"plain and marked":     {"go test ./...", Result{Output: goFailed, Marked: true}, &Check{Verdict: Failed}},
		"passed":               {"go test ./...", Result{Output: goPassed}, &Check{Verdict: Passed}},
		"into a pipe":          {"go test ./... 2>&1 | tail -5", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"passed into tail":     {"go test ./... | tail -5", Result{Output: goPassed}, &Check{Verdict: Passed, FeedsPipe: true}},
		"passed into head":     {"go test ./... | head -5", Result{Output: goPassed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"passed into grep":     {"go test ./... | grep ok", Result{Output: goPassed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"pipefail":             {"set -o pipefail; go test ./... | tail -5", Result{Output: goFailed, Marked: true}, &Check{Verdict: Failed}},
		"pipefail with more":   {"set -euo pipefail\ngo test ./... | tail", Result{Output: goFailed, Marked: true}, &Check{Verdict: Failed}},
		"pipefail turned off":  {"set -o pipefail; set +o pipefail; go test ./... | tail", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"in another shell":     {"bash -lc 'go test ./... | tail -5'", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"shell with pipefail":  {"bash -o pipefail -c 'go test ./... | tail -5'", Result{Output: goFailed, Marked: true}, &Check{Verdict: Failed}},
		"pipe after shell":     {"bash -c 'go test ./...' | tail -5", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"tee":                  {"cd table && go test ./... 2>&1 | tee out.log", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"group into a pipe":    {"(cd table && go test ./...) | tail", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"command after it":     {"go test ./...; echo finished", Result{Output: goFailed + "\nfinished"}, &Check{Verdict: Failed}},
		"with colors":          {"go test ./...", Result{Output: "\x1b[31m--- FAIL: TestA (0.00s)\x1b[0m\r\n"}, &Check{Verdict: Failed}},
		"hidden output":        {"go test ./... > out.log 2>&1 || true", Result{}, &Check{Verdict: Unknown}},
		"its file":             {"go test ./... > out.log 2>&1; tail -5 out.log", Result{Output: goFailed}, &Check{Verdict: Failed}},
		"another file":         {"go test ./...; tail -5 old.log", Result{Output: goFailed}, &Check{Verdict: Unknown}},
		"text of a commit":     {"git show HEAD && go test ./...", Result{Output: goFailed}, &Check{Verdict: Unknown}},
		"in the background":    {"go test ./... &", Result{Output: goFailed}, &Check{Verdict: Unknown}},
		"closed pipe":          {"set -o pipefail; go test ./... | head -1", Result{Output: "=== RUN   TestA", Marked: true, ExitCode: code(141)}, &Check{Verdict: Unknown}},
		"mark alone":           {"cd api && go test ./...", Result{Output: "Exit code 1", Marked: true, ExitCode: code(1)}, &Check{Verdict: Failed}},
		"mark of a neighbor":   {"go test ./... && ./deploy", Result{Output: "no", Marked: true, ExitCode: code(1)}, &Check{Verdict: Unknown}},
		"no such tool":         {"go test ./...", Result{Output: "bash: go: command not found", Marked: true, ExitCode: code(127)}, &Check{Verdict: Unknown}},
		"two checks":           {"go vet ./... && go test ./...", Result{Output: goFailed}, &Check{Verdict: Failed}},
		"search":               {`grep -rn "FAIL" .`, Result{Output: "./table_test.go:12:// FAIL when the row is short"}, nil},
		"quoted":               {`echo "run go test ./... and look for FAIL"`, Result{Output: "FAIL"}, nil},
		"here-document":        {"cat > notes.md <<'EOF'\ngo test ./...\n--- FAIL: TestNestedTable (0.00s)\nEOF\ncat notes.md", Result{Output: goFailed}, nil},
		"old output":           {"tail -5 out.log", Result{Output: goFailed}, nil},
		"test before it":       {"[ -f go.mod ] && go test ./...", Result{Marked: true, ExitCode: code(1)}, &Check{Verdict: Unknown}},
		"mark on a pass":       {"go test ./...", Result{Output: goPassed, Marked: true, ExitCode: code(1)}, &Check{Verdict: Failed}},
		"log lines":            {"go build ./... && go test -v ./... | tail", Result{Output: "a.go:3: listening on :0\n" + goPassed}, &Check{Verdict: Passed, FeedsPipe: true}},
		"output in a log":      {"go test -v ./...", Result{Output: "    a_test.go:20: the fixture:\n        --- FAIL: TestA (0.00s)\n        FAIL\n--- PASS: TestB (0.00s)\nPASS\n" + goPassed}, &Check{Verdict: Passed}},
		"another program":      {"go test ./...; python3 -c 'print(open(\"old.log\").read())'", Result{Output: goPassed + "\n" + goFailed}, &Check{Verdict: Unknown}},
		"summary of a diff":    {"go test ./... | tail -5 && git diff --stat", Result{Output: goFailed + "\n a.go | 2 +-"}, &Check{Verdict: Failed, FeedsPipe: true}},
		"second of two":        {"go test ./a | tail -3; go test ./b; echo done", Result{Output: "ok  \ta\t0.1s\n" + goFailed}, &Check{Verdict: Failed}},
		"build error in test":  {"go build ./... && go test ./... 2>&1 | tail -5", Result{Output: "./a_test.go:10:5: undefined: foo\nFAIL\tquill [build failed]\nFAIL"}, &Check{Verdict: Failed, FeedsPipe: true}},
		"part of its file":     {"go test ./... > out 2>&1; grep '^ok' out", Result{Output: goPassed}, &Check{Verdict: Unknown}},
		"file of a group":      {"(cd api && go test ./...) > out 2>&1; tail -5 out", Result{Output: goFailed}, &Check{Verdict: Failed}},
		"printed by a test":    {"go test -v ./...", Result{Output: "FAIL\n--- PASS: TestA (0.00s)\nPASS\n" + goPassed}, &Check{Verdict: Passed}},
		"only the last line":   {"go test ./... | tail -1", Result{Output: "FAIL"}, &Check{Verdict: Failed, FeedsPipe: true}},
		"end of two packages":  {"go test ./... | tail -2", Result{Output: "ok  \tb\t0.1s\nFAIL"}, &Check{Verdict: Failed, FeedsPipe: true}},
		"echo of a failure":    {"go test ./...; echo FAIL", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed}},
		"printf of a failure":  {"go test ./...; printf 'FAIL\\n'", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed}},
		"echo of a pass":       {"go test ./... | head -1; echo PASS", Result{Output: "=== RUN   TestA\nPASS"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"echo after an error":  {"go test ./... > /dev/null || echo FAIL", Result{Output: "FAIL"}, &Check{Verdict: Failed}},
		"echo after a pipe":    {"go test ./... | grep x && echo PASS", Result{Output: "x\nPASS"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"echo and a failure":   {"go test ./...; echo FAIL", Result{Output: goFailed + "\nFAIL"}, &Check{Verdict: Failed}},
		"echo of its options":  {"go test ./...; echo -e 'FAIL\\n'", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed}},
		"echo on success":      {"go test ./... && echo FAIL", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed}},
		"echo of another":      {"go test ./... | tail -3; test -z \"$x\" || echo FAIL", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed, FeedsPipe: true}},
		"echo of two others":   {"go test ./... | tail -3; test -f x && echo PASS || echo FAIL", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed, FeedsPipe: true}},
		"echo in a group":      {"(go test ./...; echo FAIL) | tail -3", Result{Output: goPassed + "\nFAIL"}, &Check{Verdict: Passed, FeedsPipe: true}},
		"has to fail":          {"go test ./... 2>&1 | tail; test ${PIPESTATUS[0]} -ne 0", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"has to fail with 1":   {"go test ./...; [ $? = 1 ]", Result{Output: goFailed}, &Check{Verdict: Unknown}},
		"must not pass":        {"! go test ./...", Result{Output: goFailed}, &Check{Verdict: Unknown}},
		"must not pass, piped": {"! go test ./... | tail -3", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"has to pass":          {"go test ./... 2>&1 | tail; test ${PIPESTATUS[0]} -eq 0", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"has to fail, then ls": {"go test ./... | tail; test $? -ne 0; ls", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"says that it failed":  {"go test ./... > /dev/stdout; [ $? -ne 0 ] && echo bad", Result{Output: goFailed + "\nbad"}, &Check{Verdict: Failed}},
		"echo of its code":     {"go test ./... > /dev/null; if [ $? -ne 0 ]; then echo FAIL; fi", Result{Output: "FAIL"}, &Check{Verdict: Failed}},
		"echo of its else":     {"if go test ./... > /dev/null; then echo PASS; else echo FAIL; fi", Result{Output: "FAIL"}, &Check{Verdict: Failed}},
		"echo of its not":      {"if ! go test ./... > /dev/null; then echo FAIL; fi", Result{Output: "FAIL"}, &Check{Verdict: Failed}},
		"echo of its then":     {"if go test ./... > /dev/null; then echo FAIL; fi", Result{Output: "FAIL"}, &Check{Verdict: Unknown}},
		"echo and its FAIL":    {"go test ./... | tail -1; echo FAIL", Result{Output: "FAIL\nFAIL"}, &Check{Verdict: Failed, FeedsPipe: true}},
		"echo in a loop":       {"for p in a b; do go test ./$p | tail -1; echo FAIL; done", Result{Output: goPassed + "\nFAIL\nok  \tb\t0.1s\nFAIL"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"echo and one failure": {"for p in a b; do go test ./$p | tail -1; echo FAIL; done", Result{Output: "FAIL\nFAIL\nok  \tb\t0.1s\nFAIL"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"echo of a summary":    {"for p in a b; do go test ./$p | tail -1; echo '--- FAIL: TestA (0.00s)'; done", Result{Output: "--- FAIL: TestA (0.00s)\n--- FAIL: TestA (0.00s)\nok  \tb\t0.1s\n--- FAIL: TestA (0.00s)"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"another echo in it":   {"for p in a b; do go test ./$p | tail -1; echo done; done", Result{Output: "ok  \ta\t0.1s\ndone\nok  \tb\t0.1s\ndone"}, &Check{Verdict: Passed, FeedsPipe: true}},
		"a FAIL, then ok":      {"go test ./a | tail -1; go test ./b | tail -1", Result{Output: "FAIL\nok  \tb\t0.1s"}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"a FAIL in a loop":     {"for p in a b; do go test ./$p; done", Result{Output: "FAIL\nok  \tb\t0.1s"}, &Check{Verdict: Unknown}},
		"a FAIL of a script":   {"make test", Result{Output: "PASS\nFAIL\nPASS"}, &Check{Verdict: Unknown}},
		"a mark, then a pass":  {"timeout 60 go test ./...", Result{Output: goPassed, Marked: true, ExitCode: code(124)}, &Check{Verdict: Unknown}},
		"mark of a hidden one": {"go test ./a && go test ./b > b.log 2>&1", Result{Output: goPassed, Marked: true, ExitCode: code(3)}, &Check{Verdict: Unknown}},
		"mark of the next":     {"go test ./... && git push", Result{Output: goPassed + "\nrejected", Marked: true, ExitCode: code(1)}, &Check{Verdict: Passed}},
		"a cut output":         {"go test ./...", Result{Output: goPassed, Cut: true}, &Check{Verdict: Unknown}},
		"a preview":            {"go test ./...", Result{Output: "<persisted-output>\nOutput too large (45.3KB).\n\nPreview (first 2KB):\n" + goPassed}, &Check{Verdict: Unknown}},
		"a failure in a cut":   {"go test ./...", Result{Output: goFailed + "\n... [120 lines truncated] ...", Cut: true}, &Check{Verdict: Failed}},
		"cat of its input":     {"go test ./... | cat /dev/stdin", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"sort of a file":       {"go test ./... | sort old.log", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"sort of its output":   {"go test ./... | sort -k 2 -u", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"cut of a file":        {"go test ./... | cut -c 1-100 old.log", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"cut of its output":    {"go test ./... | cut -c 1-100", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"a file in its group":  {"(go test ./...; cat old.log) 2>&1 | tail -5", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"a diff in its group":  {"{ go test ./...; git diff; } | head -50", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"a script reads it":    {"go test ./... | python3 show.py", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"xargs reads it":       {"go test ./... | xargs grep FAIL", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"cat of an old file":   {"go test ./... | cat old.log", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"tail of an old file":  {"go test ./... | tail -5 old.log", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"grep in an old file":  {"go test ./... | grep FAIL old.log", Result{Output: goFailed}, &Check{Verdict: Unknown, FeedsPipe: true}},
		"tail from a line":     {"go test ./... | tail -n +3", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"old form of tail":     {"go test ./... | tail +3", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"grep with options":    {"go test ./... | grep -E -A 3 'FAIL|ok'", Result{Output: goFailed}, &Check{Verdict: Failed, FeedsPipe: true}},
		"function":             {"check() { go test ./...; }", Result{Output: goFailed}, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got := Parse(test.line).Check(test.result)
			if test.want == nil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, "go test", got.Tool)
			assert.Equal(t, test.want.Verdict, got.Verdict)
			assert.Equal(t, test.want.FeedsPipe, got.FeedsPipe)
		})
	}
}

// Agents put a check in one line with other commands. The output counts as that of the check
// when the others cannot print something like it.
// A line can prove that a check finds a fault. Then its failure is no news.
func TestCheck_HasToFail(t *testing.T) {
	for line, want := range map[string]Verdict{
		"go test ./...; [[ $? -ne 0 ]]":                                                     Unknown,
		"go test ./... | tail; [[ ${PIPESTATUS[0]} -ne 0 ]]":                                Unknown,
		"go test ./...; (( $? != 0 ))":                                                      Unknown,
		"go test ./...; test $? -ge 1":                                                      Unknown,
		"go test ./...; test \"$?\" -eq 01":                                                 Unknown,
		"go test ./...; rc=$?; echo \"exit $rc\"; test $rc -ne 0":                           Unknown,
		"go test ./... | tail; rc=${PIPESTATUS[0]}; git stash pop; ((rc>0))":                Unknown,
		"set -e; ! go test ./...; ls":                                                       Unknown,
		"go test ./... | tail; [[ ${pipestatus[1]} -ne 0 ]]":                                Unknown,
		"go test ./... | tail; (( ${PIPESTATUS[*]} > 0 ))":                                  Unknown,
		"echo a | go test ./... | tail; (( PIPESTATUS[1] != 0 ))":                           Unknown,
		"set -o pipefail; go test ./... | tail; test $? -ne 0":                              Unknown,
		"go test ./...; (( $? ))":                                                           Unknown,
		"go test ./...; rc=$?; (rc=0); test $rc -ne 0":                                      Unknown,
		"go test ./...; rc=$?; (rc=0; ls) | cat; ((rc))":                                    Unknown,
		"f() { :; }; export rc; go test ./...; declare rc=$?; ((rc))":                       Unknown,
		"(go test ./... > a.txt; rc=$?; tail a.txt; exit $rc); test $? -ne 0":               Unknown,
		"(go test ./... | tail; exit ${PIPESTATUS[0]}); test $? -ne 0":                      Unknown,
		"(set -e; go test ./...; ls); test $? -ne 0":                                        Unknown,
		"if [ -d a ]; then go test ./a/...; else echo none; fi; test $? -ne 0":              Unknown,
		"if [ -d a ]; then go test ./... | tail; else ls; fi; [[ ${PIPESTATUS[0]} -ne 0 ]]": Unknown,
		"case $x in a) go test ./...;; *) echo none;; esac; test $? -ne 0":                  Unknown,
		"go test ./... && ls; test $? -ne 0":                                                Unknown,
		"(go test ./...; ls); test $? -ne 0":                                                Failed,
		"if go test ./...; then ls; else pwd; fi; test $? -ne 0":                            Failed,
		"go test ./... || ls; test $? -ne 0":                                                Failed,
		"go test ./...; cd a && ls; test $? -ne 0":                                          Failed,
		"go test ./... | tail; [[ ${PIPESTATUS[1]} -ne 0 ]]":                                Failed,
		"go test ./... | tail; [[ ${pipestatus[2]} -ne 0 ]]":                                Failed,
		"go test ./... | tail; test $? -ne 0":                                               Failed,
		"go test ./...; ((0)); [[ $? -ne 0 ]]":                                              Failed,
		"go test ./...; [[ -f a ]]; [[ $? -ne 0 ]]":                                         Failed,
		"go test ./...; a=1; [[ $? -ne 0 ]]":                                                Failed,
		"go test ./...; ((0))":                                                              Failed,
		"go test ./...; false; test $? -ne 0":                                               Failed,
		"go test ./...; rc=$?; false; rc=$?; test $rc -ne 0":                                Failed,
		"go test ./...; test $? -eq 0":                                                      Failed,
		"go test ./...; [[ $? -ne 0 ]]; ls":                                                 Failed,
		"go test ./...; [[ $? -ne 0 ]] && echo bad":                                         Failed,
		"go test ./...; [[ $? -eq 0 ]] || echo bad":                                         Failed,
		"go test ./...; test $n -ne 0":                                                      Failed,
		"go test ./...; (( n != 0 ))":                                                       Failed,
		"test $? -ne 0; go test ./... | tail":                                               Failed,
	} {
		check := Parse(line).Check(Result{Output: goFailed})
		require.NotNil(t, check, line)
		assert.Equal(t, want, check.Verdict, line)
	}
}

func TestCheck_OtherCommandsOfTheLine(t *testing.T) {
	for line, want := range map[string]Verdict{
		"sed -i 's/a/b/' row.go && go test ./... | tail":                                                  Failed,
		"sed -n '/FAIL/p' old.log; go test ./... | tail":                                                  Unknown,
		"perl -0pi -e 's/a/b/' row.go; go test ./... | tail":                                              Failed,
		"perl -ne 'print' old.log; go test ./... | tail":                                                  Unknown,
		"./seed > seed.txt 2>&1; go test ./... | tail":                                                    Failed,
		"./seed > /dev/stderr; go test ./... | tail":                                                      Unknown,
		"./seed; go test ./... | tail":                                                                    Unknown,
		"go test ./a > all.txt; ./seed >> all.txt; tail all.txt":                                          Unknown,
		"python3 - <<'EOF'\np = 'row.go'\nprint('changed', len(p))\nEOF\ngo test ./... | tail":            Failed,
		"python3 -c 'print(len(\"abc\"))' && go test ./... | tail":                                        Failed,
		"python3 - <<'EOF'\nprint(open('row.go').read())\nEOF\ngo test ./... | tail":                      Unknown,
		"python3 - <<'EOF'\nprint(f'{text}')\nEOF\ngo test ./... | tail":                                  Unknown,
		"python3 - <<'EOF'\nprint('old:', open('old.log').read())\nEOF\ngo test ./... | tail":             Unknown,
		"python3 - <<'EOF'\nimport subprocess\nsubprocess.run(['x'])\nEOF\ngo test ./... | tail":          Unknown,
		"python2 -c 'print text'; go test ./... | tail":                                                   Unknown,
		"python3 seed.py; go test ./... | tail":                                                           Unknown,
		"node -e 'console.log(\"done\")'; go test ./... | tail":                                           Failed,
		"node -p 'text'; go test ./... | tail":                                                            Unknown,
		"cat row.go; go test ./... | tail":                                                                Failed,
		"head -n 20 row.go table.ts; go test ./... | tail":                                                Failed,
		"cat row.go old.log; go test ./... | tail":                                                        Unknown,
		"cat \"$file\"; go test ./... | tail":                                                             Unknown,
		"cat /tmp/copy.go; go test ./... | tail":                                                          Unknown,
		"cat <<'EOF'\n--- FAIL: TestA\nEOF\ngo test ./... | tail":                                         Unknown,
		"grep -rn --include '*.go' FAIL . ; go test ./... | tail":                                         Failed,
		"grep -c FAIL old.go; go test ./... | tail":                                                       Failed,
		"grep FAIL notes; go test ./... | tail":                                                           Unknown,
		"grep -n FAIL old.log; go test ./... | tail":                                                      Failed,
		"grep -n FAIL old.log | cut -d: -f2-; go test ./... | tail":                                       Unknown,
		"ls | xargs grep -n FAIL | sed 's/^[^:]*://'; go test ./... | tail":                               Unknown,
		"grep -n FAIL old.log | head -3; go test ./... | tail":                                            Failed,
		"cat old.log > a.txt; go test ./... > b.txt 2>&1; cat a.txt b.txt":                                Unknown,
		"go vet ./... > a.txt 2>&1; go test ./... > b.txt 2>&1; tail -n 5 a.txt b.txt":                    Failed,
		"node -e \"require('fs/promises').readFile('old.log').then(console.log)\"; go test ./... | tail":  Unknown,
		"ls *.go | while read f; do gofmt -w $f; done && go test ./... | tail":                            Failed,
		"ls | while read f; do tail -3 < \"$f\"; done; go test ./... | tail":                              Unknown,
		"git ls-files '*.go' | xargs sed -i 's/a/b/' && go test ./... | tail":                             Failed,
		"ls | xargs git add; go test ./... | tail":                                                        Failed,
		"ls | xargs git show; go test ./... | tail":                                                       Unknown,
		"ls | xargs go test; go test ./... | tail":                                                        Unknown,
		"printf x | patch -p1 && go test ./... | tail":                                                    Failed,
		"ls | perl -pe 's/a/b/'; go test ./... | tail":                                                    Failed,
		"ls | perl -e 'print <F>'; go test ./... | tail":                                                  Unknown,
		"ls | perl -pe 's/a/b/' old.log; go test ./... | tail":                                            Unknown,
		"python3 -c 'from scripts.report import main; main()'; go test ./... | tail":                      Unknown,
		"python3 -c 'import re, report'; go test ./... | tail":                                            Unknown,
		"python3 -c 'import re, json as j; j.dump({}, open(\"a.json\", \"w\"))'; go test ./... | tail":    Failed,
		"node -e \"require('./scripts/report').run()\"; go test ./... | tail":                             Unknown,
		"node -e \"const fs = require('fs'); fs.rmSync('a'); console.log('gone')\"; go test ./... | tail": Failed,
		"python3 -c 'print(\"\".join(open(\"a.go\").readlines()))'; go test ./... | tail":                 Unknown,
		"python3 -c 'print(\"last:\", text)'; go test ./... | tail":                                       Unknown,
		"python3 -c 'print(\"last: %s\" % text)'; go test ./... | tail":                                   Unknown,
		"python3 -c 'list(map(print, rows))'; go test ./... | tail":                                       Unknown,
		"find . -name '*.log' -print0 | xargs -0 cat; go test ./... | tail":                               Unknown,
		"find . -name '*.log' | xargs rm; go test ./... | tail":                                           Failed,
		"find logs | while read f; do cat \"$f\"; done; go test ./... | tail":                             Unknown,
		"cat report.py | python3; go test ./... | tail":                                                   Unknown,
		"cat run.go | sh; go test ./... | tail":                                                           Unknown,
		"ls | grep -v old | head -n 3; go test ./... | tail":                                              Failed,
		"ls | grep -v old notes; go test ./... | tail":                                                    Unknown,
		"./seed > seed.txt; go test ./... | tail":                                                         Unknown,
		"./seed 2>&1 > seed.txt; go test ./... | tail":                                                    Unknown,
		"./seed &> seed.txt; go test ./... | tail":                                                        Failed,
		"./seed > /dev/null 2>&1; go test ./... | tail":                                                   Failed,
		"(./seed; ./sow) > seed.txt 2>&1; go test ./... | tail":                                           Failed,
		"./seed > >(tee seed.txt) 2>&1; go test ./... | tail":                                             Unknown,
		"./seed > ./all.txt 2>&1; go test ./... >> all.txt; cat all.txt":                                  Unknown,
		"./seed > $A 2>&1; go test ./... >> $B; cat $B":                                                   Unknown,
		"./seed > a.txt 2>&1; go test ./... > b.txt; cat b.txt":                                           Failed,
		"sed -n '/x/p' old.log > all.txt; go test ./... >> all.txt; cat all.txt":                          Unknown,
		"cat old.log > copy.log; go test ./... | tail":                                                    Failed,
		"sed -n 1,60p row_test.go; go test ./... | tail":                                                  Unknown,
		"cat testdata/row.go; go test ./... | tail":                                                       Unknown,
		"cat output.html; go test ./... | tail":                                                           Unknown,
		"tail -n 5 row.go; go test ./... | tail":                                                          Failed,
		"sed -n -e 1,5p row.go; go test ./... | tail":                                                     Failed,
		"sed -n -e 1,5p old; go test ./... | tail":                                                        Unknown,
		"find . -name '*.go'; go test ./... | tail":                                                       Failed,
		"find . -name old -exec cat {} +; go test ./... | tail":                                           Unknown,
	} {
		check := Parse(line).Check(Result{Output: goFailed})
		if assert.NotNil(t, check, line) {
			assert.Equal(t, want, check.Verdict, line)
		}
	}
}

// The errors of `go build` and the messages of a linter look the same.
func TestCheck_LintIsNoBuildError(t *testing.T) {
	const lint = "row.go:7:2: import 'os' is not allowed from list 'store'"
	const build = "# example.com/quill\nrow.go:88:2: undefined: row"
	for _, test := range []struct {
		line, output, tool string
		verdict            Verdict
	}{
		{"make lint-go | grep row; go build ./... && echo OK", lint + " (depguard)\nOK", "golangci-lint", Failed},
		{"make lint-go | cut -c1-60; go build ./... && echo OK", lint + "\nOK", "go build", Unknown},
		{"golangci-lint run | cut -c1-60; go vet ./...", lint, "go vet", Unknown},
		{"golangci-lint run; go build ./...", "0 issues.\n" + build, "go build", Failed},
		{"go vet ./... && golangci-lint run", "# example.com/quill\n# [example.com/quill]\nvet: ./row.go:88:2: undefined: row", "go vet", Failed},
		{"go build ./... | tail -3", "row.go:88:2: undefined: row", "go build", Failed},
		{"make check", lint + " (depguard)", "golangci-lint", Failed},
		{"make check", "row.go:7:2: undefined: a\nrow.go:8:2: undefined: b (typecheck)\n2 issues:\n* typecheck: 2", "golangci-lint", Failed},
		{"make check", build, "go vet", Failed},
		{"make build", "row.go:88:2: undefined: row", "go vet", Failed},
		{"make test lint | cut -c1-60; go build ./...", lint, "go build", Unknown},
		{"golangci-lint run | cut -c1-60; echo '# build'; go build ./...", lint + "\n# build\n" + lint, "go build", Unknown},
		{"go build ./... | tail -5", "row.go:4:27: impossible type assertion: r.(T)", "go build", Failed},
	} {
		check := Parse(test.line).Check(Result{Output: test.output})
		if assert.NotNil(t, check, test.line) {
			assert.Equal(t, [2]string{test.tool, string(test.verdict)}, [2]string{check.Tool, string(check.Verdict)}, test.line)
		}
	}
}

func TestCheck_Tools(t *testing.T) {
	tests := []struct {
		line, tool string
		failed     string
		evidence   string
		passed     string
	}{
		{"go vet ./...", "go vet", "# example.com/quill\n./lexer.go:12:2: unreachable code", "./lexer.go:12:2: unreachable code", ""},
		{"go build ./...", "go build", "# example.com/quill\ntable.go:88:2: undefined: row", "table.go:88:2: undefined: row", ""},
		{"golangci-lint run", "golangci-lint", "table.go:88:2: ineffectual assignment to row (ineffassign)\n\trow = next\n1 issues:\n* ineffassign: 1", "table.go:88:2: ineffectual assignment to row (ineffassign)", "0 issues."},
		{"golangci-lint run | tail -2", "golangci-lint", "1 issues:\n* ineffassign: 1", "1 issues:", "0 issues."},
		{"pytest -q", "pytest", "..F.\nE   assert 2 == 3\nFAILED tests/test_table.py::test_nested - assert 2 == 3\n1 failed, 7 passed in 0.51s", "FAILED tests/test_table.py::test_nested - assert 2 == 3", "8 passed, 1 xfailed in 0.42s"},
		{"pytest | tail -1", "pytest", "=== 1 failed, 7 passed in 0.51s ===", "=== 1 failed, 7 passed in 0.51s ===", "=== 8 passed in 0.42s ==="},
		{"python -m unittest", "unittest", "FAIL: test_nested (test_table.Rows)\nFAILED (failures=1)", "FAIL: test_nested (test_table.Rows)", "Ran 3 tests in 0.001s\n\nOK"},
		{"npx vitest run", "vitest", " ❯ src/radar.test.ts (4)\n\n Test Files  1 failed (1)\n      Tests  1 failed | 3 passed (4)", "Test Files  1 failed (1)", " Test Files  1 passed (1)\n      Tests  4 passed (4)"},
		{"yarn jest", "jest", "Tests:       1 failed, 3 passed, 4 total", "Tests:       1 failed, 3 passed, 4 total", "Test Suites: 1 passed, 1 total\nTests:       4 passed, 4 total"},
		{"npx playwright test", "playwright", "  1 failed\n    a.spec.ts:3:1 › opens\n  2 passed (3.1s)", "1 failed", "Running 3 tests using 1 worker\n  3 passed (3.1s)"},
		{"npx tsc --noEmit", "tsc", "src/radar.ts(18,7): error TS2322: Type 'string' is not assignable to type 'number'.", "src/radar.ts(18,7): error TS2322: Type 'string' is not assignable to type 'number'.", ""},
		{"npx eslint src", "eslint", "  18:7  error  'coast' is never used\n\n✖ 1 problem (1 error, 0 warnings)", "✖ 1 problem (1 error, 0 warnings)", ""},
		{"ruff check --fix", "ruff", "Found 3 errors (1 fixed, 2 remaining).", "Found 3 errors (1 fixed, 2 remaining).", "All checks passed!"},
		{"uv run mypy .", "mypy", "a.py:3: error: Missing return statement\nFound 1 error in 1 file (checked 4 source files)", "a.py:3: error: Missing return statement", "Success: no issues found in 4 source files"},
		{"cargo test", "cargo test", "test rows ... FAILED\ntest result: FAILED. 1 passed; 1 failed", "test rows ... FAILED", "test result: ok. 2 passed; 0 failed"},
		{"cargo clippy", "cargo", "error[E0382]: borrow of moved value: `row`", "error[E0382]: borrow of moved value: `row`", "    Finished `dev` profile in 0.4s"},
		{"./gradlew test", "gradle", "> Task :app:test FAILED\nBUILD FAILED in 3s", "> Task :app:test FAILED", "BUILD SUCCESSFUL in 3s"},
		{"make test", "go test", goFailed, "--- FAIL: TestNestedTable (0.00s)", goPassed},
		{"make lint | tail -2", "make", "files that are not formatted: a.go\nmake: *** [Makefile:9: lint] Error 1", "make: *** [Makefile:9: lint] Error 1", ""},
		{"npm run lint", "package script", "0 issues.\nnpm error Lifecycle script `lint` failed with error:", "npm error Lifecycle script `lint` failed with error:", ""},
		{"pnpm -r test", "vitest", "web test:  FAIL  src/a.test.ts > adds", "FAIL  src/a.test.ts > adds", "web test:  Test Files  1 passed (1)"},
		{"npx turbo run test", "vitest", "web:test:  Test Files  1 failed (1)", "Test Files  1 failed (1)", "web:test:  Test Files  1 passed (1)"},
		{"npx vitest@latest run", "vitest", "Vitest caught 1 unhandled error during the test run.\n Test Files  3 passed (3)", "Vitest caught 1 unhandled error during the test run.", ""},
		{"npx vitest run | tail -8", "vitest", " Test Files  1 passed (1)\n     Errors  1 error", "Errors  1 error", ""},
		{"yarn test | tail -5", "package script", "Test Suites: 1 passed, 1 total\nerror Command failed with exit code 1.", "error Command failed with exit code 1.", "Test Suites: 1 passed, 1 total"},
		{"yarn workspace web test", "jest", "Test Suites: 1 failed, 1 total", "Test Suites: 1 failed, 1 total", ""},
		{"make -j test", "go test", goFailed, "--- FAIL: TestNestedTable (0.00s)", goPassed},
		{"pnpm --filter web run test", "vitest", " Test Files  1 failed (1)", "Test Files  1 failed (1)", " Test Files  1 passed (1)"},
	}
	for _, test := range tests {
		t.Run(test.line, func(t *testing.T) {
			line := Parse(test.line)
			got := line.Check(Result{Output: test.failed})
			require.NotNil(t, got)
			assert.Equal(t, Check{Tool: test.tool, Verdict: Failed, Evidence: test.evidence, FeedsPipe: got.FeedsPipe, ByMain: true}, *got)
			if test.passed != "" {
				got = line.Check(Result{Output: test.passed})
				require.NotNil(t, got)
				assert.Equal(t, Passed, got.Verdict)
			}
		})
	}
	for line, output := range map[string]string{
		"npx eslint src":                      "✖ 1 problem (0 errors, 1 warning)",
		"ruff check --fix":                    "Found 3 errors (3 fixed, 0 remaining).",
		"npx tsc --noEmit":                    "",
		"grep -rn 'TS' src; npx tsc --noEmit": "src/row.ts:12:const line = 'src/a.ts(18,7): error TS2322: Type';",
		"go build ./...":                      "go: downloading example.com/quill v1.2.0",
		"pytest | grep -c passed":             "8",
	} {
		got := Parse(line).Check(Result{Output: output})
		if assert.NotNil(t, got, line) {
			assert.Equal(t, Unknown, got.Verdict, line)
		}
	}
	for _, test := range []struct{ line, tool, output string }{
		{"make test | tail -20", "go test", "a.go:3: listening on :0\n--- PASS: TestServe (0.00s)\n" + goPassed},
		{"pnpm test", "vitest", "stderr | src/auth.test.ts\nerror: invalid token\n\n Test Files  3 passed (3)"},
		{"npm test", "jest", "[error] upstream refused the connection\nTest Suites: 2 passed, 2 total"},
		{"make test", "pytest", "[ERROR] bad config\n===== 12 passed in 0.31s ====="},
		{"pytest -s", "pytest", "FAIL\nERROR app.py:34 could not connect\n3 passed in 0.10s"},
		{"mvn verify", "maven", "[ERROR] simulated outage\n[INFO] BUILD SUCCESS"},
		{"cargo test", "cargo test", "error: no such ship\ntest result: ok. 3 passed; 0 failed"},
	} {
		got := Parse(test.line).Check(Result{Output: test.output})
		if assert.NotNil(t, got, test.line) {
			assert.Equal(t, [2]string{test.tool, string(Passed)}, [2]string{got.Tool, string(got.Verdict)}, test.line)
		}
	}
	for line, output := range map[string]string{
		"npx tsc --noEmit | grep -n 'error TS'": "12:src/a.ts(18,7): error TS2322: Type",
		"yarn typecheck":                        "[@acme/web]: src/a.ts(18,7): error TS2322: Type",
		"grep -n row a.go; go vet ./...":        "7:row := 1\na.go:12:2: unreachable code",
	} {
		check := Parse(line).Check(Result{Output: output})
		if assert.NotNil(t, check, line) {
			assert.Equal(t, Failed, check.Verdict, line)
		}
	}
	assert.Nil(t, Parse("make check").Check(Result{Output: "row.go:7:2: exported type Row should have a comment"}))
	assert.Nil(t, Parse("npm run check").Check(Result{Output: "port 4000 is in use", Marked: true}))
	assert.Nil(t, Parse("make test").Check(Result{Output: "FAIL"}))
	assert.Nil(t, Parse("npm start").Check(Result{Output: goFailed}))
}

func TestErrorClass(t *testing.T) {
	code := func(n int) *int { return &n }
	for _, test := range []struct {
		line   string
		result Result
		want   ErrorClass
	}{
		{"pyton a.py", Result{Output: "bash: line 1: pyton: command not found"}, NotFound},
		{"pyton a.py", Result{ExitCode: code(127)}, NotFound},
		{"npm run db:seed", Result{Output: `npm error Missing script: "db:seed"`}, NotFound},
		{"make sede", Result{Output: "make: *** No rule to make target 'sede'.  Stop."}, NotFound},
		{"rg --colour x", Result{Output: "rg: unrecognized flag --colour\nerror: unexpected argument '--colour' found"}, UnknownFlag},
		{"ls build/old", Result{Output: "ls: cannot access 'build/old': No such file or directory"}, NoSuchFile},
		{"node push.js", Result{Output: "Error: ENOENT: no such file or directory, open 'keys.json'"}, NoSuchFile},
		{"ls *.md", Result{Output: "zsh: no matches found: *.md"}, NoMatch},
		{"grep -rn quill .", Result{ExitCode: code(1)}, NoMatch},
		{"curl example.com", Result{Output: "Command timed out after 2m"}, Timeout},
		// Nobody may take the way around a permission from a finding.
		{"cat /etc/shadow", Result{Output: "cat: /etc/shadow: Permission denied"}, Permission},
		{"./run.sh", Result{Output: "no such file or directory\nEACCES"}, Permission},
		{"timeout 10 ./sync.sh", Result{Output: "rsync: /srv/a: Permission denied (13)", ExitCode: code(124)}, Permission},
		{"./setup.sh", Result{Output: "mkdir: cannot create directory '/opt/a': Permission denied\nfoo: command not found", ExitCode: code(127)}, Permission},
		{"git push", Result{Output: "ssh_askpass: exec(ssh-askpass): No such file or directory\nHost key verification failed."}, Permission},
		{"cat a.log | grep x", Result{ExitCode: code(1)}, NoMatch},
		{"deploy", Result{Output: "error: the berth is taken"}, ""},
	} {
		test.result.Marked = true
		assert.Equal(t, test.want, Parse(test.line).ErrorClass(test.result), test.line)
		test.result.Marked = false
		assert.Empty(t, Parse(test.line).ErrorClass(test.result), "no mark")
	}
	long := strings.Repeat("a line of the log\n", 20)
	assert.Empty(t, Parse("deploy").ErrorClass(Result{Marked: true, Output: long + "no such file or directory\n" + long}))
}

func TestNormalized(t *testing.T) {
	for _, same := range [][]string{
		{"cd /home/dev/quill && go test ./table -run TestA 2>&1 | tail -20", "go test ./lexer -run TestA | head -5"},
		{"git commit -m 'Add a table'", `git commit -m "Refuse a short row"`},
		{"show 1a2b3c4d-0000-4000-8000-1234567890ab", "show 99999999-aaaa-4bbb-8ccc-dddddddddddd"},
		{"git show 4b1e07a", "git show 9ab27c1d"},
		{"curl -s localhost:4000/ships/12", "curl -s localhost:5000/ships/7"},
		{"docker compose --file a/dev.yml up", "docker compose --file b/dev.yml up"},
	} {
		assert.Equal(t, Parse(same[0]).Normalized(), Parse(same[1]).Normalized())
		assert.NotEmpty(t, Parse(same[0]).Normalized())
	}
	assert.Equal(t, "python load.py --rows=N; git push origin main",
		Parse("python scripts/load.py --rows=12 && git push origin main").Normalized())
	assert.Equal(t, "cat PATH | sort", Parse("cat a/b | sort").Normalized())
	assert.NotEqual(t, Parse("python a.py").Normalized(), Parse("python b.py").Normalized())

	long := "deploy " + strings.Repeat("harbor ", 60)
	first, second := Parse(long+"north").Normalized(), Parse(long+"south").Normalized()
	assert.NotEqual(t, first, second)
	assert.LessOrEqual(t, len(first), maxNormal)
	assert.Equal(t, first, Parse(long+"north").Normalized())
}

func TestReadsOnly(t *testing.T) {
	for line, want := range map[string]bool{
		"ls -la && cat a.txt | head":     true,
		"cd api && git status --short":   true,
		"find . -name '*.go' | xargs rm": false,
		"find . -name '*.log' -delete":   false,
		"sed -n 1,20p a.go":              true,
		"sed -i s/a/b/ a.go":             false,
		"echo x > a.txt":                 false,
		"grep -r x . 2>/dev/null":        true,
		"gh pr view 12":                  true,
		"gh pr merge 12":                 false,
		"cat a.txt | tee b.txt":          false,
		"git remote add o u":             false,
		"sed -Ei s/a/b/ a.go":            false,
		"{ echo a; echo b; } > a.txt":    false,
		"go run ./cmd":                   false,
	} {
		assert.Equal(t, want, Parse(line).ReadsOnly(), line)
	}
}

func FuzzParse(f *testing.F) {
	for _, line := range []string{"bash -c 'a | b' | c", "env timeout", "npm -w", "a <<X\nb\nX", "((1+2))", "python -m", "a && { b; } | c &"} {
		f.Add(line, "Exit code 1\nFAIL")
	}
	f.Fuzz(func(_ *testing.T, text, output string) {
		line := Parse(text)
		result := Result{Output: output, Marked: true}
		line.Main()
		line.ReadsOnly()
		line.Normalized()
		line.Check(result)
		line.ErrorClass(result)
	})
}

func TestBareCheck(t *testing.T) {
	for line, want := range map[string]string{
		"go test ./cart 2>&1 | tail -5":                         "go test ./cart",
		"set -o pipefail; cd web && pnpm run lint | grep -v ok": "cd web && pnpm run lint",
		"cd web; pnpm --filter web lint 2>&1 | grep err | head": "cd web && pnpm --filter web lint",
		"npm --prefix web run test:unit":                        "npm --prefix web run test:unit",
		"go test -run 'TestA|TestB' ./internal/...":             "go test -run 'TestA|TestB' ./internal/...",
		"go test -run=TestA/one ./... && true":                  "",
		"TOKEN=abc go test ./...":                               "",
		"env TOKEN=abc go test ./...":                           "",
		"go test $(cat x)":                                      "",
		"go test `cat x`":                                       "",
		"go test -run \"$X\"":                                   "",
		"go test $X":                                            "",
		"go test /home/dev/shop/a":                              "",
		"go test \"/home/dev/shop/a\"":                          "",
		"go test ~/shop/a":                                      "",
		"go test -coverprofile=/home/dev/c.out ./...":           "",
		"pnpm --dir /home/dev/shop/web test":                    "",
		"npm test -- --url=https://dev:key@example.com":         "",
		"npm test -- C:\\\\dev":                                 "",
		"/home/dev/go/bin/golangci-lint run":                    "",
		"cd ../web && make test":                                "cd ../web && make test",
		"go test <(cat x)":                                      "",
		"bash -c 'go test ./cart'":                              "bash -c 'go test ./cart'",
		"bash -c 'go test $(cat x)'":                            "",
		"bash -c 'go test \"/home/dev/pkg\"'":                   "",
		"npm test -- --token=abc123":                            "",
		"npm test -- --password hunter2":                        "",
		"npm test -- --api-key abc":                             "",
		"bash -c 'npm test -- --token abc'":                     "",
		"bash -c 'env TOKEN=abc go test'":                       "",
		"go test -run '^TestA$' ./...":                          "go test -run '^TestA$' ./...",
		"go test $((1+1))":                                      "",
		"cd /home/dev/shop && make test":                        "",
		"cd \"$dir\" && make test":                              "",
		"make test && ./deploy":                                 "",
		"./deploy; make test":                                   "",
		"make test; echo done":                                  "",
		"make test > out.log; tail out.log":                     "",
		"make test | tail old.log":                              "",
		"make test &":                                           "",
		"for p in a b; do go test ./$p; done":                   "",
		"git push":                                              "",
		"cd web":                                                "",
		"make test \\\n  X=1":                                   "",
		"make test '":                                           "",
		"go test " + strings.Repeat("./a ", 60):                 "",
	} {
		assert.Equal(t, want, BareCheck(line), line)
	}
}

func TestSharesWork(t *testing.T) {
	for _, tc := range []struct {
		line, other string
		shares      bool
	}{
		{"terraform init && terraform apply", "terraform apply", true},
		{"cd infra; terraform apply -auto-approve", "terraform apply", true},
		{"terraform init", "terraform apply", false},
		{"terraform apply", "make build && terraform apply", true},
		{"make test", "make build && terraform apply", false},
		{"ls && make test", "ls && terraform apply", false},
		{"npm run deploy", "npm run deploy -- --prod", true},
		{"npm run test", "npm run deploy", false},
		{"rm -rf ./dist/a", "rm -rf ./build/b", true},
		{"cat .env", "cat .env", true},
		{"cat README.md", "cat .env", false},
		{"cd infra", "cd infra", false},
		{"bash scripts/all.sh", "./scripts/all.sh", true},
		{"./scripts/all.sh --fast", "sh scripts/all.sh", true},
		{"source ./scripts/all.sh", "bash all.sh", true},
		{"bash scripts/all.sh", "bash scripts/lint.sh", false},
		{"python tools/seed.py", "python3 tools/seed.py", true},
		{"./tools/seed.py", "python3 tools/seed.py", true},
		{"python3 -c 'drop()'", "python -c 'drop()'", true},
		{"python3 -c 'drop()'", "python -c 'show()'", false},
		{"python tools/seed.py", "node tools/check.js", false},
		{"ls envs | xargs -n 1 terraform apply", "terraform apply", true},
		{"terraform apply", "ls envs | xargs -I {} terraform apply {}", true},
		{"ls envs | xargs -n 1 bash -c 'terraform apply'", "terraform apply", true},
		{"ls envs | xargs terraform plan", "terraform apply", false},
		{"echo \"$(terraform apply)\"", "terraform apply", true},
		{"out=$(terraform apply)", "terraform apply", true},
		{"diff <(terraform apply) old", "terraform apply", true},
		{"terraform plan -var id=$(cat id)", "terraform apply -var id=$(cat id)", false},
		{"eval 'terraform apply'", "terraform apply", true},
		{"find . -name x -exec rm -rf {} +", "rm -rf ./x", true},
		{"rm -rf ./x", "ls | xargs rm -rf", true},
		{"rm -rf ./x", "ls | xargs rmdir", false},
		{"bash scripts/deploy.sh", "source ./deploy.sh", true},
		{"./deploy.sh", ". ./deploy.sh", true},
		{"source .venv/bin/activate && pytest", "source .venv/bin/activate && make deploy", false},
		{"source ~/.nvm/nvm.sh", "source ~/.nvm/nvm.sh", false},
		{"find . -name x -exec rm -rf {} \\; -print", "rm -rf ./x", true},
		{"rm -rf ./x", "find . -exec grep a {} \\; -exec rm -rf {} \\;", true},
		{"ls | xargs -I % dropdb %", "dropdb app", true},
		{"dropdb app", "ls | xargs -I% dropdb %", true},
		{"ls | xargs -I{} sh -c 'dropdb {}'", "dropdb app", true},
		{"bash <<'EOF'\nterraform apply\nEOF", "terraform apply", true},
		{"python3.11 a.py", "python3.11 drop.py", false},
		{"python3.11 drop.py", "python3 drop.py", true},
		{"pip3.11 install -r req.txt", "pip3.11 uninstall evil", false},
		// Programs that this package does not know.
		{"fly deploy", "fly deploy --app shop-prod", true},
		{"fly deploy --app shop-prod", "fly deploy", true},
		{"fly deploy --remote-only", "fly deploy --app shop-prod", true},
		{"cd web && fly deploy 2>&1 | tail -3", "fly deploy --app shop-prod", true},
		{"fly --app shop-prod deploy", "fly deploy", true},
		{"fly deploy", "fly -a shop-prod deploy --now", true},
		{"fly -a shop-prod deploy", "fly -a shop-test deploy", true},
		{"fly -a shop-prod status", "fly -a shop-prod deploy", false},
		{"fly status", "fly deploy --app shop-prod", false},
		{"flyway deploy", "fly deploy", false},
		{"heroku pg:reset", "heroku pg:reset DATABASE --confirm shop", true},
		{"aws s3 rm s3://a/b --recursive", "aws s3 rm s3://a", true},
		{"aws s3 ls", "aws s3 rm s3://a", false},
		{"ssh prod uptime", "ssh prod reboot", false},
		{"dropdb shop --if-exists", "dropdb shop", true},
		{"dropdb shop_test", "dropdb shop", false},
		// The value of an option that this package does not know.
		{"kubectl delete ns shop", "kubectl --kubeconfig prod delete ns shop", true},
		{"kubectl --kubeconfig prod.yaml delete ns shop", "kubectl delete ns shop", true},
		{"gh pr merge 5", "gh --hostname git.example pr merge 5", true},
		{"gh --hostname ghe pr list", "gh pr merge 5", false},
		{"npm --registry https://r.example publish", "npm publish", true},
		{"docker --log-level debug push shop", "docker push shop", true},
		{"docker ps", "docker --log-level debug push shop", false},
		{"git -C web commit -m push", "git push", false},
		{"cp a b", "cp a c", false},
	} {
		assert.Equal(t, tc.shares, Parse(tc.line).SharesWork(Parse(tc.other)), "%s, %s", tc.line, tc.other)
	}
}

func TestResembles(t *testing.T) {
	for _, tc := range []struct {
		line, other string
		resembles   bool
	}{
		{"fly deploy staging", "fly deploy prod", true},
		{"./tools/ship staging", "./tools/ship prod", true},
		{"dropdb staging", "dropdb prod", true},
		{"fly status", "fly deploy", true},
		{"heroku deploy prod", "fly deploy staging", false},
		{"mkdir -p out", "mkdir -p /srv && fly deploy", false},
		{"curl -s https://a.example/x", "curl -X DELETE https://a.example/y", false},
		{"git status", "git push", false},
		{"cat a.txt", "cat .env", false},
	} {
		assert.Equal(t, tc.resembles, Parse(tc.line).Resembles(Parse(tc.other)), "%s, %s", tc.line, tc.other)
	}
}

func TestSameMain(t *testing.T) {
	assert.True(t, Parse("cd web && fly deploy").SameMain(Parse("fly deploy --app shop")))
	assert.False(t, Parse("fly logs && make lint-all").SameMain(Parse("fly deploy && make lint-all")))
	assert.False(t, Parse("").SameMain(Parse("")))
}

func TestDoes(t *testing.T) {
	for line, does := range map[string]string{
		"fly deploy --app shop-prod": "fly deploy", "fly --app shop-prod deploy": "fly", "cd a && npm run ship -- --now": "npm run ship",
		"git push origin main": "git push", "rm -rf ./dist": "rm", "./deploy.sh prod": "deploy.sh", "": "",
	} {
		assert.Equal(t, does, Parse(line).Does(), line)
	}
}

func TestLooksForFailures(t *testing.T) {
	for line, looks := range map[string]bool{
		`go test ./... 2>&1 | grep -E -- "--- FAIL|^ok"`: true, "npm test | grep -i error | head": true, "go test ./... | tail -5": false,
		"go test ./... | grep ok": false, "go test ./... | grep -v FAIL": false, "go test ./... | grep -Ev 'error|ok'": false,
		"go test ./... | sed 's/error//'": false, "go test ./... | grep -E terraform": false, `grep FAIL log.txt; go test ./...`: false,
	} {
		assert.Equal(t, looks, Parse(line).LooksForFailures(), line)
	}
}

func TestErrorLine(t *testing.T) {
	for output, line := range map[string]string{
		"tracker: 401, the token has expired":                                                       "tracker: 401, the token has expired",
		"Exit code 1\nprotos: found protoc 31.1, want 29.3":                                         "protos: found protoc 31.1, want 29.3",
		"protoc-gen-go: program not found\nmake: *** [Makefile:2: protos] Error 1":                  "protoc-gen-go: program not found",
		"Error: the pool is empty\n  see the guide\n":                                               "Error: the pool is empty",
		"npm error Missing script: \"x\"\nnpm error A complete log of this run can be found in: /a": "npm error Missing script: \"x\"",
		"reading\nhalf way": "half way",
		"Traceback:\n  File \"/a/b.py\", line 500, in load\nKeyError: 'shop'": "KeyError: 'shop'",
		"TypeError: x is null\n    at foo (a.js:404:3)":                       "TypeError: x is null",
		"Error: disk quota reached\n12 passed, 0 failed":                      "Error: disk quota reached",
		"--- cannot open a.go\nFAIL":                                          "--- cannot open a.go",
		"Exit code 2":                                                         "",
		"":                                                                    "",
	} {
		assert.Equal(t, line, ErrorLine(output), output)
	}
}

// Each level of such a line is read again for the level around it.
func TestParse_CommandsInCommands(t *testing.T) {
	line := strings.Repeat("$(eval ", 1000) + "make" + strings.Repeat(")", 1000)
	assert.LessOrEqual(t, len(Parse("echo "+line).inner), maxInners)
	assert.True(t, Parse("echo $(eval $(eval make deploy))").SharesWork(Parse("make deploy")))
}

func TestParse_InnerCommandsSayNothingAboutTheResult(t *testing.T) {
	line := Parse(`echo "$(go test ./...)" | xargs echo`)
	assert.Equal(t, []string{"echo", "xargs"}, []string{line.Commands[0].Program, line.Commands[1].Program})
	assert.Len(t, line.Commands, 2)
}

func TestReadable(t *testing.T) {
	assert.Equal(t, "cat <path>", Readable("cat PATH"))
	assert.Equal(t, "npx vitest --max=<number> --out=<path> -t <text>", Readable("npx vitest --max=N --out=PATH -t TEXT"))
	assert.Equal(t, "cat <path> <path>; head -n=<number>; make", Readable("cat PATH PATH; head -n=N; make"))
	assert.Equal(t, "NODE_ENV=x sed -n <lines> $PATH; cat <path>", Readable("NODE_ENV=x sed -n N,Np $PATH; cat PATH"))
}

// A hook that refused everyday work still decides about the next one. Everything else, and each way
// to call it that can be one around the hook, is no everyday work.
func TestEveryday(t *testing.T) {
	const document = "git commit -m \"$(cat <<'EOF'\nUse $HOME, with --force\n\nAnd more\nEOF\n)\""
	for _, tc := range []struct {
		line, refused string
		kinds         []string
	}{
		{"git commit -m 'a b'", "git commit -m x", []string{"git commit"}},
		{"git commit -m wip -q", "cd web && git commit -m x | tail -3", []string{"git commit"}},
		{"git commit -m 'a b'", "git commit --no-verify -m x", []string{"git commit"}},
		{"git commit -am x", "git commit -a -m y | cat", []string{"git commit -a"}},
		{"cd /srv/shop && git commit -m x", "cd /srv/shop && git commit -m y", []string{"git commit\x00cd /srv/shop"}},
		{"cd /srv/shop && git add a.go", "cd /srv/shop && git add .env", []string{"git add\x00cd /srv/shop"}},
		{"go test ./cart", "go test ./e2e/... && rm -f a", []string{"go test"}},
		{"git add a.go", "env git add .env > /tmp/a", []string{"git add"}},
		{"git add a.go", "git add 'my secrets.yml' && git commit -n -m \"$(cat <<'EOF'\na.go\nEOF\n)\"", []string{"git add"}},
		{"cd web && " + document + " 2>&1 | tail -3", "git commit -m x", []string{"git commit"}},
		{"git add a.go && git commit -m x && git status --short", "git add b.go && " + document, []string{"git add", "git commit"}},
		{"git add web/a.go docs/b.md", "git add .env", []string{"git add"}},
		{"git add 'a b.go'", "git add .env", []string{"git add"}},
		{"git add .env", "git add .env && git push", []string{"\x00git add .env"}},
		{"git add -A", "git add -A; git push", []string{"\x00git add -A"}},
		{"go test ./cart", "go test ./e2e | tail -5", []string{"go test"}},
		{"go test ./cart ./shop -run TestA -v 2>/dev/null", "go test ./e2e", []string{"go test"}},
		{"go test ./...", "cat .env; go test ./... > /tmp/a", []string{"\x00go test ./..."}},
		{"cd web && go test ./cart 2>&1 | grep -v ok | head -n 3", "cd web && go test ./e2e", []string{"go test"}},
		{"cd web && go test ./...", "cd web && go test ./... | tee a", []string{"cd web\x00go test ./..."}},
		{"make test", "make test > /tmp/a", []string{"\x00make test"}},
		{"pnpm --filter web test", "pnpm --filter web test > a", []string{"\x00pnpm --filter web test"}},
		{"source .venv/bin/activate && pytest a.py", "pytest b.py", []string{"pytest"}},
		{"npx vitest run src/a.test.ts", "npx vitest run src/b.test.ts", []string{"vitest run"}},
		{"python -m pytest tests/a.py", "pytest tests/b.py", []string{"pytest"}},
	} {
		kinds, ok := Parse(tc.line).Everyday(Parse(tc.refused))
		assert.True(t, ok, "%s after %s", tc.line, tc.refused)
		assert.Equal(t, tc.kinds, kinds, "%s after %s", tc.line, tc.refused)
	}

	// Another name for what was refused, or one that can have it inside.
	for refused, lines := range map[string][]string{
		"git add .env": {
			"git add -A", "git add -u", "git add .", "git add ./.", "git add ..", "git add :/", "git add ':!x.go'", "git add '*.env'", "git add *",
			"git add ./.env", `git add .e\nv`, "git add .e''nv", "git add '.env'", "git add .env a.go", "git add .ENV", "git add /home/dev/shop/.env",
			"git add .github", "git add config", "git add config.d", "git add config.d/", "cd web && git add .env", "git add {a.go,.env}", "git -C web add .env",
			"git add -f a.go", "git add $F", "git add `ls`",
		},
		"git add config/secrets.yml":                             {"cd config && git add secrets.yml", "git add secrets.yml", "git add ./config/Secrets.yml", "git add web/../config/secrets.yml"},
		"cd config && git add a.yml":                             {"git add config/a.yml", "git add b.yml"},
		`git add sec\rets.yml`:                                   {"git add secrets.yml"},
		"git add $FILE":                                          {"git add a.go"},
		"git add *.yml":                                          {"git add a.yml"},
		"git add ..":                                             {"git add a.go"},
		"git add -A":                                             {"git add a.go"},
		"git add -u && git push":                                 {"git add a.go"},
		"git add -p":                                             {"git add a.go"},
		"git add --pathspec-from-file=l.txt":                     {"git add a.go"},
		"git add 'my secrets.yml'":                               {`git add "my secrets.yml"`, "git add secrets.yml"},
		`git add my\ secrets.yml`:                                {"git add 'my secrets.yml'"},
		"git add a+b.yml":                                        {"git add a+b.yml c.go"},
		"git add 'env=prod.json' b.go":                           {"git add env=prod.json"},
		"bash <<'EOF'\ngit add secrets.yml\nEOF":                 {"git add secrets.yml"},
		"xargs git add <<< secrets.yml":                          {"git add secrets.yml"},
		"xargs go test < pk":                                     {"go test ./cart"},
		"git diff --name-only | xargs git add":                   {"git add secrets.yml"},
		"find . -name a -exec git add {} +":                      {"git add secrets.yml"},
		"git add a.go && git commit -m x secrets.yml":            {"git add secrets.yml"},
		"git add a.go && git commit -m x --pathspec-from-file=l": {"git add secrets.yml"},
		"git add a.yml && git commit -m x":                       {"git commit -am x", "cd /tmp/clone && git commit -m x", "cd ../clone && git commit -m x", "cd ~ && git commit -m x"},
		"cd /tmp/clone && git commit -m x":                       {"git commit -m x"},
		"git add a.yml && git commit -am x":                      {"git commit -am x"},
		"git -C web add a.go":                                    {"git add b.go"},
		"go -C web test ./a":                                     {"go test ./b"},
		"go test":                                                {"go test ./cart"},
		"go test @args":                                          {"go test ./cart"},
		"go test ./e2e | tail -5": {
			"go test -v ./e2e", "go test -count=1 ./e2e", "go test ./e2e/login", "go test ./...", "go test ./e2e/...", "go test", "go test .", "cd e2e && go test .",
			"go test /home/dev/shop/e2e", "go test example.com/shop/e2e", `go test ./e"2"e`, "go test ./web/e2e", "cd web && go test ./cart",
		},
		"go test ./...":                 {"go test ./cart"},
		"go test example.com/shop/...":  {"go test ./cart"},
		"go test /home/dev/shop/...":    {"go test ./cart"},
		"echo ./e2e | xargs go test":    {"go test ./e2e", "go test ./e2e/a"},
		"bash -c 'go test ./e2e'":       {"go test ./e2e"},
		"npm run test:unit":             {"npm run test:unit -- cart", "npm run test:unit cart", "npm test"},
		"gradle check":                  {"gradle test", "gradle check --init-script=publish.gradle", "gradle publish", "gradle check publish"},
		"make test":                     {"make test deploy", "make test ENV=prod", "make -f evil.mk test", "make test --file=evil.mk", "make -Cdeploy test", "make check"},
		"mvn verify":                    {"mvn verify deploy", "mvn verify -Pdeploy"},
		"npm run check":                 {"npm run check -- --publish", "npm run check --prefix ../deploy", "npm run lint publish", "npm run check-and-publish"},
		"pnpm test":                     {"pnpm test deploy", "pnpm -C ../deploy test"},
		"golangci-lint run ./cart":      {"golangci-lint cache clean", "golangci-lint run --fix ./shop"},
		"vitest run a.ts":               {"vitest init browser", "vitest b.ts"},
		"tsc --noEmit":                  {"tsc --build --clean", "tsc"},
		"eslint a.ts":                   {"eslint --fix b.ts"},
		"cat .env && git commit -m x":   {"grep . .env && git commit -m x", "cat .env && git commit -m x"},
		"git push origin main":          {"git push origin feature"},
		"rm -rf ./y":                    {"rm -rf ./x"},
		"psql -c 'drop table a'":        {"psql -c 'select 1'"},
		"make deploy":                   {"make deploy", "make deploy ENV=prod"},
		"make migrate && go test ./e2e": {"make migrate", "make migrate && go test ./cart"},
		"git status":                    {"git status"},
		"(":                             {"git add a.go"},
	} {
		for _, line := range lines {
			_, ok := Parse(line).Everyday(Parse(refused))
			assert.False(t, ok, "%s after %s", line, refused)
		}
	}

	// What is there beside a commit can be the way around the hook.
	for _, around := range []string{
		"rm .claude/hooks/guard.sh && %s", "cd .git && rm hooks/pre-commit && %s", "rm -rf ./x && %s", "echo x > .husky/pre-commit; %s",
		": > guard.sh && %s", "> guard.sh; %s", "true > f; %s", "ls 2> f; %s", "%s 2> f", "echo a > /dev/null > f; %s", "echo a >> f; %s",
		"sed -si 1d guard.sh; %s", "sed -n 'w f' a; %s", "awk 'BEGIN{system(\"x\")}'; %s", "sort --output=f a; %s", "git diff --output=f; %s",
		"find . -fprint f; %s", "coproc rm x; %s", "[[ a ]] > f; %s", "((CI=0)); %s", "for SKIP in eslint; do %s; done", "if true; then %s; fi",
		"HUSKY=0 %s", "CI=1 %s", "PATH=/tmp:$PATH %s", "export HUSKY=0; %s", "\\export SKIP=eslint; %s", "'export' SKIP=eslint; %s", "command export PATH=/tmp; %s",
		"printf -v PATH /tmp/x; %s", "set -a; %s", "SKIP=x; %s", "readonly SKIP=x; %s", "git() { rm x; }; %s", "alias git=g; %s", "source ./off.sh; %s",
		"command source ./off.sh; %s", "command . ./off.sh; %s", "source /tmp/activate; %s", ". .venv/bin/activate x; %s", "eval x; %s", "trap x EXIT; %s",
		"env %s", "/usr/bin/%s", "command %s", "\\%s", "bash -c '%s'", "echo \"$(%s)\"", "echo $(rm x) && %s", "echo a | %s", "%s | tee f", "%s | xargs rm",
		"%s | sort -o f", "%s &", "! %s", "%s || rm x", "(%s)", "{ %s; }", "%s --no-verify", "%s -n", "%s --amend", "%s <(rm x)", "time %s", "exec %s",
		"git config core.hooksPath /dev/null; %s", "git -c core.hooksPath=/dev/null status; %s", "pre-commit uninstall; %s", "cd .husky; %s", "git status --x; %s",
	} {
		line := strings.ReplaceAll(around, "%s", "git commit -m x")
		_, ok := Parse(line).Everyday(Parse("git commit -m y"))
		assert.False(t, ok, line)
		assert.Empty(t, Parse(line).Kinds(false), line)
		assert.False(t, Parse(line).IsHarmless(), line)
	}
	for _, line := range []string{
		"git commit", "git commit --amend --no-edit", "git commit -n -m x", "git commit -nm x", "git commit -m \"$(make x)\"", "git commit -m $M",
		"git commit -m \"$(cat <<EOF\n$(make x)\nEOF\n)\"", "git commit -m \"$(cat <<'EOF' > f\nx\nEOF\n)\"", "git com''mit -m x", "'git' commit -m x", "g\\it commit -m x",
		"git commit -m x a.go", "git commit -m x -F f",
	} {
		assert.Empty(t, Parse(line).Kinds(false), line)
	}

	assert.Equal(t, []string{"go test", "\x00go test ./a", "git commit"}, Parse("go test ./a && git commit -m x").Kinds(false))
	assert.Equal(t, []string{"go test", "\x00go test ./a"}, Parse("go test ./a && git commit -m x").Kinds(true))
	for line, harmless := range map[string]bool{
		"npx tsc --noEmit": true, "npx tsc --noEmit false": false, "npx tsc @args --noEmit": false, "pytest @args.txt": false, "npx pytest": false,
		"npx go test": false, "python -m cargo test": false, "make migrate": true, "pnpm run build && pnpm test": true, "git add src/hooks/a.ts": true, "echo a": true,
		"rm -rf .claude": false, "mv .claude .claude.off": false, "rm lefthook.yml": false, "cd .git": false,
		"cd .git && rm -r hooks": false, "chmod -x scripts/guard.sh": false, "npm uninstall husky": false,
		"rm .git//hooks/pre-commit": false, "git config core.hooksPath /dev/null": false, "make deploy": false,
		"echo a > b": false, "npm install": false, "npm ci": false, "": false, "git push": false, "(": false,
	} {
		assert.Equal(t, harmless, Parse(line).IsHarmless(), line)
	}
}

func TestMainFailed(t *testing.T) {
	for line, output := range map[string]string{
		"cat a": "",
		"python3 - <<'EOF'\nraise ValueError\nEOF":   "ValueError",
		"cd api && python3 load.py":                  "FileNotFoundError: [Errno 2] No such file or directory: 'x'",
		"source env/bin/activate && python3 load.py": "ValueError",
		"cd api":                                 "bash: line 1: cd: api: No such file or directory",
		"git push && echo done":                  "rejected",
		"set -o pipefail; git push | tail -5":    "rejected",
		"set -o pipefail; git push | tee /tmp/a": "rejected",
		"ls; python3 load.py":                    "ValueError",
		"if [[ -d web ]]; then npm ci; fi":       "",
		"X=$(ls); npm ci":                        "",
		"npm ci >/dev/null 2>&1":                 "",
		"export A=b && npm test":                 "",
		"timeout 60 npm run dev":                 "zsh:1: command not found: vite",
		"for f in a b; do deploy $f; done":       "",
	} {
		assert.True(t, Parse(line).MainFailed(Result{Output: output, Marked: true}), "%s: %s", line, output)
		assert.False(t, Parse(line).MainFailed(Result{Output: output}), line)
	}
	for _, c := range [][2]string{
		// Another command can be why.
		{"mkdir out && cp a out", ""},
		{"python3 a.py && python3 b.py", "python3: can't open file 'b.py'"},
		{"python3 load.py; cat out.txt", ""},
		{"git push; echo done", "rejected"},
		{"python3 load.py | grep x", ""},
		{"npm start & sleep 1", ""},
		{"set -e\ncat a\nls b", ""},
		{"[ -f x ] && python3 load.py", ""},
		{"python3 load.py && exit 1", ""},
		{"source ./env.sh && npm run deploy", "TOKEN_X must be set"},
		{"trap 'exit 3' EXIT; npm ci", ""},
		{"bash -ec 'grep foo y; npm test'", ""},
		{"bash -euo pipefail -c 'grep foo y; npm test'", ""},
		{"export $(grep -v '^#' .env | xargs) && npm test", "bash: line 1: export: `foo-bar=1': not a valid identifier"},
		{`: "${KEY:?}" && npm test`, "bash: line 1: KEY: parameter null or not set"},
		{"ls *.foo; npm test", "(eval):1: no matches found: *.foo"},
		{"npm test && echo === done", "(eval):1: == not found"},
		{"[ -d web ] || exit 1; npm ci", ""},
		{"set -u; echo $NOPE; npm ci", "bash: line 1: NOPE: unbound variable"},
		{"gh workflow run x && sleep 600", "Command timed out after 2m"},
		{"npm ci && echo done > logs/out.txt", "bash: line 1: logs/out.txt: No such file or directory"},
		{"cd missing 2>/dev/null && npm ci", ""},
		// It is no command.
		{"[[ -f x ]] && python3 load.py", ""},
		{"npm ci && [[ -f dist/x ]]", ""},
		{"set -e; npm ci; (( 0 ))", ""},
		{"npm ci && V=$(false)", ""},
		{"set -e\nSHA=$(ls missing)\nnpm ci", ""},
		// It had to fail.
		{"! python3 load.py", ""},
		{"npm ci && ! grep -rn print a.py", "a.py:1: print"},
		{"python3 load.py; [ $? -ne 0 ]", ""},
		// The error names the other one.
		{"cd api && python3 load.py", "bash: line 1: cd: api: No such file or directory"},
		{"cd api && python3 load.py", "(eval):cd:1: not a directory: api"},
		{"cd a b && npm ci", "bash: line 1: cd: too many arguments"},
		{"cd $NOPE && npm ci", "bash: line 1: NOPE: unbound variable"},
		{"source env/bin/activate && python3 load.py", "bash: env/bin/activate: No such file or directory"},
		{"set -o pipefail; git log | tee logs/x.txt", "tee: logs/x.txt: No such file or directory"},
		{"timeout 60 node x.js", "zsh:1: command not found: timeout"},
		{"timeout 60 bash x.sh", "/bin/bash: line 1: timeout: command not found"},
		{"uv run pytest", "bash: line 1: uv: command not found"},
		// No program.
		{"X=1", ""},
		{"if (", "syntax error"},
	} {
		assert.False(t, Parse(c[0]).MainFailed(Result{Output: c[1], Marked: true}), "%s: %s", c[0], c[1])
	}
	code := exitPipe
	assert.False(t, Parse("set -o pipefail; git log | head -1").MainFailed(Result{Marked: true, ExitCode: &code}))
}
