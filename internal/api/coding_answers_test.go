package api

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/answers"
)

func TestCodingAnswers(t *testing.T) {
	router, section := newCodingRouter(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		storeCodingSession(t, section, id)
	}
	searchCoding(t, section)
	at := codingStart
	overview := getCoding[CodingOverview](t, router, "/api/coding/overview")
	require.NotNil(t, overview.Done.Total.EstimatedCost)
	total := CodingTotals{
		Sessions: 3, WithProblems: 3, ActiveMs: 9000, Tokens: CodingTokens{Output: 21}, EstimatedCost: overview.Done.Total.EstimatedCost,
	}
	assert.InDelta(t, 3*0.00014, total.EstimatedCost.Usd, 1e-9)
	assert.Equal(t, total, overview.Done.Total)
	assert.Equal(t, []CodingAgentPart{{Agent: ClaudeCode, Totals: total}}, overview.Done.ByAgent)
	require.Len(t, overview.Done.ByProject, 1)
	assert.Equal(t, "shop", overview.Done.ByProject[0].Repository.Name)
	require.Len(t, overview.Done.ByModel, 1)
	assert.Equal(t, "claude-opus-5-6", overview.Done.ByModel[0].Model)
	assert.True(t, at.Equal(overview.Done.ByModel[0].FirstSeenAt))
	require.Len(t, overview.Done.ByDay, 1)
	assert.Equal(t, at.Local().Format(time.DateOnly), overview.Done.ByDay[0].Day.String())
	assert.Equal(t, 3, overview.Wrong.Sessions)
	assert.Equal(t, []CodingProblemCount{
		{Kind: CodingFactKindEndedFailing, Sessions: 3, Times: 3}, {Kind: CodingFactKindUnmarkedFailures, Sessions: 3, Times: 3},
	}, overview.Wrong.Kinds)
	assert.Equal(t, total.Tokens, overview.Spent.Tokens)
	require.Len(t, overview.Spent.ByPurpose, 6)
	for _, part := range overview.Spent.ByPurpose {
		require.NotNil(t, part.Spent.Usd)
		if part.Purpose == CodingPurposePartPurposeOutput {
			assert.EqualValues(t, 21, part.Spent.Tokens)
			assert.InDelta(t, total.EstimatedCost.Usd, *part.Spent.Usd, 1e-9)
		} else {
			assert.Zero(t, part.Spent.Tokens, part.Purpose)
		}
	}
	assert.Zero(t, overview.Spent.LongConversations.Tokens)
	assert.Nil(t, overview.Previous)
	assert.Len(t, overview.Weeks, 4)
	assert.Empty(t, overview.NotCovered)
	assert.NotNil(t, overview.ReadUpTo)

	list := getCoding[CodingClaimList](t, router, "/api/coding/claims")
	assert.Equal(t, 1, list.Total)
	assert.Equal(t, 1, *overview.ClaimTotal)
	require.Equal(t, *overview.Claims, list.Claims)
	claim := list.Claims[0]
	assert.Equal(t, CodingClaimKindUnmarkedFailures, claim.Kind)
	assert.Equal(t, "`go test` failed 3 times, and the shell reported no error for 3 of them, in 3 of the 3 sessions that ran it.", claim.Says)
	assert.Equal(t, CodingClaimScopeProject, claim.Scope)
	assert.Equal(t, "CLAUDE.md", *claim.Where)
	require.Len(t, claim.Proof, 3)
	assert.Equal(t, claim.Proof[0].SessionId, claim.Proof[0].Step.SessionId)
	getCoding[CodingFindingDetail](t, router, "/api/coding/findings/"+*claim.FindingId)

	detail := getCoding[CodingClaimDetail](t, router, "/api/coding/claims/"+claim.Id+"?limit=2&offset=2")
	assert.Equal(t, claim, detail.Claim)
	assert.Equal(t, 3, detail.CaseTotal)
	require.Len(t, detail.Cases, 1)
	assert.Equal(t, "go test ./...", *detail.Cases[0].Command)
	assert.Equal(t, "--- FAIL: TestCart", *detail.Cases[0].Evidence)

	assert.Equal(t, list.Claims, getCoding[CodingClaimList](t, router, "/api/coding/claims?grouped=true").Claims, "nothing to group")
	assert.Empty(t, getCoding[CodingClaimList](t, router, "/api/coding/claims?kind=repeated&kind=large_output").Claims)
	from := at.Add(2 * time.Hour) // Less than seven days ago, so the period before it ends seven days ago.
	later := url.Values{"from": {from.Format(time.RFC3339)}}.Encode()
	assert.Empty(t, getCoding[CodingClaimList](t, router, "/api/coding/claims?"+later).Claims)
	empty := getCoding[CodingOverview](t, router, "/api/coding/overview?"+later)
	assert.Zero(t, empty.Done.Total)
	assert.Equal(t, total, CodingTotals{
		Sessions: empty.Previous.Sessions, WithProblems: empty.Previous.WithProblems, ActiveMs: empty.Previous.ActiveMs,
		Tokens: empty.Previous.Tokens, EstimatedCost: empty.Previous.EstimatedCost,
	})
	assert.False(t, empty.Previous.To.After(from))
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, "/api/coding/claims/claim_gone", "").Code)
}

// A page gets the numbers at once, and what the search found before while the search goes on.
func TestCodingAnswers_WaitForNoSearch(t *testing.T) {
	router, section := newCodingRouter(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		storeCodingSession(t, section, id)
	}
	numbers := getCoding[CodingOverview](t, router, "/api/coding/overview?claims=false")
	assert.Nil(t, numbers.Claims)
	assert.Nil(t, numbers.ClaimTotal)
	whole := getCoding[CodingOverview](t, router, "/api/coding/overview?claims=true")
	assert.NotNil(t, whole.Claims)
	assert.Equal(t, numbers.Done, whole.Done)
	assert.Equal(t, numbers.Wrong, whole.Wrong)

	before := getCoding[CodingClaimList](t, router, "/api/coding/claims")
	importCodingSession(t, section, "s4")
	after := getCoding[CodingClaimList](t, router, "/api/coding/claims")
	assert.True(t, after.Outdated)
	assert.Equal(t, before.Claims, after.Claims)
	assert.True(t, getCoding[CodingFindingList](t, router, "/api/coding/findings").Outdated)
	// The link to a finding that an agent just gave the user works before the search is done.
	require.Eventually(t, func() bool { // The importer can write something of its own meanwhile.
		missing := codingRequestTo(router, http.MethodGet, "/api/coding/findings/gone", "")
		return assert.Equal(t, http.StatusNotFound, missing.Code) && !getCoding[CodingClaimList](t, router, "/api/coding/claims").Outdated
	}, 10*time.Second, time.Millisecond)
	assert.Equal(t, 4, getCoding[CodingOverview](t, router, "/api/coding/overview?claims=false").Done.Total.Sessions)
}

func TestCodingClaim_SameChange(t *testing.T) {
	claim := answers.Claim{ID: "a", SameChange: []answers.Claim{
		{ID: "b", FindingID: "f", Extension: &answers.Extension{Kind: agentlog.Skill, Name: "docs:write"}},
	}}
	mapped := codingClaim(&claim)
	require.NotNil(t, mapped.SameChange)
	assert.Nil(t, mapped.Extension)
	other := (*mapped.SameChange)[0]
	assert.Equal(t, []string{"b", "f", "skill", "docs:write"}, []string{other.Id, *other.FindingId, string(other.Extension.Kind), other.Extension.Name})
}
