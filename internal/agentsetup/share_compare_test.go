package agentsetup

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShare_FoundPairs(t *testing.T) {
	files := map[string]string{
		"CLAUDE.md": "## Code\n\n- Indent with tabs.\n- Never commit without a review.\n- A line has at most 100 characters.\n- Ask a subagent to look at it.\n- The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789.\n- Run the tests.\n",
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
		{Claude: id("tabs"), Shared: id("120"), Kind: PairAgainst},
		{Claude: "rule_gone", Shared: id("120"), Kind: PairAgainst},
		{Claude: id("ghp_"), Shared: id("120"), Kind: PairSame},
		{Claude: id("Run the tests"), Shared: id("120"), Kind: PairSame},
		{Claude: id("120"), Shared: id("100"), Kind: PairSame},
	}
	in, _ = shareIn(t, files, &ShareWith{Found: found})
	require.Len(t, in.Pairs, 3)
	assert.Equal(t, []RulePair{found[1], found[0], {Claude: id("100"), Shared: id("120")}}, in.Pairs, "a contradiction comes first")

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
