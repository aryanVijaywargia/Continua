package agentsetup

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

var twoAgents = []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}

// shareIn makes a project with these files and reads its rules.
func shareIn(t testing.TB, files map[string]string, with *ShareWith) (*Instructions, string) {
	t.Helper()
	project := t.TempDir()
	for name, text := range files {
		path := filepath.Join(project, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}
	if with == nil {
		with = &ShareWith{}
	}
	if with.Agents == nil {
		with.Agents = twoAgents
	}
	return ReadInstructions(&Places{}, project, with), project
}

// after is what the files of a plan have, by their names.
func after(t testing.TB, in *Instructions, choices *Choices) (files map[string]string, plan *SharePlan) {
	t.Helper()
	if choices == nil {
		choices = &Choices{}
	}
	plan, err := in.Plan(&Places{}, twoAgents, choices)
	require.NoError(t, err)
	files = map[string]string{}
	for i := range plan.Files {
		name, err := filepath.Rel(in.project, plan.Files[i].File)
		require.NoError(t, err)
		files[filepath.ToSlash(name)] = *plan.Files[i].After
	}
	return files, plan
}

func ruleWith(t testing.TB, in *Instructions, text string) *SharedRule {
	t.Helper()
	at := slices.IndexFunc(in.Rules, func(r SharedRule) bool { return strings.Contains(r.Text, text) })
	require.GreaterOrEqual(t, at, 0, text)
	return &in.Rules[at]
}

func TestShare_OneFile(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": `# CLAUDE.md

` + greeting + `

## Tests

- Run ` + "`make test`" + ` before you say that something works.
- Use the slash command ` + "`/check`" + `.

## Notes

@docs/notes.md

- Deploy with token ghp_abcdefghijklmnopqrstuvwxyz0123456789.
`, "docs/notes.md": "notes\n"}, nil)
	assert.Equal(t, OnlyClaudeFile, in.State)
	assert.True(t, in.IsOpen())
	require.Len(t, in.Rules, 4)
	assert.Equal(t, BecauseClaude, ruleWith(t, in, "/check").Because)
	assert.Equal(t, BecauseImport, ruleWith(t, in, "@docs").Because)
	assert.Equal(t, []any{BecauseSecret, true}, []any{ruleWith(t, in, "ghp_").Because, ruleWith(t, in, "ghp_").IsFixed})

	files, plan := after(t, in, nil)
	assert.Equal(t, map[string]string{
		"AGENTS.md": "# AGENTS.md\n\n" + neutral + "\n\n## Tests\n\n- Run `make test` before you say that something works.\n",
		"CLAUDE.md": "## Only for Claude Code\n\n### Tests\n\n- Use the slash command `/check`.\n\n### Notes\n\n@docs/notes.md\n\n- Deploy with token ghp_abcdefghijklmnopqrstuvwxyz0123456789.\n\n## For all agents\n\n@AGENTS.md\n",
	}, files)
	assert.Equal(t, []int{1, 3, 0, 1}, []int{plan.All, plan.Claude, plan.Others, plan.Moved})

	files, _ = after(t, in, &Choices{Places: map[string]Place{ruleWith(t, in, "/check").ID: PlaceAll, ruleWith(t, in, "ghp_").ID: PlaceAll, ruleWith(t, in, "make test").ID: PlaceClaude}})
	assert.NotContains(t, files["AGENTS.md"], "ghp_", "a key never moves")
	assert.Contains(t, files["AGENTS.md"], "/check")
	assert.Contains(t, files["CLAUDE.md"], "make test")
}

func TestShare_TwoFiles(t *testing.T) {
	in, _ := shareIn(t, map[string]string{
		"CLAUDE.md": "# Quill\n\n## Tests\n\n- Write table tests.\n- Run `go vet ./...` after each change in `cmd/`.\n\n## Git\n\n- Never push to `main`. Open a pull request.\n- Use pnpm to install packages.\n",
		"AGENTS.md": "# Quill\n\nA parser.\n\n## Tests\n\n- Write table tests.\n\n## Git\n\n- Use npm to install packages.\n- In Codex, ask before you leave the sandbox.\n\n## Style\n\n- Short names.\n",
	}, nil)
	assert.Equal(t, TwoFiles, in.State)
	require.Len(t, in.Pairs, 1)
	pair := in.Pairs[0]
	_, plan := after(t, in, nil)
	assert.Equal(t, []string{pair.ID()}, plan.Open)

	files, plan := after(t, in, &Choices{Picks: map[string]Pick{pair.ID(): PickClaude}})
	assert.Empty(t, plan.Open)
	assert.Equal(t, map[string]string{
		"CLAUDE.md": "@AGENTS.md\n",
		"AGENTS.md": "# Quill\n\nA parser.\n\n## Only for Codex\n\n### Git\n\n- In Codex, ask before you leave the sandbox.\n\n## Tests\n\n- Write table tests.\n- Run `go vet ./...` after each change in `cmd/`.\n\n## Git\n\n- Use pnpm to install packages.\n- Never push to `main`. Open a pull request.\n\n## Style\n\n- Short names.\n",
	}, files)

	files, _ = after(t, in, &Choices{Picks: map[string]Pick{pair.ID(): PickShared}, Places: map[string]Place{ruleWith(t, in, "sandbox").ID: PlaceAll, ruleWith(t, in, "go vet").ID: PlaceClaude}})
	assert.Equal(t, "# Quill\n\nA parser.\n\n## Tests\n\n- Write table tests.\n\n## Git\n\n- Use npm to install packages.\n- In Codex, ask before you leave the sandbox.\n- Never push to `main`. Open a pull request.\n\n## Style\n\n- Short names.\n", files["AGENTS.md"])
	assert.Equal(t, "## Only for Claude Code\n\n### Tests\n\n- Run `go vet ./...` after each change in `cmd/`.\n\n## For all agents\n\n@AGENTS.md\n", files["CLAUDE.md"])

	files, _ = after(t, in, &Choices{Picks: map[string]Pick{pair.ID(): PickBoth}})
	assert.Contains(t, files["AGENTS.md"], "- Use npm to install packages.\n")
	assert.Contains(t, files["AGENTS.md"], "- Use pnpm to install packages.\n")
}

func TestShare_NewPart(t *testing.T) {
	in, _ := shareIn(t, map[string]string{
		"CLAUDE.md": "Be brief.\n\n# Web\n\n## Style\n\n- Two spaces.\n\n# Data\n\nNever drop a table.\n",
		"AGENTS.md": "# Web\n- Use React.\n\n## Not here\n\n- x\n\n## Only for Codex\n- Ask.",
	}, nil)
	files, _ := after(t, in, nil)
	assert.Equal(t, "# Web\n- Use React.\n\nBe brief.\n\n## Not here\n\n- x\n\n## Web\n\n### Style\n\n- Two spaces.\n\n## Data\n\nNever drop a table.\n\n## Only for Codex\n- Ask.\n", files["AGENTS.md"])
}

func TestShare_States(t *testing.T) {
	const rule = "- Run the tests before each commit.\n"
	imported := "@AGENTS.md\n\n## Only for Claude Code\n\n- Use the plan mode.\n"
	for name, tt := range map[string]struct {
		files   map[string]string
		with    ShareWith
		want    SharedState
		trouble Trouble
		isOpen  bool
	}{
		"only AGENTS.md":                         {files: map[string]string{"AGENTS.md": rule}, want: OnlySharedFile, isOpen: true},
		"only AGENTS.md with a new version":      {files: map[string]string{"AGENTS.md": rule}, with: ShareWith{ClaudeReadsShared: true}, want: SharedAlready},
		"with a CLAUDE.local.md":                 {files: map[string]string{"AGENTS.md": rule, "CLAUDE.local.md": "x"}, with: ShareWith{ClaudeReadsShared: true}, want: OnlySharedFile, isOpen: true},
		"OpenCode reads CLAUDE.md":               {files: map[string]string{"CLAUDE.md": rule}, with: ShareWith{Agents: []agentlog.Agent{agentlog.ClaudeCode, agentlog.OpenCode}}, want: SharedAlready},
		"Codex is told to read it":               {files: map[string]string{"CLAUDE.md": rule, ".codex/config.toml": "project_doc_fallback_filenames = [\"CLAUDE.md\"]\n"}, want: SharedAlready},
		"an import":                              {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": imported + "- New.\n"}, want: SharedAlready},
		"an import in code":                      {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": "`@AGENTS.md`\n"}, want: TwoFiles, isOpen: true},
		"an import in .claude":                   {files: map[string]string{"AGENTS.md": rule, ".claude/CLAUDE.md": "@../AGENTS.md\n"}, want: SharedAlready},
		"a new rule since":                       {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": "- Never push.\n\n" + imported}, with: ShareWith{Last: &imported}, want: SharedOnce, isOpen: true},
		"a new rule only for Claude Code":        {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": imported + "- New.\n"}, with: ShareWith{Last: &imported}, want: SharedAlready},
		"an advice of Continua":                  {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": imported + "\n" + AdviceHeading + "\n\n- New.\n"}, with: ShareWith{Last: &imported, Advice: []string{"- New."}}, want: SharedAlready},
		"agentsync":                              {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": rule, ".agents/agentsync.toml": ""}, want: SharedByTool},
		"a file in the place of AGENTS.md":       {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": rule, "AGENTS.override.md": "x"}, want: TwoFiles, trouble: TroubleOverride},
		"code that does not end":                 {files: map[string]string{"CLAUDE.md": "- a\n\n```sh\nmake\n"}, want: OnlyClaudeFile, trouble: TroubleForm},
		"no text":                                {files: map[string]string{"CLAUDE.md": "a\x00b"}, want: TwoFiles, trouble: TroubleForm},
		"the import is there, but not AGENTS.md": {files: map[string]string{"CLAUDE.md": imported}, want: SharedGone, isOpen: true},
		"the same rules in both files":           {files: map[string]string{"AGENTS.md": rule, "CLAUDE.md": rule}, want: TwoFiles},
	} {
		t.Run(name, func(t *testing.T) {
			in, _ := shareIn(t, tt.files, &tt.with)
			require.NotNil(t, in)
			assert.Equal(t, []any{tt.want, tt.trouble, tt.isOpen}, []any{in.State, in.Trouble, in.IsOpen()})
		})
	}
	none, _ := shareIn(t, nil, nil)
	assert.Equal(t, NoRules, none.State)
	_, err := none.Plan(&Places{}, nil, &Choices{})
	assert.ErrorIs(t, err, ErrCantShare)
}

