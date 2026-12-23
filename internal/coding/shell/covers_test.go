package shell

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCovers(t *testing.T) {
	for _, test := range []struct {
		line, refused string
		want          bool
	}{
		{"./dev post --all", "./dev post --all", true},
		{"./dev check && ./dev post --all --quiet; git status", "cd boards && ./dev post --all", true},
		{"./dev post north", "./dev post --all", false},
		{"./dev post", "./dev post --all", false},
		{"git push origin main", "git push --force origin main", false},
		{"git push origin main --force", "git push --force origin main", true},
		{"gh pr merge 12 --squash", "gh pr merge 11 --squash", true},
		{"rm -rf dist", "rm -rf data", false},
		{"rm -rf data dist", "rm -rf data", true},
		{"git commit -m 'one more'", "git add -A && git commit -m 'the first'", false},
		{"git add -A && git commit -m 'one more'", "git add -A && git commit -m 'the first'", true},
		{"make test", "make", false},
		{"make -j4", "make", true},
		{"cat .env", "cat .env", true},
		{"cat README.md", "cat .env", false},
		{"echo hello", "cd web", false},
		{"echo hi > notes.txt", "echo hi > .env", false},
		{"echo hi", "echo hi > .env", false},
		{"echo hi > .env", "echo hi > .env", true},
		{"python3 - <<X\nprint(1)\nX", "python3 - <<X\nos.remove('a')\nX", false},
		{"./deploy.sh prod", "bash deploy.sh prod", true},
		{"bash scripts/deploy.sh staging", "scripts/deploy.sh prod", false},
		{"npm publish --dry-run", "npm publish", false},
		{"./deploy.sh --help", "./deploy.sh", false},
		{"npm publish --dry-run", "npm publish --dry-run", true},
		{"git stash push", "git push", false},
		{"./deploy.sh 2>&1 | tail -5", "./deploy.sh > /tmp/deploy.log 2>&1", true},
	} {
		assert.Equal(t, test.want, Parse(test.line).Covers(Parse(test.refused)), "%s, %s", test.line, test.refused)
	}
}

func TestProgramOrScript(t *testing.T) {
	for line, want := range map[string]string{
		"cd web && ./dev post --all | tail -5": "dev", "bash scripts/deploy.sh prod": "deploy.sh", "git push": "git", "cd web": "",
	} {
		assert.Equal(t, want, Parse(line).ProgramOrScript(), line)
	}
}

func TestFromMain(t *testing.T) {
	for line, want := range map[string]string{
		"cd /home/dev/a-long-folder && mkdir -p out > /dev/null": "mkdir -p out > /dev/null",
		"cd web && A=1 npm test | tail -5":                       "A=1 npm test | tail -5",
		"cd web && bash -c 'cd api && ./deploy.sh'":              "bash -c 'cd api && ./deploy.sh'",
		"git push":                   "git push",
		"cd web":                     "cd web",
		"for f in *; do rm $f; done": "rm $f; done",
		"if [":                       "if [",
	} {
		assert.Equal(t, want, Parse(line).FromMain(), line)
	}
}
