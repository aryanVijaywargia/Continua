package shell

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCovers(t *testing.T) {
	for _, test := range []struct {
		line, refused string
		exact, loose  bool
	}{
		{"./dev post --all", "./dev post --all", true, true},
		{"./dev check && ./dev post --all --quiet; git status", "cd boards && ./dev post --all", true, true},
		{"./dev post north", "./dev post --all", false, false},
		{"./dev post", "./dev post --all", false, false},
		{"git push origin main", "git push --force origin main", false, false},
		{"git push origin main --force", "git push --force origin main", true, true},
		{"gh pr merge 12 --squash", "gh pr merge 11 --squash", false, true},
		{"rm -rf dist", "rm -rf data", false, false},
		{"rm -rf data dist", "rm -rf data", true, true},
		{"git commit -m 'one more'", "git add -A && git commit -m 'the first'", false, false},
		{"git add -A && git commit -m 'one more'", "git add -A && git commit -m 'the first'", false, true},
		{"make test", "make", false, false},
		{"make -j4", "make", true, true},
		{"cat .env", "cat .env", true, true},
		{"cat README.md", "cat .env", false, false},
		{"echo hello", "cd web", false, false},
		{"echo hi > notes.txt", "echo hi > .env", false, false},
		{"echo hi", "echo hi > .env", false, false},
		{"echo hi > .env", "echo hi > .env", true, true},
		{"python3 - <<X\nprint(1)\nX", "python3 - <<X\nos.remove('a')\nX", false, false},
		{"./deploy.sh prod", "bash deploy.sh prod", true, true},
		{"bash scripts/deploy.sh staging", "scripts/deploy.sh prod", false, false},
	} {
		assert.Equal(t, test.exact, Parse(test.line).Covers(Parse(test.refused), false), "%s, %s", test.line, test.refused)
		assert.Equal(t, test.loose, Parse(test.line).Covers(Parse(test.refused), true), "loose: %s, %s", test.line, test.refused)
	}
}
