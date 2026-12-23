package agentsetup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const releaseSkill = "---\nname: release\ndescription: Makes a release\nwhen_to_use: When the user says ship it\n---\n" + `
Run ` + "`make ship`" + ` and then ` + "`npm run notes`" + `. It reads ` + "`tools/ship.sh`" + `.
See [the steps](steps.md), [the rules](docs/rules.md) and [the web](https://github.com/a.md).
The file ` + "`tools/old.sh`" + ` was removed.

This is all:

` + "```bash" + `
# Build it first.
make build
./tools/gone.sh --fast
python scripts/check.py  # all of them
git tag <version>
` + "```" + `

` + "```json" + `
make nothing
` + "```" + `
`

// The text of a skill says what it needs, and the files say what is not there any more.
func TestReadSkills(t *testing.T) {
	root := t.TempDir()
	shop := filepath.Join(root, "shop")
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", shop, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	writeTree(t, root, map[string]string{
		"shop/.claude/skills/release/SKILL.md": releaseSkill, "shop/.claude/skills/release/docs/rules.md": "x", "shop/.claude/skills/release/scripts/check.py": "x",
		"shop/Makefile": "build:\n\techo\n", "shop/package.json": `{"scripts": {"test": "x"}}`, "shop/tools/ship.sh": "x", "shop/tools/gone.sh": "x", "shop/tools/old.sh": "x",
		".claude/settings.json":                  `{"skillOverrides": {"short": "name-only"}}`,
		".claude/skills/short/SKILL.md":          "---\ndescription: Short\n---\nRun `make anything`, see [this](references/more.md) and the [changelog](CHANGELOG.md).\n",
		".claude/skills/mine/SKILL.md":           "---\ndescription: Mine\ndisable-model-invocation: true\n---\n",
		".claude/skills/empty/SKILL.md":          "Text.\n",
		".claude/skills/colon/SKILL.md":          "---\nname: colon\ndescription: Use it: always\n---\n",
		".agents/skills/own/SKILL.md":            skill("own", "x"),
		".agents/skills/own/agents/openai.yaml":  "policy:\n  allow_implicit_invocation: false\n",
		".agents/skills/free/SKILL.md":           skill("free", "x"),
		".agents/skills/free/agents/openai.yaml": "interface:\n  display_name: Free\n",
	})
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "x")
	git("rm", "-q", "tools/gone.sh", "tools/old.sh")
	git("commit", "-q", "-m", "y")

	skills := map[string]*Skill{}
	setup := ReadSkills(placesIn(root), []string{shop})
	for i := range setup.Items {
		skills[string(setup.Items[i].Agent)+" "+setup.Items[i].Name] = setup.Items[i].Skill
	}
	assert.Empty(t, setup.Rules)
	release := skills["claude_code release"]
	require.NotNil(t, release)
	assert.Equal(t, "Makes a release When the user says ship it", release.Description)
	assert.Equal(t, []Command{{Text: "make ship"}, {Text: "npm run notes"}, {Text: "make build", IsThere: true}, {Text: "python scripts/check.py", IsThere: true}}, release.Commands)
	assert.Equal(t, []Gone{
		{What: "steps.md", Line: 8, InSkill: true}, {What: "make ship", Line: 7}, {What: "npm run notes", Line: 7}, {What: "./tools/gone.sh", Line: 16},
	}, release.Gone)

	short := skills["claude_code short"]
	assert.True(t, short.OnlyName)
	assert.Equal(t, []Gone{{What: "references/more.md", Line: 4, InSkill: true}}, short.Gone, "nothing says in which project it runs, or which changelog it is")
	assert.True(t, skills["claude_code mine"].OnlyUser)
	assert.Empty(t, skills["claude_code empty"].Description)
	assert.Equal(t, "Use it: always", skills["claude_code colon"].Description)
	assert.True(t, skills["codex own"].OnlyUser)
	assert.False(t, skills["codex free"].OnlyUser)

	for _, item := range Read(placesIn(root), []string{shop}).Items {
		assert.Empty(t, item.Skill.Gone, "only ReadSkills looks")
	}
}

// A wrong "this is gone" costs more trust than a missed one, so anything unclear says nothing.
func TestReadSkills_SaysNothingWhenItIsNotSure(t *testing.T) {
	block := func(kind string, lines ...string) string {
		return "```" + kind + "\n" + strings.Join(lines, "\n") + "\n```\n"
	}
	tests := map[string]string{
		"the words of a prompt":          "Give the agent this:\n\n" + block("", "make sure that each test passes.", "npm run away"),
		"a text for a file":              block("bash", "cat > notes.md <<'EOF'", "make friends", "EOF", "make build"),
		"a warning in the sentence":      "Never run `make notes`, use the button.\n",
		"a warning in the line before":   "You must never run\n`make notes` here.\n",
		"a warning after it":             "`make notes`\nwas removed.\n",
		"a warning above a list":         "Avoid these:\n\n- `make notes`\n- `npm run notes`\n",
		"a warning in the title":         "## Do not run\n\n- `make notes`\n",
		"a warning in the code":          block("bash", "# Never run this one:", "make notes"),
		"another folder":                 block("bash", "cd ../infra", "make deploy"),
		"another folder on the line":     "In `cd ../infra` run `make deploy`.\n",
		"a new project":                  block("sh", "npm create vite@latest ../demo && cd ../demo", "npm run dev"),
		"another machine":                block("bash", `ssh build-host \`, "  make deploy"),
		"a word to fill in":              "Run `make TARGET` or `npm run SCRIPT`, then `make target`.\n",
		"a link to fill in":              "Link it as [Title](file.md).\n",
		"a file in a folder of the repo": "See [the guide](docs/guide.md).\n",
		"a link beside the real folder":  "See [the rules](../shared/rules.md).\n",
	}
	files := map[string]string{
		"shop/Makefile": "build:\n\techo\n", "shop/package.json": `{"scripts": {"test": "x"}}`,
		"shop/packages/web/docs/guide.md": "x", "shop/src/skills/shared/rules.md": "x",
	}
	names := map[string]string{}
	for name, text := range tests {
		folder := strings.ReplaceAll(name, " ", "-")
		names[folder] = name
		files["shop/src/skills/"+folder+"/SKILL.md"] = "---\ndescription: x\n---\n" + text
	}
	root := t.TempDir()
	writeTree(t, root, files)
	shop := filepath.Join(root, "shop")
	require.NoError(t, exec.Command("git", "-C", shop, "init", "-q").Run())
	require.NoError(t, os.MkdirAll(filepath.Join(shop, ".claude", "skills"), 0o750))
	for folder := range names {
		require.NoError(t, os.Symlink(filepath.Join(shop, "src", "skills", folder), filepath.Join(shop, ".claude", "skills", folder)))
	}
	found := 0
	for _, item := range ReadSkills(placesIn(root), []string{shop}).Items {
		found++
		assert.Empty(t, item.Skill.Gone, names[item.Name])
		if strings.HasPrefix(names[item.Name], "a warning") {
			assert.Empty(t, item.Skill.Commands, names[item.Name])
		}
	}
	assert.Equal(t, len(tests), found)
}
