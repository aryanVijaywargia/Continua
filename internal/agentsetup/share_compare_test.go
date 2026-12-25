package agentsetup

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShare_FoundPairs(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "## Code\n\n- Indent with tabs.\n- Never commit without a review.\n- A line has at most 100 characters.\n- Ask Claude Code to look at it.\n- The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789.\n- Run the tests.\n",
		"AGENTS.md": "## Code\n\n- Two spaces for each level.\n- Somebody else looks at a change first.\n- A line has at most 120 characters.\n- In Codex, stay in the sandbox.\n- Run the tests.\n",
	}
	in, _ := shareIn(t, files, nil)
	require.Len(t, in.Pairs, 1, "only the words of one pair are alike")
	assert.Empty(t, in.Pairs[0].Kind)

	texts := func(rules []SharedRule) (texts []string) {
		for i := range rules {
			texts = append(texts, rules[i].Text)
		}
		return texts
	}
	claude, shared := in.ToCompare()
	assert.Equal(t, []string{"- Indent with tabs.", "- Never commit without a review.", "- A line has at most 100 characters."}, texts(claude), "no key, and nothing for one agent")
	assert.Equal(t, []string{"- Two spaces for each level.", "- Somebody else looks at a change first.", "- A line has at most 120 characters."}, texts(shared))

	id := func(text string) string { return ruleWith(t, in, text).ID }
	found := []RulePair{
		{Claude: id("Never commit"), Shared: id("Somebody else"), Kind: PairSame, Why: "Both want a review."},
		{Claude: id("tabs"), Shared: id("Two spaces"), Kind: PairAgainst, Why: "Tabs or spaces."},
		{Claude: id("tabs"), Shared: id("Somebody else"), Kind: PairSame},
		{Claude: "rule_gone", Shared: id("120"), Kind: PairAgainst},
		{Claude: id("ghp_"), Shared: id("120"), Kind: PairSame},
		{Claude: id("Run the tests"), Shared: id("120"), Kind: PairSame},
		{Claude: id("120"), Shared: id("100"), Kind: PairSame},
	}
	in, _ = shareIn(t, files, &ShareWith{Found: found})
	require.Len(t, in.Pairs, 3)
	one := func(p RulePair) RuleSides {
		return RuleSides{Claude: []string{p.Claude}, Shared: []string{p.Shared}, Kind: p.Kind, Why: []string{p.Why}}
	}
	assert.Equal(t, []RuleSides{one(found[1]), one(found[0]), {Claude: []string{id("100")}, Shared: []string{id("120")}}}, in.Pairs, "a contradiction comes first")

	// The user has to pick, as with the others.
	out, plan := after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): PickShared, in.Pairs[1].ID(): PickClaude, in.Pairs[2].ID(): PickBoth}})
	assert.Empty(t, plan.Open)
	assert.Contains(t, out["AGENTS.md"], "- Two spaces for each level.\n- Never commit without a review.\n- A line has at most 120 characters.\n")
	assert.NotContains(t, out["AGENTS.md"]+out["CLAUDE.md"], "Indent with tabs")
	assert.NotContains(t, out["AGENTS.md"]+out["CLAUDE.md"], "Somebody else")

	// After it, or with rules in one file only, there is nothing to compare.
	for _, files := range []map[string]string{
		out,
		{"CLAUDE.md": files["CLAUDE.md"]},
		{"CLAUDE.md": files["CLAUDE.md"], "AGENTS.md": "## Code\n\n- Run the tests.\n"},
		{"CLAUDE.md": files["CLAUDE.md"], "AGENTS.md": files["AGENTS.md"], ".agents/agentsync.toml": ""},
	} {
		in, _ = shareIn(t, files, &ShareWith{Found: found})
		claude, shared = in.ToCompare()
		assert.Empty(t, append(claude, shared...))
		assert.Empty(t, in.Pairs)
	}
}

