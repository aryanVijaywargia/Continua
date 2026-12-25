package agentsetup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const releaseSkill = "---\nname: release\ndescription: Makes a release\nwhen_to_use: When the user says ship it\n---\n" + `
Run ` + "`make ship`" + ` and then ` + "`npm run notes`" + `. It reads ` + "`tools/ship.sh`" + `.
See [the steps](steps.md "Steps"), [other](never.md), [the rules](docs/rules.md) and [the web](https://github.com/a.md).
The file ` + "`tools/old.sh`" + ` was removed.
Check it with ` + "`scripts/lost.py`" + `, not like before. Read [this](references/never.md).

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
		"shop/Makefile": "build:\n\techo\nship: build\n", "shop/package.json": `{"scripts": {"test": "x", "notes": "x"}}`,
		"shop/.claude/skills/release/steps.md": "x", "shop/.claude/skills/release/scripts/lost.py": "x", "shop/tools/ship.sh": "x", "shop/tools/gone.sh": "x", "shop/tools/old.sh": "x",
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
	writeTree(t, root, map[string]string{"shop/Makefile": "build:\n\techo\n", "shop/package.json": `{"scripts": {"test": "x"}}`})
	git("add", ".")
	git("rm", "-q", "tools/gone.sh", "tools/old.sh", ".claude/skills/release/steps.md", ".claude/skills/release/scripts/lost.py")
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
	assert.Equal(t, []Command{{Text: "make ship"}, {Text: "npm run notes"}, {Text: "make build", MayBeThere: true}, {Text: "python scripts/check.py", MayBeThere: true}}, release.Commands)
	assert.Equal(t, []Gone{
		{What: "steps.md", Line: 8, InSkill: true}, {What: "references/never.md", Line: 10, InSkill: true},
		{What: "make ship", Line: 7}, {What: "npm run notes", Line: 7}, {What: "./tools/gone.sh", Line: 17},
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
		"the words of a prompt":          "Give the agent this:\n\n" + block("", "make deploy that each test passes.", "npm run away"),
		"a text for a file":              block("bash", "cat > notes.md <<'EOF'", "make deploy", "EOF", "make build"),
		"a warning in the sentence":      "Never run `make deploy`, use the button.\n",
		"a warning in the line before":   "You must never run\n`make deploy` here.\n",
		"a warning after it":             "`make deploy`\nwas removed.\n",
		"a warning above a list":         "Avoid these:\n\n- `make deploy`\n- `npm run notes`\n",
		"a warning in the title":         "## Do not run\n\n- `make deploy`\n",
		"a warning in the code":          block("bash", "# Never run this one:", "make deploy"),
		"another folder":                 block("bash", "cd ../infra", "make deploy"),
		"another folder on the line":     "In `cd ../infra` run `make deploy`.\n",
		"another folder in a step":       "1. Go there:\n\n" + block("bash", "cd ../infra") + "\n2. Deploy:\n\n" + block("bash", "make deploy"),
		"another folder in a step, code": "1. `cd ../infra`\n2. `make deploy`\n",
		"another project in words":       "In the `infra` repo, run `make never-here`.\n",
		"another machine before":         block("bash", "ssh build-host", "make deploy"),
		"a comment":                      "<!--\n" + block("bash", "make deploy") + "-->\nText <!-- see [x](references/later.md) --> more.\n",
		"a text in quotes":               block("bash", `claude -p "Look at the diff.`, "make deploy", `make deploy"`, `git commit -m 'x`, "make deploy", "'"),
		"a text for a file, escaped":     block("bash", `cat <<\EOF`, "make deploy", "EOF"),
		"a file to make":                 "Name it like [Use it](0012-use-it.md), see [the site](stripe.com).\n",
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
	now := map[string]string{"shop/Makefile": files["shop/Makefile"], "shop/package.json": files["shop/package.json"]}
	names := map[string]string{}
	for name, text := range tests {
		folder := strings.ReplaceAll(name, " ", "-")
		names[folder] = name
		files["shop/src/skills/"+folder+"/SKILL.md"] = "---\ndescription: x\n---\n" + text
	}
	root := t.TempDir()
	writeTree(t, root, files)
	shop := filepath.Join(root, "shop")
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", shop, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	// The project had these too, so only the text can say that they are not meant.
	git("init", "-q")
	writeTree(t, root, map[string]string{"shop/Makefile": "deploy target friends:\n", "shop/package.json": `{"scripts": {"dev": "x", "notes": "x"}}`})
	git("add", ".")
	git("commit", "-q", "-m", "x")
	writeTree(t, root, now)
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

