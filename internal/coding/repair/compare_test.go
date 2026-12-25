package repair

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/helper"
)

func TestCompare(t *testing.T) {
	var task helper.Task
	writes := ""
	p := newPlace(t, func(_ context.Context, given *helper.Task) (string, error) {
		task = *given
		if writes != "" {
			put(t, given.Folder, pairsFile, writes)
		}
		return "I found them.", nil
	})
	rule := func(id, section, text string) agentsetup.SharedRule {
		return agentsetup.SharedRule{ID: "rule_" + id, Section: section, Text: text}
	}
	target := &answers.RulesTarget{
		Project: "project_1",
		Claude:  []agentsetup.SharedRule{rule("0123456789abcdef", "Code", "- Indent with tabs."), rule("c2", "", "- Ask first.")},
		Shared:  []agentsetup.SharedRule{rule("fedcba9876543210", "Style", "- Two spaces."), rule("s2", "", "- Ask before.")},
	}
	run := func(text string) *coding.Repair {
		t.Helper()
		writes = text
		r, err := p.StartCompare(t.Context(), target)
		require.NoError(t, err)
		return p.ended(t, r.ID())
	}
	stored := func() (text string) {
		t.Helper()
		require.NoError(t, p.section.View(func(db *coding.DB) error {
			lines, err := db.WrittenLines(t.Context())
			text = lines[coding.CompareSubject("project_1")]
			return err
		}))
		return text
	}
	_, err := p.StartCompare(t.Context(), nil)
	require.ErrorIs(t, err, ErrNothing)

	first := run(`[
		{"claude":"C2","shared":"S2","kind":"same","why":"Both ask first."},
		{"claude":"C1","shared":"S1","kind":"same","why":"No."},
		{"claude":"C1","shared":"S1","kind":"against","why":"Tabs or two spaces, key ghp_abcdefghijklmnopqrstuvwxyz0123456789."},
		{"claude":"C9","shared":"S1","kind":"against"},
		{"claude":"C1","shared":"S2","kind":"other"}
	]`)
	require.Equal(t, coding.RepairReady, first.State, first.Problem)
	assert.Equal(t, []any{coding.KindCompareRules, "rules:project_1", "I found them."}, []any{first.Kind, first.Subject, first.Says})
	assert.Contains(t, task.Prompt, "## C1\n\nSection: Code\n\n- Indent with tabs.\n")
	assert.Contains(t, task.Prompt, "## S2\n\n- Ask before.\n")
	assert.Empty(t, task.Read, "it needs no file of the project")
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_0123456789abcdef","shared":"rule_fedcba9876543210","kind":"against","why":"Tabs or two spaces, key [`)
	assert.Contains(t, stored(), `{"claude":"rule_c2","shared":"rule_s2","kind":"same","why":"Both ask first."}]`)
	assert.Equal(t, 2, strings.Count(stored(), `"kind"`))
	assert.NotContains(t, stored(), "ghp_")

	// A run that fails leaves the answer that is there. A new answer takes its place.
	before := stored()
	for text, problem := range map[string]string{
		"":     "",
		"null": string(errNoPairs), "no": string(errNoPairs), `{"claude":"C1"}`: string(errNoPairs), `[{"claude":"C7","shared":"S1","kind":"same"}]`: string(errNoPairs),
	} {
		r := run(text)
		assert.Equal(t, []any{coding.RepairFailed, problem}, []any{r.State, r.Problem}, text)
	}
	assert.Equal(t, before, stored())
	require.ErrorIs(t, p.change(t, func(db *coding.DB) error { return db.SaveRepair(t.Context(), first.ID(), nil) }), coding.ErrRepairState)
	second := run("[]")
	assert.Equal(t, coding.RepairReady, second.State)
	assert.Contains(t, stored(), `"pairs":[]`)
	assert.Equal(t, coding.RepairDiscarded, p.ended(t, first.ID()).State)

	// A rule can contradict two others, and one of two that say the same can say more.
	run(`[
		{"claude":"C1","shared":"S1","kind":"against","more":"shared"},{"claude":"C1","shared":"S2","kind":"against"},{"claude":"C1","shared":"S2","kind":"against"},
		{"claude":"C2","shared":"S2","kind":"same","more":"shared"},{"claude":"C2","shared":"S1","kind":"same"}
	]`)
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_0123456789abcdef","shared":"rule_fedcba9876543210","kind":"against"},{"claude":"rule_0123456789abcdef","shared":"rule_s2","kind":"against"},{"claude":"rule_c2","shared":"rule_s2","kind":"same","more":"shared"},{"claude":"rule_c2","shared":"rule_fedcba9876543210","kind":"same"}]`)
	run(`[{"claude":"C2","shared":"S2","kind":"same","more":"S2"}]`)
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_c2","shared":"rule_s2","kind":"same"}]`)

	// The pairs of before stay: the user can have picked a rule.
	target.Known = []answers.FoundPair{{Claude: "rule_c2", Shared: "rule_s2", Kind: agentsetup.PairAgainst, Why: "Before."}}
	run(`[{"claude":"C2","shared":"S2","kind":"same"}]`)
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_c2","shared":"rule_s2","kind":"against","why":"Before."}]`)
	run(`[{"claude":"C1","shared":"S1","kind":"same"},{"claude":"S1","shared":"C1","kind":"same"}]`)
	assert.Contains(t, stored(), `"why":"Before."},{"claude":"rule_0123456789abcdef","shared":"rule_fedcba9876543210","kind":"same"}]`)

	// It can see more than the time before, but never less.
	target.Known = []answers.FoundPair{{Claude: "rule_c2", Shared: "rule_s2", Kind: agentsetup.PairSame}}
	run(`[{"claude":"C2","shared":"S2","kind":"same","more":"claude","why":"More."}]`)
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_c2","shared":"rule_s2","kind":"same","more":"claude","why":"More."}]`)
	run(`[{"claude":"C2","shared":"S2","kind":"against","why":"No."}]`)
	assert.Contains(t, stored(), `"pairs":[{"claude":"rule_c2","shared":"rule_s2","kind":"against","why":"No."}]`)
	target.Known[0] = answers.FoundPair{Claude: "rule_c2", Shared: "rule_s2", Kind: agentsetup.PairSame, More: agentsetup.PickShared, Why: "Before."}
	run(`[{"claude":"C2","shared":"S2","kind":"same","why":"No."}]`)
	assert.Contains(t, stored(), `"more":"shared","why":"Before."}]`)
	run(`[{"claude":"C2","shared":"S2","kind":"same","more":"none"}]`)
	assert.Contains(t, stored(), `"more":"shared","why":"Before."}]`)
	run(`[{"claude":"C2","shared":"S2","kind":"same","more":"both","why":"Each."}]`)
	assert.Contains(t, stored(), `"more":"both","why":"Each."}]`)

	// A long list of what is the same leaves the place for a contradiction.
	target.Known = slices.Repeat([]answers.FoundPair{{Claude: "rule_x", Shared: "rule_y", Kind: agentsetup.PairSame}}, mostSame)
	run(`[{"claude":"C2","shared":"S2","kind":"same"},{"claude":"C2","shared":"S2","kind":"same"},{"claude":"C1","shared":"S1","kind":"against"}]`)
	assert.Contains(t, stored(), `"left":1}`)
	assert.Contains(t, stored(), `"kind":"against"`)
	assert.NotContains(t, stored(), "rule_c2")
	for i := range target.Known {
		target.Known[i].More = agentsetup.PickBoth
	}
	run(`[{"claude":"C2","shared":"S2","kind":"same"}]`)
	assert.Contains(t, stored(), "rule_c2", "nobody looks through the others")
	target.Known = []answers.FoundPair{{Claude: "rule_c2", Shared: "rule_s2", Kind: agentsetup.PairAgainst, Why: "Before."}}
	run("[]")

	// The work on a line does not end it.
	require.NoError(t, p.section.View(func(db *coding.DB) error {
		id, err := db.StartRepair(t.Context(), &coding.Repair{Kind: answers.KindLine, Subject: "habit_1", Agent: "claude_code"})
		require.NoError(t, err)
		return db.EndRepair(t.Context(), id, &coding.Repair{State: coding.RepairReady, Line: "Ask first."})
	}))
	assert.Contains(t, stored(), `"why":"Before."`)
}

func TestWhyOf(t *testing.T) {
	assert.Equal(t, "One wants tabs.", whyOf(" One wants tabs.\n"))
	for _, text := range []string{"a\nb", "a\x1b[31m", "\xff", string(make([]byte, 300))} {
		assert.Empty(t, whyOf(text), "%q", text)
	}
}
