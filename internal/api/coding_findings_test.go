package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingFindings(t *testing.T) {
	router, section := newCodingRouter(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		storeCodingSession(t, section, id)
	}
	searchCoding(t, section)
	findings := getCoding[CodingFindingList](t, router, "/api/coding/findings").Findings
	require.Len(t, findings, 1)
	finding := findings[0]
	assert.Equal(t, UnmarkedFailures, finding.Kind)
	assert.Equal(t, &CodingUnmarkedFailures{Check: "go test", Failed: 3, Unmarked: 3}, finding.UnmarkedFailures)
	assert.Equal(t, "CLAUDE.md", finding.Change.PutIn)
	assert.Equal(t, []CodingDraftKind{CodingDraftKindSkill, CodingDraftKindEval}, finding.Drafts)
	assert.Nil(t, finding.Review)
	target := "/api/coding/findings/" + finding.Id

	detail := getCoding[CodingFindingDetail](t, router, target+"?limit=2")
	assert.Equal(t, 3, detail.CaseTotal)
	require.Len(t, detail.Cases, 2)
	assert.Equal(t, "--- FAIL: TestCart", *detail.Cases[0].Evidence)

	skill := getCoding[CodingDraft](t, router, target+"/drafts/skill")
	assert.Equal(t, "SKILL.md", skill.Files[0].Path)
	eval := getCoding[CodingDraft](t, router, target+"/drafts/eval")
	assert.Equal(t, "Fix the <cart>\n", eval.Files[0].Text)

	put := func(path, body string) CodingFinding {
		t.Helper()
		rec := codingRequestTo(router, http.MethodPut, target+path, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[CodingFinding](t, rec)
	}
	decideAs := func(id, decision string) CodingFinding {
		t.Helper()
		rec := codingRequestTo(router, http.MethodPut, "/api/coding/decisions", `{"ids":["`+id+`"],`+decision+`}`)
		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		return getCoding[CodingFindingDetail](t, router, target).Finding
	}
	id := strings.TrimPrefix(target, "/api/coding/findings/")
	applied := decideAs(id, `"state":"applied","skill":"run-go-test"`)
	assert.Equal(t, "run-go-test", *applied.Decision.Skill)
	assert.NotNil(t, applied.Decision.DecidedAt)
	assert.Equal(t, StillMeasuring, applied.Comparison.Result)
	assert.Equal(t, 3, applied.Comparison.Before.Unmarked)
	assert.Nil(t, decideAs("claim_"+id, `"state":"open"`).Comparison)
	assert.Equal(t, "not ours", *decideAs(id, `"state":"rejected","reason":" not ours "`).Decision.Reason)
	assert.Equal(t, "no", *put("/review", `{"verdict":"wrong","reason":"no"}`).Review.Reason)
	assert.Nil(t, put("/review", `{"verdict":"none"}`).Review)

	const decisions = "/api/coding/decisions"
	for _, tt := range [][2]string{
		{decisions, `{"ids":["a"],"state":"rejected"}`}, {decisions, `{"ids":["a"],"state":"rejected","reason":"  "}`},
		{decisions, `{"ids":["a"],"state":"done"}`}, {decisions, `{"ids":["a"],"state":"applied","skill":"Has Spaces"}`},
		{decisions, `{"ids":["a"],"state":"open","skill":"a"}`},
		{decisions, `{"ids":["a"],"state":"applied","reason":"` + strings.Repeat("a", 501) + `"}`},
		{decisions, `{"state":"open"}`}, {decisions, `{"ids":["a"` + strings.Repeat(`,"a"`, 1000) + `],"state":"open"}`},
		{target + "/review", `{"verdict":"wrong"}`}, {target + "/review", `{}`},
	} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, tt[0], tt[1]).Code, tt[1])
	}
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodPut, decisions, `{"ids":["gone"],"state":"open"}`).Code)
	for _, missing := range []string{"/api/coding/findings/gone", "/api/coding/findings/gone/drafts/skill", target + "/drafts/poem"} {
		assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, missing, "").Code, missing)
	}

	require.Equal(t, http.StatusOK, codingRequestTo(router, http.MethodPut, "/api/coding/settings", `{"hide_text":true}`).Code)
	hidden := getCoding[CodingFindingList](t, router, "/api/coding/findings").Findings[0]
	assert.Equal(t, TextHidden, *hidden.DraftsOff)
	rec := codingRequestTo(router, http.MethodGet, target+"/drafts/skill", "")
	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "coding_text_missing", decodeJSONBody[Error](t, rec).Code)
}