// What Git says about the history is kept, but only until the project has another commit.
func TestReadSkills_NewCommit(t *testing.T) {
	root := t.TempDir()
	shop := filepath.Join(root, "shop")
	in := func(folder string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", folder, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git := func(args ...string) { t.Helper(); in(shop, args...) }
	gone := func() (names []string) {
		for _, item := range ReadSkills(placesIn(root), []string{shop}).Items {
			for _, gone := range item.Skill.Gone {
				names = append(names, gone.What)
			}
		}
		return names
	}
	writeTree(t, root, map[string]string{
		"shop/.claude/skills/ship/SKILL.md": "---\ndescription: x\n---\nRun `make parcel`, then `tools/ship/check.sh`.\n",
		"shop/Makefile":                     "build:\n\techo\n",
	})
	git("init", "-q")
	assert.Empty(t, gone(), "no commit yet")
	git("add", ".")
	git("commit", "-q", "-m", "x")
	assert.Empty(t, gone(), "no commit had them")

	writeTree(t, root, map[string]string{"shop/Makefile": "parcel:\n\techo\n", "shop/tools/ship/check.sh": "x"})
	git("add", ".")
	git("commit", "-q", "-m", "x")
	writeTree(t, root, map[string]string{"shop/Makefile": "build:\n\techo\n"})
	require.NoError(t, os.Remove(filepath.Join(shop, "tools", "ship", "check.sh")))
	for range 2 {
		assert.ElementsMatch(t, []string{"make parcel", "tools/ship/check.sh"}, gone())
	}

	// A copy without the older commits can get them later, and the last commit stays the same.
	first := shop
	shop = filepath.Join(root, "copy")
	in(first, "add", ".")
	in(first, "commit", "-q", "-m", "x")
	in(root, "clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(first), "copy")
	assert.Empty(t, gone())
	in(shop, "fetch", "-q", "--unshallow")
	assert.ElementsMatch(t, []string{"make parcel", "tools/ship/check.sh"}, gone())
}

// Nobody knows whether Git ignores a file when it had no time to say it.
func TestReader_NoTimeForGit(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=a", "-c", "user.email=a@example.com"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	writeTree(t, root, map[string]string{"out/gen/run.sh": "x"})
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "x")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "out")))
	ctx, cancel := context.WithCancel(context.Background())
	r, asked := reader{ctx: ctx}, 0
	tree := r.filesOf(root)
	assert.Equal(t, "out/gen/run.sh", r.goneIn(tree, "out/gen/run.sh", "", &asked))
	cancel()
	assert.Empty(t, r.goneIn(tree, "out/gen/run.sh", "", &asked))
}

func TestAtOnce_Panic(t *testing.T) {
	assert.Panics(t, func() {
		atOnce(3, func(i int) {
			if i == 1 {
				panic("broken")
			}
		})
	})
}

// A text without any end of a sentence, such as a table of numbers, takes no longer than others: eight times the
// lines take about eight times as long, and not 64 times.
func TestPartsOf_LongParagraph(t *testing.T) {
	fastest := func(lines int) time.Duration {
		text, best := strings.Repeat("    x = call(a, b) `make it`\n", lines), time.Hour
		for range 3 {
			start := time.Now()
			codes, _ := partsOf(text)
			best = min(best, time.Since(start))
			require.Len(t, codes, lines)
		}
		return best
	}
	short, long := fastest(1<<9), fastest(1<<12)
	assert.Less(t, long, 30*short)
	t.Logf("%s and %s", short, long)
}

func TestReadSkill(t *testing.T) {
	for text, want := range map[string]bool{
		"<!-- made\nby a tool -->\nText":                       true,
		"---\nname: x\n---\n\n<!-- x -->\nText":                true,
		"---\ndescription: x\n---\n<!-- x -->\nText":           false,
		"# Title\n<!-- x -->":                                  false,
		"---\r\nallowed-tools: x\r\n---\r\n<!-- x -->\r\nText": true,
	} {
		_, skill := readSkill([]byte(text))
		assert.Equal(t, want, skill.OnlyComment, text)
	}
}