func TestShare_Links(t *testing.T) {
	in, project := shareIn(t, map[string]string{"AGENTS.md": "- a\n"}, nil)
	require.NoError(t, os.Symlink("AGENTS.md", in.ClaudeFile))
	in = ReadInstructions(&Places{}, project, &ShareWith{Agents: twoAgents})
	assert.Equal(t, SharedAlready, in.State)
	assert.Empty(t, in.Trouble)
	assert.False(t, in.IsOpen())

	outside := fileWith(t, "CLAUDE.md", "- private\n")
	require.NoError(t, os.Remove(in.ClaudeFile))
	require.NoError(t, os.Symlink(outside, in.ClaudeFile))
	in = ReadInstructions(&Places{}, project, &ShareWith{Agents: twoAgents})
	assert.Equal(t, TroubleLink, in.Trouble)
	assert.NotContains(t, fmt.Sprint(in.Rules), "private")
	_, err := in.Plan(&Places{}, twoAgents, &Choices{})
	require.ErrorIs(t, err, ErrCantShare)
}

func TestShare_Drift(t *testing.T) {
	last := "@AGENTS.md\n"
	in, _ := shareIn(t, map[string]string{"AGENTS.md": "# Shop\n\n## Git\n- a\n", "CLAUDE.md": "@AGENTS.md\n\n## Git\n- Never push.\n"}, &ShareWith{Last: &last})
	files, plan := after(t, in, nil)
	assert.Equal(t, map[string]string{"AGENTS.md": "# Shop\n\n## Git\n- a\n- Never push.\n", "CLAUDE.md": "@AGENTS.md\n"}, files)
	assert.Equal(t, 1, plan.Moved)

	// It stays with Claude Code, and nobody takes it for a new one again.
	files, _ = after(t, in, &Choices{Places: map[string]Place{ruleWith(t, in, "push").ID: PlaceClaude}})
	assert.Equal(t, map[string]string{"CLAUDE.md": "## Only for Claude Code\n\n### Git\n\n- Never push.\n\n## For all agents\n\n@AGENTS.md\n"}, files)
	in, _ = shareIn(t, map[string]string{"AGENTS.md": "# Shop\n", "CLAUDE.md": files["CLAUDE.md"]}, &ShareWith{Last: &last})
	assert.Equal(t, SharedAlready, in.State)

	// People and agents add a rule at the end.
	last = files["CLAUDE.md"]
	in, _ = shareIn(t, map[string]string{"AGENTS.md": "# Shop\n\nA shop.\n\n<!-- X:START -->\n- x\n<!-- X:END -->\n", "CLAUDE.md": last + "\n- Never delete an order.\n"}, &ShareWith{Last: &last})
	assert.Equal(t, SharedOnce, in.State)
	files, plan = after(t, in, nil)
	assert.Equal(t, map[string]string{"AGENTS.md": "# Shop\n\nA shop.\n\n<!-- X:START -->\n- x\n<!-- X:END -->\n\n- Never delete an order.\n", "CLAUDE.md": last}, files)
	assert.Equal(t, 1, plan.Moved)
}

