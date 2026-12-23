package agentsetup

import (
	"os/exec"
	"path/filepath"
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
		".claude/skills/short/SKILL.md":          "---\ndescription: Short\n---\nRun `make anything`, see [this](more.md).\n",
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
	assert.Equal(t, []string{"make ship", "npm run notes", "make build", "python scripts/check.py"}, release.Commands)
	assert.Equal(t, []Gone{
		{What: "steps.md", Line: 8, InSkill: true}, {What: "make ship", Line: 7}, {What: "npm run notes", Line: 7}, {What: "./tools/gone.sh", Line: 16},
	}, release.Gone)

	short := skills["claude_code short"]
	assert.True(t, short.OnlyName)
	assert.Equal(t, []Gone{{What: "more.md", Line: 4, InSkill: true}}, short.Gone, "nothing says in which project it runs")
	assert.True(t, skills["claude_code mine"].OnlyUser)
	assert.Empty(t, skills["claude_code empty"].Description)
	assert.Equal(t, "Use it: always", skills["claude_code colon"].Description)
	assert.True(t, skills["codex own"].OnlyUser)
	assert.False(t, skills["codex free"].OnlyUser)

	for _, item := range Read(placesIn(root), []string{shop}).Items {
		assert.Empty(t, item.Skill.Gone, "only ReadSkills looks")
	}
}
