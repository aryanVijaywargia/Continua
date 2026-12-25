package api

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/changetest"
	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/coding/verdict"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestCodingChangeTest(t *testing.T) {
	w := madeup.New(t, madeup.Home(t, "../coding/skilltest/testdata"), 4, nil)
	w.Close(t)
	t.Setenv("HOME", w.Home)
	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, nil)
	server.coding = coding.NewService(filepath.Join(w.Data, "coding.db"))
	server.coding.Start(t.Context())
	server.coding.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(w.Home, ".claude"), ClaudeState: filepath.Join(w.Home, ".claude.json")})
	t.Cleanup(func() { assert.NoError(t, server.coding.Close()) })
	router := newProjectRouter(server, platformStore)

	const cleanUp = "/api/coding/clean-up"
	target := "/api/coding/changes/" + w.Change.ID() + "/test"
	assert.Equal(t, http.StatusNotFound, codingRequestTo(router, http.MethodGet, "/api/coding/changes/change_99/test", "").Code)

	test := getCoding[CodingChangeTest](t, router, target)
	require.Nil(t, test.WhyNot)
	require.Len(t, test.Requests, 4)
	assert.Equal(t, "s3", *test.Requests[0].SessionId, "the newest first")
	assert.True(t, test.ShowsProblem)
	assert.Nil(t, test.Unseen)
	assert.Nil(t, test.Result)
	assert.Equal(t, []any{"continua changes test " + w.Change.ID(), 8, 24}, []any{*test.Command, *test.UsualRuns, *test.MostRuns})
	item := getCoding[CodingCleanUp](t, router, cleanUp).Done[0]
	assert.Nil(t, item.Test)
	assert.Nil(t, item.NoTest)

	report, err := json.Marshal(changetest.Report{
		Line: madeup.Line, Model: "claude-opus-5-6", Runs: 8, Verdict: &verdict.ChangeVerdict{Problem: verdict.Gone, Seen: 4, Without: 4, Kept: 4},
		Requests: []changetest.RequestResult{{Session: "s3", Without: changetest.Went{Word: changetest.Unclear}, With: changetest.Went{Word: changetest.Right}}, {}, {}, {}},
	})
	require.NoError(t, err)
	folder := filepath.Join(w.Data, changetest.FolderName, w.Change.ID(), "1")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "result.json"), report, 0o600))
	test = getCoding[CodingChangeTest](t, router, target)
	assert.Equal(t, "continua changes test "+w.Change.ID()+" --again", *test.Command)
	require.NotNil(t, test.Result)
	assert.Equal(t, CodingChangeTestAnswerToneGood, test.Result.Answer.Tone)
	assert.Len(t, test.Result.Says, 2)
	assert.Equal(t, []any{"s3", CodingChangeTestWordUnclear, CodingChangeTestWordRight}, []any{*test.Result.Requests[0].SessionId, test.Result.Requests[0].Without, test.Result.Requests[0].With})
	done := getCoding[CodingCleanUp](t, router, cleanUp).Done
	require.Len(t, done, 1)
	assert.Equal(t, &test.Result.Answer, done[0].Test)

	change := func(action, id string) CodingSetupResult {
		rec := codingRequestTo(router, http.MethodPut, cleanUp, `{"action":"`+action+`","ids":["`+id+`"]}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		result := decodeJSONBody[CodingSetupResults](t, rec).Results[0]
		require.True(t, result.Done, result.Problem)
		return result
	}
	change("bring_back", w.Change.ID())
	test = getCoding[CodingChangeTest](t, router, target)
	assert.Equal(t, "You took it back.", *test.WhyNot)
	assert.Nil(t, test.Command)
	assert.Empty(t, test.Requests)
	claims := getCoding[CodingClaimList](t, router, "/api/coding/claims").Claims
	open := slices.IndexFunc(claims, func(claim CodingClaim) bool { return claim.CanAdd })
	require.GreaterOrEqual(t, open, 0)
	require.NotNil(t, claims[open].File)
	path := *claims[open].Repository.Path + "/CLAUDE.md"
	assert.Equal(t, path, *claims[open].File, "with the home folder as ~")
	assert.Nil(t, claims[open].Checkout, "the main branch is open")
	project := filepath.Join(w.Home, strings.TrimPrefix(*claims[open].Repository.Path, "~"))
	out, err := exec.Command("git", "-C", project, "checkout", "-q", "-b", "fix/tides").CombinedOutput() //nolint:gosec // G204: a test.
	require.NoError(t, err, string(out))
	rules, err := os.ReadFile(filepath.Join(project, "CLAUDE.md"))
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(project, "CLAUDE.md")))
	claim := getCoding[CodingClaimDetail](t, router, "/api/coding/claims/"+claims[open].Id).Claim
	assert.Equal(t, &CodingCheckout{Branch: present("fix/tides")}, claim.Checkout)
	assert.True(t, *claim.FileIsNew)
	require.NoError(t, os.WriteFile(filepath.Join(project, "CLAUDE.md"), rules, 0o600))
	added := change("add_advice", w.Change.Subject)
	assert.Contains(t, getCoding[CodingCleanUp](t, router, cleanUp).Done[0].Says, "`"+path+"`")
	assert.Nil(t, getCoding[CodingChangeTest](t, router, "/api/coding/changes/"+*added.Change+"/test").Result, "its own test is another one")
}

// TestCodingChangeTest_Commits has too few requests, so small commits fill up the test, and it can't promise to show the problem.
func TestCodingChangeTest_Commits(t *testing.T) {
	w := madeup.New(t, madeup.Home(t, "../coding/skilltest/testdata"), 2, nil)
	for _, message := range []string{"Add a discount to the cart", "Round the price of the cart\n\nTo two digits."} {
		w.Write(t, "more.go", "package cart\n\n"+strings.Repeat("// "+message[:9]+"\n", 3))
		w.Commit(t, 0, message)
	}
	w.Close(t)
	t.Setenv("HOME", w.Home)
	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, nil)
	server.coding = coding.NewService(filepath.Join(w.Data, "coding.db"))
	server.coding.Start(t.Context())
	server.coding.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(w.Home, ".claude"), ClaudeState: filepath.Join(w.Home, ".claude.json")})
	t.Cleanup(func() { assert.NoError(t, server.coding.Close()) })
	router := newProjectRouter(server, platformStore)

	test := getCoding[CodingChangeTest](t, router, "/api/coding/changes/"+w.Change.ID()+"/test")
	require.Len(t, test.Requests, 4)
	assert.Equal(t, "s1", *test.Requests[0].SessionId)
	assert.Nil(t, test.Requests[0].Commit)
	commit := test.Requests[2]
	assert.Nil(t, commit.SessionId)
	assert.Regexp(t, "^[0-9a-f]{8}$", *commit.Commit)
	assert.Equal(t, "Round the price of the cart ...", *commit.Title)
	assert.False(t, test.ShowsProblem)
	assert.Contains(t, *test.Unseen, "Too few earlier sessions tell how often the problem comes up")

	// What the command would refuse is no offer of the page.
	w.Write(t, ".claude/settings.json", `{"permissions": {"additionalDirectories": ["/"]}}`)
	test = getCoding[CodingChangeTest](t, router, "/api/coding/changes/"+w.Change.ID()+"/test")
	assert.Nil(t, test.Command)
	assert.Contains(t, *test.WhyNot, "The test can't be locked in: permissions.additionalDirectories in ~/shop/.claude/settings.json")
	assert.Equal(t, test.WhyNot, getCoding[CodingCleanUp](t, router, "/api/coding/clean-up").Done[0].NoTest)
	require.NoError(t, os.RemoveAll(filepath.Join(w.Project, ".claude")))

	change := func(action, id string) CodingSetupResult {
		rec := codingRequestTo(router, http.MethodPut, "/api/coding/clean-up", `{"action":"`+action+`","ids":["`+id+`"]}`)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		return decodeJSONBody[CodingSetupResults](t, rec).Results[0]
	}
	change("bring_back", w.Change.ID())
	added := change("add_advice", w.Change.Subject)
	require.True(t, added.Done, added.Problem)
}