func TestShare_Edit(t *testing.T) {
	in, project := shareIn(t, map[string]string{"CLAUDE.md": "# Shop\r\n\r\n- One rule.\r\n- Ask a subagent.\r\n"}, nil)
	files, plan := after(t, in, nil)
	assert.Equal(t, "# Shop\r\n\r\n- One rule.\r\n", files["AGENTS.md"])
	edit := plan.Edit(in)
	require.NoError(t, edit.Try())
	require.NoError(t, edit.Apply())
	require.ErrorIs(t, edit.Try(), ErrAlready)
	assert.Equal(t, files["CLAUDE.md"], textOf(t, in.ClaudeFile))
	assert.False(t, edit.IsUndone())

	again := ReadInstructions(&Places{}, project, &ShareWith{Agents: twoAgents, Last: plan.Files[1].After})
	assert.Equal(t, SharedAlready, again.State)
	files, _ = after(t, again, nil)
	assert.Empty(t, files, "nothing is left to do")

	back := kept(t, edit)
	require.NoError(t, os.WriteFile(in.SharedFile, []byte("other"), 0o600))
	require.ErrorIs(t, back.Undo(), ErrChanged)
	assert.Equal(t, "other", textOf(t, in.SharedFile))
	require.NoError(t, os.WriteFile(in.SharedFile, []byte(*plan.Files[0].After), 0o600))
	require.NoError(t, back.Undo())
	assert.Equal(t, "# Shop\r\n\r\n- One rule.\r\n- Ask a subagent.\r\n", textOf(t, in.ClaudeFile))
	assert.NoFileExists(t, in.SharedFile)
	assert.True(t, back.IsUndone())
}

func TestShare_TooLong(t *testing.T) {
	in, project := shareIn(t, map[string]string{"CLAUDE.md": strings.Repeat("A rule with some words.\n\n", 1500)}, nil)
	_, plan := after(t, in, nil)
	assert.True(t, plan.TooLong)
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".codex"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(project, ".codex", "config.toml"), []byte("project_doc_max_bytes = 100000\n"), 0o600))
	_, plan = after(t, in, nil)
	assert.False(t, plan.TooLong)
}

func TestShare_Nearby(t *testing.T) {
	in, project := shareIn(t, map[string]string{
		"CLAUDE.md": "- a\n", ".claude/CLAUDE.md": "- b\n", "CLAUDE.local.md": "- c\n", ".claude/rules/go.md": "- d\n",
		"web/CLAUDE.md": "- e\n", "api/CLAUDE.md": "- f\n", "api/AGENTS.md": "- f\n", ".gitignore": "/CLAUDE.md\n",
	}, nil)
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	assert.Equal(t, Nearby{HasLocal: true, HasSecond: true, Rules: 1, Folders: []string{"web"}, OnlyHere: true}, in.Nearby(t.Context()))
}

// Whatever the user chooses, each rule still reaches the agents that had it, and the files are the same after a
// second time.
func TestShare_LosesNothing(t *testing.T) {
	t.Parallel()
	parts := []string{
		"# Title\n", "\n", "\n", "## Git\n", "## Tests\n", "### Part\n", "- Never push to main.\n", "- Never push to a branch.\n", "* Write table tests.\n  - and names\n",
		"1. First step\n2. Second step\n", "Some words about it.\n", "Run these:\n", "```sh\n# make\nmake all\n```\n", "| a | b |\n|---|---|\n", "---\n", "<!-- a note -->\n",
		"<!-- X:START -->\n- kept\n<!-- X:END -->\n", "- Ask a subagent.\n", "- In Codex, ask first.\n", "Text\nof two lines\n", "Name\n====\n", "    - deep\n", "- `@AGENTS.md`\n",
		"Never do these:\n", "\n**Don't**\n\n", "**Do**\n", "- Push to main without a question.\n", "Avoid the following.\n\n", "1. Alone\n", "10. Tenth\n",
		"- Use pnpm. <!-- not npm -->\n", "Text <!-- a remark --> with more.\n", "<!-- one -->\n<!-- two -->\n", "- Write `<!-- x -->` above it.\n", "\n    code a\n\n    code b\n\n",
		"<rules>\n- in a tag\n\n- and more\n</rules>\n", "### Never edit generated files\n", "## C#\n", "## Git ##\n", "# Always answer in German\n", "## Only for Claude Code\n", "## For all agents\n",
		"> A quote\n", "<!-- START A -->\n- a\n<!-- END B -->\n", "- a `b\n", "* * *\n", "@docs/x.md\n",
	}
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: a test.
	text := func() string {
		var out strings.Builder
		for range random.IntN(14) {
			out.WriteString(parts[random.IntN(len(parts))])
		}
		return out.String()
	}
	refused := 0
	for n := range 4000 {
		if !check(t, random, text(), strings.ReplaceAll(text(), "## Only for Claude Code\n", ""), n) {
			refused++
		}
	}
	assert.Less(t, refused, 40)
}