// The words of these two say nothing about each other, so only an agent can find that they contradict.
func TestShare_FoundOtherWords(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "## Database\n\n- Existing migrations are immutable.\n",
		"AGENTS.md": "## Database\n\n- You may rewrite the files in `db/migrations` until the first release.\n",
	}
	in, _ := shareIn(t, files, nil)
	assert.Empty(t, in.Pairs)
	claude, shared := in.ToCompare()
	require.Len(t, claude, 1)
	require.Len(t, shared, 1)
	found := RulePair{Claude: claude[0].ID, Shared: shared[0].ID, Kind: PairAgainst, Why: "One forbids what the other allows."}
	in, _ = shareIn(t, files, &ShareWith{Found: []RulePair{found}})
	assert.Equal(t, []RulePair{found}, in.Found)
	require.Len(t, in.Pairs, 1)
	_, plan := after(t, in, nil)
	assert.Equal(t, []string{in.Pairs[0].ID()}, plan.Open, "the user picks one")
}

// A file can say something in two places. When the user picks the rule of the other file, both go.
func TestShare_FoundTwoPlaces(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "## Database\n\n- Existing migrations are immutable.\n- x\n",
		"AGENTS.md": "## Database\n\n- You may rewrite the files in `db/schema` until the first release.\n- Be brief.\n\n## Release\n\n- Before the first release, change the old SQL file and add none.\n- Old SQL files stay as they are.\n",
	}
	in, _ := shareIn(t, files, nil)
	id := func(text string) string { return ruleWith(t, in, text).ID }
	mine, one, two, alike := id("immutable"), id("rewrite"), id("Before the first"), id("stay as they are")
	found := []RulePair{
		{Claude: mine, Shared: two, Kind: PairAgainst, Why: "B."},
		{Claude: mine, Shared: one, Kind: PairAgainst, Why: "A."},
		{Claude: mine, Shared: alike, Kind: PairSame, More: PickClaude},
	}
	in, _ = shareIn(t, files, &ShareWith{Found: found})
	assert.Equal(t, []RuleSides{{Claude: []string{mine}, Shared: []string{one, two}, Kind: PairAgainst, Why: []string{"B.", "A."}}}, in.Pairs)
	assert.Equal(t, found, in.Found)
	pick := func(pick Pick) (map[string]string, *SharePlan) {
		return after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): pick}})
	}
	out, plan := pick(PickClaude)
	assert.Equal(t, "## Database\n\n- Existing migrations are immutable.\n- Be brief.\n- x\n\n## Release\n\n- Old SQL files stay as they are.\n", out["AGENTS.md"])
	assert.Equal(t, []int{4, 4, 0}, []int{plan.All, plan.Moved, len(plan.Against)})
	out, plan = pick(PickShared)
	assert.NotContains(t, out["AGENTS.md"]+out["CLAUDE.md"], "immutable")
	assert.Equal(t, []int{5, 5}, []int{plan.All, plan.Moved})
	assert.ElementsMatch(t, []RulesAgainst{{one, alike}, {two, alike}}, plan.Against, "the shared file says the opposite itself")
	out, plan = pick(PickBoth)
	assert.Contains(t, out["AGENTS.md"], "immutable")
	assert.Empty(t, plan.Against, "the user says that they fit together")
	_, plan = after(t, in, nil)
	assert.Equal(t, []string{in.Pairs[0].ID()}, plan.Open)

	// The other way round, and with two rules that have one in common each.
	turned := map[string]string{"CLAUDE.md": files["AGENTS.md"], "AGENTS.md": files["CLAUDE.md"]}
	in, _ = shareIn(t, turned, nil)
	mine, one, two, alike = id("immutable"), id("rewrite"), id("Before the first"), id("stay as they are")
	other := id("- x")
	in, _ = shareIn(t, turned, &ShareWith{Found: []RulePair{
		{Claude: one, Shared: mine, Kind: PairAgainst}, {Claude: two, Shared: other, Kind: PairAgainst}, {Claude: two, Shared: mine, Kind: PairAgainst},
		{Claude: alike, Shared: mine, Kind: PairSame},
	}})
	require.Len(t, in.Pairs, 1)
	assert.Equal(t, [][]string{{one, two}, {mine, other}}, [][]string{in.Pairs[0].Claude, in.Pairs[0].Shared})
	out, plan = pick(PickClaude)
	assert.Equal(t, "## Database\n\n- You may rewrite the files in `db/schema` until the first release.\n- Be brief.\n\n## Release\n\n- Before the first release, change the old SQL file and add none.\n- Old SQL files stay as they are.\n", out["AGENTS.md"])
	assert.ElementsMatch(t, []RulesAgainst{{one, alike}, {two, alike}}, plan.Against)
}

