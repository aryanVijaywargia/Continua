package answers

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

// openFacts reads the made-up history with the planted facts into a new file.
func openFacts(t *testing.T) (*coding.DB, *samplekit.Facts) {
	t.Helper()
	return openFactsIn(t, t.TempDir())
}

func openFactsIn(t *testing.T, dir string) (*coding.DB, *samplekit.Facts) {
	t.Helper()
	ctx := context.Background()
	facts, err := samplekit.WriteFacts(dir, samplekit.Options{End: time.Now()})
	require.NoError(t, err)
	db, err := coding.Open(ctx, filepath.Join(dir, "coding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	progress, err := db.ReadOnce(ctx, claudecode.NewHistory(filepath.Join(dir, "claude", "projects")))
	require.NoError(t, err)
	require.Zero(t, progress.FilesFailed)
	return db, facts
}

// projectID returns the id of the project with this name.
func projectID(t *testing.T, db *coding.DB, name string) string {
	t.Helper()
	page, err := db.Sessions(context.Background(), &coding.SessionQuery{})
	require.NoError(t, err)
	i := slices.IndexFunc(page.Repositories, func(v coding.FacetValue) bool { return v.Label == name })
	require.GreaterOrEqual(t, i, 0, name)
	return page.Repositories[i].Value
}

// The claims are the planted facts and nothing else, and their proof opens the steps.
func TestFacts(t *testing.T) {
	ctx := context.Background()
	db, facts := openAllowed(t, true)
	s := newMadeUpSetup(t)
	setup := &SetupScope{Places: &s.places, Projects: harborIn(s.project, facts.Folder)}
	claims, err := Claims(ctx, db, setup, &coding.Filter{Projects: []string{projectID(t, db, facts.Name)}})
	require.NoError(t, err)

	left := slices.Clone(claims)
	for _, fact := range facts.Facts {
		i := slices.IndexFunc(left, func(c Claim) bool { return c.Kind == fact.Kind && strings.Contains(c.Says, fact.About) })
		if !assert.GreaterOrEqual(t, i, 0, "no claim says %s about %q", fact.Kind, fact.About) {
			continue
		}
		claim := left[i]
		left = slices.Delete(left, i, i+1)
		t.Log(claim.Says)
		assert.Equal(t, []int{fact.Sessions, fact.OfSessions}, []int{claim.Sessions, claim.OfSessions}, claim.Says)
		assert.Equal(t, fact.StillTrue, string(claim.StillTrue), claim.Says)
		assert.Equal(t, fact.Setup, claim.Setup, claim.Says)
		assert.NotEmpty(t, claim.Next, claim.Says)
		assert.Contains(t, claim.Says, strings.TrimSuffix(claim.About(), "…"))
		require.Len(t, claim.Proof, maxProof, claim.Says)
		for _, proof := range claim.Proof {
			assertProof(t, db, &claim, proof, fact.Proof)
		}
		again, err := FindClaim(ctx, db, setup, claim.ID)
		require.NoError(t, err)
		assert.Equal(t, claim.Says, again.Says)
		cases, total, err := again.Cases(ctx, db, 2, 0)
		require.NoError(t, err)
		assert.Len(t, cases, 2)
		assert.GreaterOrEqual(t, total, fact.Sessions)
	}
	for _, claim := range left {
		t.Errorf("a claim that is no planted fact: %s", claim.Says)
	}

	said, err := json.Marshal(claims)
	require.NoError(t, err)
	for _, trap := range slices.Concat(facts.NoClaimAbout, facts.Secrets, []string{facts.ForeignWord}) {
		assert.NotContains(t, string(said), trap)
	}
}

func assertProof(t *testing.T, db *coding.DB, claim *Claim, proof coding.Proof, text string) {
	t.Helper()
	ctx := context.Background()
	detail, err := db.Session(ctx, proof.Step.SessionID)
	require.NoError(t, err)
	if !claim.Setup {
		assert.Equal(t, claim.Repository.ID, detail.Session.Repository.ID)
	}
	if text == "" {
		return
	}
	input, output, err := db.StepText(ctx, proof.Step.ID)
	require.NoError(t, err, claim.Says)
	assert.Contains(t, input.Text+output.Text, text, claim.Says)
}

// What is over comes last, and the first ones are those that an agent can use at once.
func TestClaims_Order(t *testing.T) {
	db, facts := openFacts(t)
	claims, err := Claims(context.Background(), db, nil, &coding.Filter{Projects: []string{projectID(t, db, facts.Name)}})
	require.NoError(t, err)
	require.NotEmpty(t, claims)
	assert.Equal(t, string(coding.FindingWorkedInstead), claims[0].Kind)
	assert.Equal(t, coding.NoLonger, claims[len(claims)-1].StillTrue)

	few, err := Claims(context.Background(), db, nil, &coding.Filter{}, string(coding.HabitRefused), string(coding.FindingRepeated))
	require.NoError(t, err)
	assert.Len(t, few, 2)
	none, err := Claims(context.Background(), db, nil, &coding.Filter{Machines: []string{"another"}})
	require.NoError(t, err)
	assert.Empty(t, none)
	_, err = FindClaim(context.Background(), db, nil, "claim_x")
	assert.ErrorIs(t, err, coding.ErrNotFound)
}

func TestClaims_Decided(t *testing.T) {
	ctx := context.Background()
	db, _ := openFacts(t)
	claim := func(kind coding.FindingKind) *Claim {
		claims, err := Claims(ctx, db, nil, &coding.Filter{}, string(kind))
		require.NoError(t, err)
		if len(claims) == 0 {
			return nil
		}
		require.Len(t, claims, 1)
		return &claims[0]
	}
	decide := func(c *Claim, decision coding.Decision) {
		require.NoError(t, db.Decide(ctx, []string{SubjectID(c.ID)}, &decision))
	}
	decide(claim(coding.FindingUnmarked), coding.Decision{State: coding.DecisionApplied})
	assert.Equal(t, coding.NotKnown, claim(coding.FindingUnmarked).StillTrue)
	decide(claim(coding.FindingUnmarked), coding.Decision{State: coding.DecisionRejected, Reason: "no"})
	assert.Nil(t, claim(coding.FindingUnmarked))

	kind := string(coding.HabitLargeOutput)
	for _, state := range []coding.DecisionState{coding.DecisionApplied, coding.DecisionRejected} {
		large, err := Claims(ctx, db, nil, &coding.Filter{}, kind)
		require.NoError(t, err)
		decide(&large[0], coding.Decision{State: state, Reason: "no"})
		left, err := Claims(ctx, db, nil, &coding.Filter{}, kind)
		require.NoError(t, err)
		assert.Len(t, left, len(large)-1)
		done, err := Decided(ctx, db, &coding.Filter{})
		require.NoError(t, err)
		require.Len(t, done, 1)
		assert.Equal(t, large[0].ID, done[0].ID)
		assert.Equal(t, state, done[0].Decision.State)
		found, err := FindClaim(ctx, db, nil, done[0].ID)
		require.NoError(t, err)
		assert.Equal(t, done[0], *found)
		decide(&done[0], coding.Decision{State: coding.DecisionOpen})
		again, err := Claims(ctx, db, nil, &coding.Filter{}, kind)
		require.NoError(t, err)
		require.Len(t, again, len(large))
		for i := range again {
			assert.Zero(t, again[i].Decision, "as if nobody had decided, so it is in its group again")
		}
	}
}

func TestCall(t *testing.T) {
	const id = "1b2c3d4e-5f60-4a7b-8c9d-0e1f2a3b4c5d"
	for name, want := range map[string]string{
		"cat <path>":            "reading files with `cat`",
		"sed -n <lines> <path>": "reading files with `sed`",
		"cat <path> | jq .a":    "`cat <path> | jq .a`",
		"cat <path>; cat <path>; sed -n <lines> <path> | head": "reading files with `cat` and `sed` and `head`",
		"cat <path>; make":      "`cat <path>; make`",
		"cat all.json":          "`cat all.json`",
		"mcp__tracker__search":  "the tool `search` of the MCP server `tracker`",
		"mcp__" + id + "__list": "the tool `list` of the claude.ai connector `1b2c3d4e…`",
	} {
		assert.Equal(t, want, call(name))
	}
	assert.Equal(t, "`Cat`", upperFirst("`Cat`"))
}

// Hidden text is in no sentence, and what has no text is still said.
func TestClaims_HiddenText(t *testing.T) {
	ctx := context.Background()
	db, facts := openFacts(t)
	hide := true
	require.NoError(t, db.ChangeSettings(ctx, coding.SettingsChange{HideText: &hide}))
	claims, err := Claims(ctx, db, nil, &coding.Filter{})
	require.NoError(t, err)
	require.NotEmpty(t, claims)
	said, err := json.Marshal(claims)
	require.NoError(t, err)
	withoutText := []string{string(coding.HabitFailingExtension), string(coding.FindingUnmarked), string(coding.HabitSaidPassed)}
	for _, fact := range facts.Facts {
		if fact.Proof != "" && !slices.Contains(withoutText, fact.Kind) {
			assert.NotContains(t, string(said), fact.About)
		}
	}
	overview, err := Summarize(ctx, db, nil, &coding.Filter{})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(overview.NotCovered, " "), "The text is hidden")
}