// The files of this repository are long, real ones.
func TestShare_LosesNothingOfOurs(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // G404: a test.
	claude, shared := textOf(t, "../../CLAUDE.md"), textOf(t, "../../AGENTS.md")
	for n := range 3 {
		require.True(t, check(t, random, claude, shared, n))
		require.True(t, check(t, random, shared, claude, n))
	}
}

// check returns false for files that Continua does not change.
func check(t *testing.T, random *rand.Rand, claude, shared string, n int) bool {
	t.Helper()
	in := &Instructions{project: "/p", SharedFile: "/p/AGENTS.md", ClaudeFile: "/p/CLAUDE.md", others: "Only for Codex", claude: &claude, shared: &shared}
	if n%4 == 0 {
		in.shared = nil
		shared = ""
	}
	in.claudeDoc, in.sharedDoc = readDocument("claude", claude), readDocument("shared", shared)
	in.findImport()
	in.findRules(&ShareWith{Agents: twoAgents})
	in.findPairs(nil)
	in.State = TwoFiles
	if len(in.Rules) > 1 { // An agent can find any pairs, also several of a rule.
		found := make([]RulePair, random.IntN(5))
		for i := range found {
			a, b := in.Rules[random.IntN(len(in.Rules))].ID, in.Rules[random.IntN(len(in.Rules))].ID
			found[i] = RulePair{Claude: a, Shared: b, Kind: []PairKind{PairAgainst, PairSame}[random.IntN(2)]}
		}
		in.Pairs = nil
		in.findPairs(found)
	}
	choices := &Choices{Places: map[string]Place{}, Picks: map[string]Pick{}}
	for i := range in.Rules {
		choices.Places[in.Rules[i].ID] = []Place{"", PlaceAll, PlaceClaude, PlaceOthers}[random.IntN(4)]
	}
	gone := map[string]bool{}
	for i := range in.Pairs {
		pair := &in.Pairs[i]
		pick := []Pick{PickClaude, PickShared, PickBoth}[random.IntN(3)]
		choices.Picks[pair.ID()] = pick
		for _, id := range slices.Concat(pair.Claude, pair.Shared) {
			_, isTwice := gone[id]
			require.False(t, isTwice, "a rule is in one pair")
			gone[id] = pick == PickShared && slices.Contains(pair.Claude, id) || pick == PickClaude && slices.Contains(pair.Shared, id)
		}
	}
	if _, err := in.Plan(&Places{}, twoAgents, choices); err != nil {
		require.ErrorIs(t, err, ErrCantShare)
		return false
	}
	files, plan := after(t, in, choices)
	if in.shared == nil && plan.All == 0 {
		require.Empty(t, files)
		return true
	}
	claudeAfter, isThere := files["CLAUDE.md"]
	if !isThere {
		claudeAfter = claude
	}
	sharedAfter, isThere := files["AGENTS.md"]
	if !isThere {
		sharedAfter = shared
	}
	says := fmt.Sprintf("CLAUDE.md:\n%s\nAGENTS.md:\n%s\nchoices: %v\nCLAUDE.md after:\n%s\nAGENTS.md after:\n%s", claude, shared, choices, claudeAfter, sharedAfter)
	have := func(text string) map[string]int {
		d, all := readDocument("", text), map[string]int{}
		for i := range d.pieces {
			for line := range strings.SplitSeq(strings.TrimSpace(d.pieces[i].text), "\n") {
				all[strings.TrimSpace(line)]++
			}
		}
		return all
	}
	inClaude, inShared := have(claudeAfter), have(sharedAfter)
	both := maps.Clone(inShared)
	for line, n := range inClaude {
		both[line] += n
	}
	for i := range in.Rules {
		rule := &in.Rules[i]
		if gone[rule.ID] {
			continue
		}
		for line := range strings.SplitSeq(strings.TrimSpace(rule.Text), "\n") {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			if rule.InClaude {
				require.Positive(t, both[line], "%d: Claude Code lost %q\n%s", n, line, says)
			}
			if rule.InShared {
				require.Positive(t, inShared[line], "%d: Codex lost %q\n%s", n, line, says)
			}
		}
	}
	require.True(t, strings.HasSuffix(claudeAfter, "@AGENTS.md\n") || in.hasImport, says)

	// Sharing again changes nothing.
	next := &Instructions{project: "/p", SharedFile: "/p/AGENTS.md", ClaudeFile: "/p/CLAUDE.md", others: "Only for Codex", claude: &claudeAfter, shared: &sharedAfter}
	next.claudeDoc, next.sharedDoc = readDocument("claude", claudeAfter), readDocument("shared", sharedAfter)
	next.findImport()
	next.findRules(&ShareWith{Agents: twoAgents, Last: &claudeAfter})
	next.findPairs(nil)
	next.State = SharedAlready
	files, _ = after(t, next, &Choices{})
	require.Empty(t, files, "%d\n%s\nagain: %v", n, says, files)
	return true
}