// A rule of a contradiction is in no pair with another one that has nearly the same words, but the user hears of it.
func TestShare_AlikeBesideFound(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "- A line has at most 100 characters.\n",
		"AGENTS.md": "- Break each text at column 80.\n- A line has at most 120 characters.\n",
	}
	in, _ := shareIn(t, files, nil)
	mine, other, alike := ruleWith(t, in, "100").ID, ruleWith(t, in, "column").ID, ruleWith(t, in, "120").ID
	in, _ = shareIn(t, files, &ShareWith{Found: []RulePair{{Claude: mine, Shared: other, Kind: PairAgainst}}})
	require.Len(t, in.Pairs, 1)
	for pick, want := range map[Pick]int{PickClaude: 1, PickShared: 1, PickBoth: 1, "": 0} {
		_, plan := after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): pick}})
		require.Len(t, plan.Alike, want, pick)
		if want > 0 {
			assert.Equal(t, AlikeRules{mine, alike}, plan.Alike[0])
		}
	}
	in, _ = shareIn(t, files, &ShareWith{Found: []RulePair{{Claude: mine, Shared: other, Kind: PairAgainst}, {Claude: mine, Shared: alike, Kind: PairAgainst}}})
	_, plan := after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): PickClaude}})
	assert.Empty(t, plan.Alike, "it is in the same choice")
}

// Two rules that each say something more both stay. The user picks only when Continua would ask anyway.
func TestShare_EachSaysMore(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "- Run the tests and the linter before a commit.\n- Ask first.\n- Be brief.\n",
		"AGENTS.md": "- Run the tests and the build before a commit.\n- Say what you plan to do.\n- Few words.\n- Short answers.\n",
	}
	in, _ := shareIn(t, files, nil)
	id := func(text string) string { return ruleWith(t, in, text).ID }
	in, _ = shareIn(t, files, &ShareWith{Found: []RulePair{
		{Claude: id("linter"), Shared: id("build"), Kind: PairSame, More: PickBoth, Why: "A."},
		{Claude: id("Ask"), Shared: id("plan to"), Kind: PairSame, More: PickBoth, Why: "B."},
		{Claude: id("Be brief"), Shared: id("Few"), Kind: PairSame},
		{Claude: id("Be brief"), Shared: id("Short"), Kind: PairSame},
	}})
	require.Len(t, in.Pairs, 2)
	assert.Equal(t, []int{1, 1}, []int{in.Apart, in.LeftOut}, "ask first and say what you plan, be brief and short answers")
	assert.Equal(t, []any{PickBoth, []string{"A."}}, []any{in.Pairs[0].More, in.Pairs[0].Why})
	first, second := in.Pairs[0].ID(), in.Pairs[1].ID()
	out, plan := after(t, in, &Choices{Picks: map[string]Pick{first: PickBoth, second: PickClaude}})
	for _, text := range []string{"linter", "build", "Ask first", "plan to do", "Be brief", "Short answers"} {
		assert.Contains(t, out["AGENTS.md"], text)
	}
	assert.NotContains(t, out["AGENTS.md"], "Few words")
	assert.Equal(t, []string{id("Short")}, plan.Repeated)
	for _, pick := range []Pick{PickShared, PickBoth, ""} {
		_, plan = after(t, in, &Choices{Picks: map[string]Pick{first: PickBoth, second: pick}})
		assert.Empty(t, plan.Repeated, pick)
	}
	in.Found[3].More = PickShared
	_, plan = after(t, in, &Choices{Picks: map[string]Pick{first: PickBoth, second: PickClaude}})
	assert.Empty(t, plan.Repeated, "it says more, so nobody should take it out")
}

// What says the same only in a part does not have to contradict what the other one contradicts.
func TestShare_EachSaysMoreIsNotAgainst(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "- Indent with tabs, and lint before you commit.\n",
		"AGENTS.md": "- Two spaces for each level.\n- Check the style first, then run all tests.\n",
	}
	in, _ := shareIn(t, files, nil)
	mine, spaces, style := ruleWith(t, in, "tabs").ID, ruleWith(t, in, "spaces").ID, ruleWith(t, in, "style").ID
	for more, count := range map[Pick]int{PickBoth: 0, "": 1} {
		in, _ = shareIn(t, files, &ShareWith{Found: []RulePair{
			{Claude: mine, Shared: spaces, Kind: PairAgainst}, {Claude: mine, Shared: style, Kind: PairSame, More: more},
		}})
		_, plan := after(t, in, &Choices{Picks: map[string]Pick{in.Pairs[0].ID(): PickShared}})
		assert.Len(t, plan.Against, count, more)
	}
}

// The token stands for the files in their folder, so another project with the same rules has another one.
func TestShare_TokenOfFolder(t *testing.T) {
	files := map[string]string{"CLAUDE.md": "- a\n", ".claude/skills/x/SKILL.md": skillText("x", "")}
	one, first := shareIn(t, files, nil)
	two, second := shareIn(t, files, nil)
	_, planned := after(t, one, nil)
	_, other := after(t, two, nil)
	assert.NotEqual(t, planned.Token, other.Token)
	assert.NotEqual(t, ReadProjectSkills(&Places{}, first, twoAgents).Token, ReadProjectSkills(&Places{}, second, twoAgents).Token)
}

// The list for the user ends somewhere, and Continua says how many pairs are not in it. What the agent said about two
// rules with nearly the same words is there anyway.
func TestShare_ManyPairs(t *testing.T) {
	var claude, shared strings.Builder
	for i := range mostSame + 3 {
		fmt.Fprintf(&claude, "- Mine%d apple%d pear%d.\n", i, i, i)
		fmt.Fprintf(&shared, "- Other%d stone%d brick%d.\n", i, i, i)
	}
	claude.WriteString("- Always run the linter and the tests before you push a commit.\n")
	shared.WriteString("- Always run the linter and the build before you push a commit.\n")
	files := map[string]string{"CLAUDE.md": claude.String(), "AGENTS.md": shared.String()}
	in, _ := shareIn(t, files, nil)
	found := make([]RulePair, 0, mostSame+4)
	for i := range mostSame + 3 {
		found = append(found, RulePair{Claude: ruleWith(t, in, fmt.Sprintf("Mine%d ", i)).ID, Shared: ruleWith(t, in, fmt.Sprintf("Other%d ", i)).ID, Kind: PairSame})
	}
	found = append(found, RulePair{Claude: ruleWith(t, in, "the tests").ID, Shared: ruleWith(t, in, "the build").ID, Kind: PairSame, More: PickClaude})
	in, _ = shareIn(t, files, &ShareWith{Found: found})
	require.Len(t, in.Pairs, mostSame+1)
	assert.Equal(t, []int{0, 3}, []int{in.Apart, in.LeftOut})
	assert.Equal(t, PickClaude, in.Pairs[mostSame].More)
}