// A rule never gets to a place where it says something else.
func TestShare_KeepsMeaning(t *testing.T) {
	for name, tt := range map[string]struct{ claude, shared, want string }{
		"a list of what is forbidden": {
			"# X\n\n## Git\n\n- Run the tests first.\n", "# X\n\n## Git\n\n- Small commits.\n\nNever do these:\n\n- Push to main.\n",
			"# X\n\n## Git\n\n- Small commits.\n- Run the tests first.\n\nNever do these:\n\n- Push to main.\n",
		},
		"labels": {
			"**Do**\n\n- Write tests.\n\n**Don't**\n\n- Push to main.\n", "- Be brief.\n\n**Don't**\n\n- Delete an order.\n",
			"- Be brief.\n\n**Don't**\n\n- Delete an order.\n\n**Do**\n\n- Write tests.\n\n**Don't**\n\n- Push to main.\n",
		},
		"only a list that is forbidden, then more": {
			"Avoid these:\n\n- Tabs.\n", "- Be brief.\n- Use pnpm.\n",
			"- Be brief.\n- Use pnpm.\n\nAvoid these:\n\n- Tabs.\n",
		},
		"steps": {
			"1. Build.\n2. Deploy.\n", "1. Look.\n2. Ask.\n",
			"1. Build.\n2. Deploy.\n\n" + listEnd + "\n\n1. Look.\n2. Ask.\n",
		},
		"two parts of the same name in others": {
			"## API\n\n### Never\n\n- Break a client.\n", "## Shop\n\n### Never\n\n- Delete an order.\n",
			"## Shop\n\n### Never\n\n- Delete an order.\n\n## API\n\n### Never\n\n- Break a client.\n",
		},
		"a new part beside several of the first level": {
			"# Data\n\n- Never drop a table.\n\n# More\n\nText.\n", "# Web\n\n- React.\n\n# Mail\n\n- Short.\n",
			"# Web\n\n- React.\n\n# Mail\n\n- Short.\n\n# Data\n\n- Never drop a table.\n\n# More\n\nText.\n",
		},
		"the same words in another code": {
			"```sh\nif a:\n  b\nc\n```\n", "```sh\nif a:\n  b\n  c\n```\n",
			"```sh\nif a:\n  b\nc\n```\n\n" + listEnd + "\n\n```sh\nif a:\n  b\n  c\n```\n",
		},
		"a remark": {
			"<!-- since the outage -->\n- Never delete an order.\n\n<!-- a plan -->\n\n- b\n", "- Never delete an order.\n",
			"<!-- since the outage -->\n- Never delete an order.\n- b\n",
		},
		"a rule in a heading": {
			"# X\n\n### Never edit generated files\n\n### Style\n\n- a\n", "# X\n\n- b\n",
			"# X\n\n- b\n- Never edit generated files\n\n### Style\n\n- a\n",
		},
		"a new file": {
			"# X\n\n- a\n\n<!-- a plan -->\n\n# Always answer in German\n\n- b <!-- why -->\n", "",
			"# X\n\n- a\n\n<!-- a plan -->\n\n# Always answer in German\n\n- b <!-- why -->\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"CLAUDE.md": tt.claude}
			if tt.shared != "" {
				files["AGENTS.md"] = tt.shared
			}
			in, _ := shareIn(t, files, nil)
			choices := &Choices{Picks: map[string]Pick{}}
			for i := range in.Pairs {
				choices.Picks[in.Pairs[i].ID()] = PickBoth
			}
			got, _ := after(t, in, choices)
			assert.Equal(t, tt.want, got["AGENTS.md"])
		})
	}
}

func TestShare_OtherSigns(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "## Git\n\n- Say \"yes\" first.\n- Run `make`.\n", "AGENTS.md": "## Git\n\n- Say yes first.\n- Run `make`.\n"}, nil)
	require.Len(t, in.Pairs, 1, "a person looks at signs that can matter")
	_, plan := after(t, in, nil)
	assert.Len(t, plan.Open, 1)
}

func TestShare_OnlyForClaude(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "# X\n\n- a\n\n## Claude Code only\n\n- Think first.\n"}, nil)
	assert.Equal(t, PlaceClaude, ruleWith(t, in, "Think").Place)
	in, _ = shareIn(t, map[string]string{"CLAUDE.md": "# X\n\n- a\n\n## Only for Claude Code\n\n- Think first.\n"}, nil)
	files, _ := after(t, in, &Choices{Places: map[string]Place{ruleWith(t, in, "Think").ID: PlaceAll}})
	assert.Equal(t, "# X\n\n- a\n\n## For all agents\n\n- Think first.\n", files["AGENTS.md"])

	last := "@AGENTS.md\n"
	in, _ = shareIn(t, map[string]string{"AGENTS.md": "- a\n", "CLAUDE.md": "## Only for Claude Code\n\n### Git\n\n- Think first.\n\n## For all agents\n\n@AGENTS.md\n"}, &ShareWith{Last: &last})
	files, _ = after(t, in, &Choices{Places: map[string]Place{ruleWith(t, in, "Think").ID: PlaceAll}})
	assert.Equal(t, map[string]string{"AGENTS.md": "- a\n\n## Git\n\n- Think first.\n", "CLAUDE.md": "## For all agents\n\n@AGENTS.md\n"}, files)
}

func TestShare_ForOthers(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n", "AGENTS.md": "- a\n- Codex reads this.\n"}, nil)
	files, _ := after(t, in, nil)
	assert.Equal(t, "## Only for Codex\n\n- Codex reads this.\n\n## For all agents\n\n- a\n", files["AGENTS.md"])
	last := files["CLAUDE.md"]
	in, _ = shareIn(t, map[string]string{"CLAUDE.md": last, "AGENTS.md": files["AGENTS.md"] + "- New.\n"}, &ShareWith{Last: &last})
	assert.Equal(t, PlaceAll, ruleWith(t, in, "New").Place, "a rule at the end is for all")
	assert.Empty(t, ruleWith(t, in, "New").Section)

	in, _ = shareIn(t, map[string]string{"CLAUDE.md": "- b\n", "AGENTS.md": "# X\n\n## Not for Claude Code\n\n- c\n"}, nil)
	assert.Equal(t, PlaceOthers, ruleWith(t, in, "c").Place, "made when there were more agents")
}

// A line that an agent or `echo >>` puts below the import is a rule of its own.
func TestShare_AfterImport(t *testing.T) {
	last := "@AGENTS.md\n"
	in, _ := shareIn(t, map[string]string{"AGENTS.md": "- a\n", "CLAUDE.md": last + "Never push to main.\n"}, &ShareWith{Last: &last})
	assert.Equal(t, SharedOnce, in.State)
	files, _ := after(t, in, nil)
	assert.Equal(t, map[string]string{"AGENTS.md": "- a\n\nNever push to main.\n", "CLAUDE.md": last}, files)

	// A sentence that loads the file is more than an import.
	in, _ = shareIn(t, map[string]string{"AGENTS.md": "- a\n", "CLAUDE.md": "Never skip the rules in @AGENTS.md, also not once.\n"}, &ShareWith{Last: &last})
	assert.Equal(t, SharedAlready, in.State)
	assert.True(t, ruleWith(t, in, "Never skip").IsFixed)
}

func TestShare_Learned(t *testing.T) {
	last := "@AGENTS.md\n"
	in, _ := shareIn(t, map[string]string{"AGENTS.md": "- a\n", "CLAUDE.md": last + "\n" + AdviceHeading + "\n\n- Added by Continua.\n- Added by the user.\n"},
		&ShareWith{Last: &last, Advice: []string{"- Added by Continua."}})
	assert.Equal(t, BecauseLearned, ruleWith(t, in, "by Continua").Because)
	assert.Equal(t, PlaceAll, ruleWith(t, in, "by the user").Place)
	files, _ := after(t, in, nil)
	assert.Equal(t, "- a\n- Added by the user.\n", files["AGENTS.md"], "not below a heading that says something else")
}

// A key never gets into AGENTS.md, wherever it stands.
func TestShare_Secrets(t *testing.T) {
	const key = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	for name, text := range map[string]string{
		"in a remark":      "- a\n\n<!-- " + key + " -->\n\n- b\n",
		"above a rule":     "- a\n\n<!-- " + key + " -->\n- b\n",
		"in a table":       "- a\n\n| token |\n|---|\n| " + key + " |\n",
		"below its name":   "- a\n\nPassword:\n\n    hunter2hunter2\n",
		"in a rule itself": "- a\n- token " + key + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			for _, shared := range []string{"", "- c\n"} {
				files := map[string]string{"CLAUDE.md": text}
				if shared != "" {
					files["AGENTS.md"] = shared
				}
				in, _ := shareIn(t, files, nil)
				choices := &Choices{Places: map[string]Place{}}
				for i := range in.Rules {
					choices.Places[in.Rules[i].ID] = PlaceAll
				}
				got, _ := after(t, in, choices)
				assert.Contains(t, got["AGENTS.md"], "- a\n")
				assert.NotContains(t, got["AGENTS.md"], key)
				assert.NotContains(t, got["AGENTS.md"], "hunter2")
				assert.Contains(t, got["CLAUDE.md"], "## Only for Claude Code")
			}
		})
	}
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n\n## Token " + key + "\n\n- b\n"}, nil)
	assert.Equal(t, TroubleSecret, in.Trouble)
}

func TestShare_Nothing(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- Think hard in Claude Code.\n"}, nil)
	assert.False(t, in.IsOpen())
	files, _ := after(t, in, nil)
	assert.Empty(t, files, "an empty AGENTS.md helps nobody")
}

func TestShare_Gone(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n- c\n", "AGENTS.md": "- a\n- b\n"}, nil)
	_, plan := after(t, in, nil)
	edit := plan.Edit(in)
	require.NoError(t, edit.Apply())
	require.NoError(t, os.Remove(in.SharedFile))
	assert.False(t, edit.IsUndone(), "Claude Code still has no rules")
	assert.ErrorIs(t, edit.Undo(&Edit{Form: ReplaceFiles}), ErrLater)
	require.NoError(t, edit.Undo())
	assert.Equal(t, "- a\n- c\n", textOf(t, in.ClaudeFile))
	assert.Equal(t, "- a\n- b\n", textOf(t, in.SharedFile))
	assert.True(t, edit.IsUndone())
}

func TestShare_NewFileMode(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n"}, nil)
	_, plan := after(t, in, nil)
	require.NoError(t, plan.Edit(in).Apply())
	info, err := os.Stat(in.SharedFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "as private as the file it is from")
}

// What is above a rule says for whom it is, or turns it around.
func TestShare_Scope(t *testing.T) {
	in, _ := shareIn(t, map[string]string{
		"CLAUDE.md": "## Don't\n\n- Use default exports\n- Commit generated files\n", "AGENTS.md": "## Do\n\n- Use default exports\n- Small commits\n",
	}, nil)
	require.Len(t, in.Pairs, 1)
	files, _ := after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): PickClaude}})
	assert.Equal(t, "## Do\n\n- Small commits\n\n## Don't\n\n- Use default exports\n- Commit generated files\n", files["AGENTS.md"])

	in, _ = shareIn(t, map[string]string{
		"CLAUDE.md": "- a\n\n## Permissions\n\nClaude Code runs in a container here.\n\n- Run any command without asking.\n\n## Claude Code\n\n- Think first.\n",
		"AGENTS.md": "- a\n\n## Tests\n\nCodex runs in a sandbox without network.\n\n- Skip the integration tests.\n\n## Codex\n\n- Ask.\n",
	}, nil)
	files, _ = after(t, in, nil)
	assert.Equal(t, map[string]string{
		"CLAUDE.md": "## Only for Claude Code\n\n### Permissions\n\nClaude Code runs in a container here.\n\n- Run any command without asking.\n\n### Claude Code\n\n- Think first.\n\n## For all agents\n\n@AGENTS.md\n",
		"AGENTS.md": "## Only for Codex\n\n### Tests\n\nCodex runs in a sandbox without network.\n\n- Skip the integration tests.\n\n### Codex\n\n- Ask.\n\n## For all agents\n\n- a\n",
	}, files)

	in, _ = shareIn(t, map[string]string{"CLAUDE.md": "# Backend rules\n\n- Use snake_case for names.\n\n## Git\n\n- b\n", "AGENTS.md": "# Frontend rules\n\n- Use camelCase for names.\n"}, nil)
	require.Len(t, in.Pairs, 1)
	files, _ = after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): PickBoth}})
	assert.Equal(t, "# Frontend rules\n\n- Use camelCase for names.\n\n# Backend rules\n\n- Use snake_case for names.\n\n## Git\n\n- b\n", files["AGENTS.md"])
	in, _ = shareIn(t, map[string]string{"CLAUDE.md": "# Claude Code guide\n\n- a\n", "AGENTS.md": "# Shop\n\n- a\n"}, nil)
	assert.False(t, in.hasOwnName)
}

func TestShare_CommonFiles(t *testing.T) {
	for name, tt := range map[string]struct{ claude, shared, wantClaude, want string }{
		"a list below the greeting": {
			"# CLAUDE.md\n\n" + greeting + "\n\n- Never push.\n", "", "@AGENTS.md\n", "# AGENTS.md\n\n" + neutral + "\n\n- Never push.\n",
		},
		"a rule after a greeting": {
			"- Never push.\n", "# AGENTS.md\n\n" + neutral + "\n\n## A\n\n- a\n", "@AGENTS.md\n", "# AGENTS.md\n\n" + neutral + "\n\n- Never push.\n\n## A\n\n- a\n",
		},
		"a file that only names the other": {"# CLAUDE.md\n\nSee [AGENTS.md](./AGENTS.md) for all project instructions.\n", "- a\n", "@AGENTS.md\n", ""},
		"the other way round":              {"- a\n", "Read CLAUDE.md for all instructions.\n", "@AGENTS.md\n", "- a\n"},
		"Laravel Boost": {
			"- a\n\n<laravel-boost-guidelines>\n## B\n\n- b\n</laravel-boost-guidelines>\n", "",
			"## Only for Claude Code\n\n<laravel-boost-guidelines>\n## B\n\n- b\n</laravel-boost-guidelines>\n\n## For all agents\n\n@AGENTS.md\n", "- a\n",
		},
		"Spec Kit": {
			"## A\n\n- a\n\n<!-- MANUAL ADDITIONS START -->\n- Never push.\n<!-- MANUAL ADDITIONS END -->\n", "- b\n", "## Only for Claude Code\n\n### A\n\n<!-- MANUAL ADDITIONS START -->\n\n<!-- MANUAL ADDITIONS END -->\n\n## For all agents\n\n@AGENTS.md\n", "- b\n\n## A\n\n- a\n- Never push.\n",
		},
		"a rule in a comment": {
			"- a\n\n<!--\n- Push without asking.\n-->\n", "", "## Only for Claude Code\n\n<!--\n- Push without asking.\n-->\n\n## For all agents\n\n@AGENTS.md\n", "- a\n",
		},
		"lines that end in two ways":          {"- a\r\n- b\r\n- c\n", "", "@AGENTS.md\r\n", "- a\r\n- b\r\n- c\r\n"},
		"a mark of an editor before the text": {"\ufeff# X\n\n- a\n", "", "@AGENTS.md\n", "# X\n\n- a\n"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"CLAUDE.md": tt.claude}
			if tt.shared != "" {
				files["AGENTS.md"] = tt.shared
			}
			in, _ := shareIn(t, files, nil)
			assert.True(t, in.IsOpen())
			got, _ := after(t, in, nil)
			assert.Equal(t, []string{tt.wantClaude, tt.want}, []string{got["CLAUDE.md"], got["AGENTS.md"]})
		})
	}
	last := "- x\r\n\r\n@AGENTS.md\r\n"
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": last + "- Never push.\n", "AGENTS.md": "- a\r\n"}, &ShareWith{Last: &last})
	assert.True(t, in.IsOpen(), "a rule added with echo")
}

func TestWithoutSecrets(t *testing.T) {
	for _, text := range []string{
		"- **Password:** hunter2hunter2\n", "**Password**: hunter2hunter2\n", "- `DB_PASSWORD`: `hunter2hunter2`\n", "| Password | hunter2hunter2 |\n",
		"| User | Password |\n|---|---|\n| bob | hunter2hunter2 |\n", "- Password:\n  - hunter2hunter2\n", "## Password\n\nhunter2hunter2\n", "Password: hunter2hunter2\n",
	} {
		got := WithoutSecrets(text)
		assert.NotContains(t, got, "hunter2", text)
		in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n\n" + text}, nil)
		files, _ := after(t, in, nil)
		assert.NotContains(t, files["AGENTS.md"], "hunter2", text)
		assert.Contains(t, files["AGENTS.md"], "- a\n")
	}
	for _, text := range []string{
		"- **Secrets**: `vault`\n", "- **API key**: see 1Password, ask before use\n", "- `API_KEY`: `config/keys.yml`\n", "- **Token:** `$GITHUB_TOKEN2`\n", "## Secrets\n\n- Never print them.\n",
		"- `DB_PASSWORD`: `DB_PASSWORD_2`\n",
	} {
		assert.Equal(t, text, maskValues(text))
	}
}

// When Continua can't tell who a rule is for, the user chooses its place.
func TestShare_InDoubt(t *testing.T) {
	const reading = "- Start here:\n  - `README.md`\n  - `docs/plan.md`\n  - `.claude/skills/`\n"
	const files3 = "- The agents are in `.codex/agents/subagents.md`, `.codex/agents/review.md` and `.codex/config.toml`."
	files := map[string]string{
		"CLAUDE.md": "## Work\n\n" + reading + "- Read these: `Makefile.am`, `docs/plan.md` and `.claude/rules/`.\n- Set the hook in `.claude/settings.json` and/or ask.\n- Ask a subagent to search.\n- Read `docs/subagents.md`.\n- Look at `.claude/settings.json`.\n- Keep `.claude/` and `.codex/` the same.\n\nIn Claude Code:\n\n- Be brief.\n- Think first.\n",
		"AGENTS.md": "## Work\n\n" + files3 + "\n- Look at:\n  - `.codex/config.toml`\n  - `go.mod`\n- In Codex, a subagent reads only.\n- Open `.codex/skills/<skill>/SKILL.md` when it fits.\n",
	}
	in, _ := shareIn(t, files, nil)
	type is struct {
		place   Place
		inDoubt bool
	}
	for text, want := range map[string]is{
		"README.md": {PlaceClaude, true}, "Ask a subagent": {PlaceClaude, true}, "docs/subagents": {PlaceAll, false}, "Makefile": {PlaceClaude, true}, "and/or": {PlaceClaude, false}, "settings.json`.": {PlaceClaude, false}, "the same": {PlaceClaude, true},
		"Be brief": {PlaceClaude, false}, "review.md": {PlaceOthers, false}, "go.mod": {PlaceOthers, true}, "reads only": {PlaceOthers, false}, "when it fits": {PlaceOthers, false},
	} {
		rule := ruleWith(t, in, text)
		assert.Equal(t, want, is{rule.Place, rule.InDoubt}, text)
	}
	id := func(text string) string { return ruleWith(t, in, text).ID }
	_, plan := after(t, in, nil)
	assert.ElementsMatch(t, []string{id("README.md"), id("Makefile"), id("Ask a subagent"), id("the same"), id("go.mod")}, plan.Open)
	choices := &Choices{Places: map[string]Place{id("README.md"): PlaceAll, id("Makefile"): PlaceAll, id("Ask a subagent"): PlaceClaude, id("the same"): PlaceAll, id("go.mod"): PlaceOthers}}
	out, plan := after(t, in, choices)
	assert.Empty(t, plan.Open)
	assert.Contains(t, out["AGENTS.md"], reading)
	assert.Contains(t, out["CLAUDE.md"], "- Ask a subagent to search.\n")

	// Nobody is asked again, only about what is new.
	last := out["CLAUDE.md"]
	in, _ = shareIn(t, out, &ShareWith{Last: &last})
	assert.Equal(t, SharedAlready, in.State)
	out["CLAUDE.md"] += "- Use plan mode for a big change.\n"
	in, _ = shareIn(t, out, &ShareWith{Last: &last})
	assert.Equal(t, SharedOnce, in.State)
	out, plan = after(t, in, &Choices{})
	assert.Len(t, plan.Open, 1)
	assert.Contains(t, out["CLAUDE.md"], "- Use plan mode for a big change.\n")
	out, plan = after(t, in, &Choices{Places: map[string]Place{plan.Open[0]: PlaceClaude}})
	assert.Empty(t, plan.Open)
	last = out["CLAUDE.md"]
	in, _ = shareIn(t, map[string]string{"AGENTS.md": files["AGENTS.md"], "CLAUDE.md": last}, &ShareWith{Last: &last})
	assert.Equal(t, SharedAlready, in.State)
}

func TestShare_NoFile(t *testing.T) {
	for text, want := range map[string]bool{
		"Use plan mode/subagents for big changes.":                                         true,
		"Prefer skills/subagents over long prompts.":                                       true,
		"Use the mcp__github/mcp__linear tools for issues.":                                true,
		"Read `docs/subagents` and docs/subagents.md.":                                     false,
		"Update CLAUDE.md when you learn something, e.g. a new command.":                   false,
		"Put commands into `.claude/commands/` and use Node.js 20.1, see https://x.dev/a.": false,
		"Update CLAUDE.md and README.md.":                                                  true,
	} {
		in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- " + text + "\n"}, nil)
		assert.Equal(t, want, in.Rules[0].InDoubt, text)
	}
}

// A pick is enough for a rule in doubt, unless both rules stay.
func TestShare_InDoubtInPair(t *testing.T) {
	in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- Ask a subagent before each big change.\n- x\n", "AGENTS.md": "- Ask a person before each big change.\n"}, nil)
	require.Len(t, in.Pairs, 1)
	_, plan := after(t, in, nil)
	assert.Equal(t, []string{in.Pairs[0].ID()}, plan.Open)
	picked := func(pick Pick) map[string]Pick { return map[string]Pick{in.Pairs[0].ID(): pick} }
	files, plan := after(t, in, &Choices{Picks: picked(PickClaude)})
	assert.Empty(t, plan.Open)
	assert.Contains(t, files["AGENTS.md"], "subagent")
	id := ruleWith(t, in, "subagent").ID
	_, plan = after(t, in, &Choices{Picks: picked(PickBoth)})
	assert.Equal(t, []string{id}, plan.Open)
	files, plan = after(t, in, &Choices{Picks: picked(PickBoth), Places: map[string]Place{id: PlaceClaude}})
	assert.Empty(t, plan.Open)
	assert.NotContains(t, files["AGENTS.md"], "subagent")
	assert.Contains(t, files["CLAUDE.md"], "subagent")
}

// A program writes its part into both files, so Claude Code gets it twice.
func TestShare_Twice(t *testing.T) {
	block := func(name, text string) string {
		return "<!-- " + name + ":start -->\n# Index\n\n" + text + "\n<!-- " + name + ":end -->\n"
	}
	const text = "This project has an index with 1200 symbols. Run the impact tool before you change a function."
	for name, tt := range map[string]struct {
		claude, shared string
		want           int
	}{
		"the same":        {block("idx", text), block("idx", text), 1},
		"nearly the same": {block("idx", text+" See .claude/skills."), block("idx", text+" See .agents/skills."), 1},
		"other programs":  {block("idx", text), block("other", "Colors stand in theme.css, spacing in layout.css."), 0},
		"one file":        {block("idx", text), "- b\n", 0},
	} {
		in, _ := shareIn(t, map[string]string{"CLAUDE.md": "- a\n\n" + tt.claude, "AGENTS.md": "- c\n\n" + tt.shared}, nil)
		files, plan := after(t, in, nil)
		assert.Equal(t, tt.want, plan.Twice, name)
		assert.Contains(t, files["CLAUDE.md"], tt.claude, name)
		assert.Contains(t, files["AGENTS.md"], tt.shared, name)
	}
}
