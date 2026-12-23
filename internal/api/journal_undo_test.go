package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The undo of a run on the wire: the preview, the plan, and what the user says about an item
// (#602). internal/engine/undo tests the plan itself.
func TestTheUndoOfARun(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"github": {"tools": [
		{"match": "merge", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}"}}},
		{"match": "invite", "undo": {"manual": "Remove the person."}}]}}}}`).Code)
	runPath := "/v1/runs/" + postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`).Id.String()
	for i, begin := range []string{
		beginBody("c1", `{"pr":1}`),
		strings.Replace(beginBody("c2", `{"who":"Ada"}`), `"merge"`, `"invite"`, 1),
		strings.Replace(beginBody("c3", `{}`), `"merge"`, `"send"`, 1),
	} {
		seq := string(rune('1' + i))
		postOK[CallBeginResponse](t, f, runPath+"/calls:begin", begin)
		postOK[RunStep](t, f, runPath+"/calls/"+seq+":complete", `{"client_call_id":"c`+seq+`","result":{"content":[]}}`)
	}
	undoPath := runPath + "/undo"
	plan := getOK[UndoPlan](t, f, undoPath)
	assert.Empty(t, plan.Items)
	assert.NotNil(t, plan.Items, "an empty list, not null")
	assert.False(t, plan.DryRun)

	plan = postOK[UndoPlan](t, f, undoPath, `{"from_seq":1,"dry_run":true}`)
	assert.True(t, plan.DryRun)
	require.Len(t, plan.Items, 3)
	assert.Equal(t, UndoItemStateCannotUndo, plan.Items[0].State)
	assert.Equal(t, UndoItemStateManual, plan.Items[1].State)
	assert.Equal(t, "Remove the person.", *plan.Items[1].Instruction)
	assert.False(t, *plan.Items[0].BlocksPlan)
	planned := plan.Items[2]
	assert.Equal(t, UndoItemStatePlanned, planned.State)
	assert.Equal(t, "merge", *planned.Tool)
	assert.Equal(t, "revert", *planned.UndoSpec.Tool)
	assert.Equal(t, "shim-1", *planned.ExecutorId)
	assert.False(t, *planned.ExecutorLive, "the shim registered no hash of its upstream")
	assert.Nil(t, planned.CompensationSeq)
	assert.Equal(t, "continua engine undo --run "+plan.RunId.String(), *plan.CliCommand)
	assert.Equal(t, plan, postOK[UndoPlan](t, f, undoPath, `{"from_seq":1}`), "nobody acknowledged the first item")

	plan = postOK[UndoPlan](t, f, undoPath, `{"seqs":[1,2,3],"acknowledge_cannot_undo":true}`)
	assert.False(t, plan.DryRun)
	assert.Equal(t, UndoItemStateQueued, plan.Items[2].State)
	assert.Equal(t, int64(4), *plan.Items[2].CompensationSeq)
	assert.Equal(t, plan, getOK[UndoPlan](t, f, undoPath))
	compensation := getOK[RunDetail](t, f, runPath).Steps[3]
	assert.Equal(t, StepKindUndo, compensation.Kind)
	assert.Equal(t, StepStatusPending, compensation.Status)
	assert.Equal(t, int64(1), *compensation.CompensatesSeq)
	assert.Equal(t, http.StatusOK, call(f.router, http.MethodGet, runPath+"/digest", "").Code)

	fork := func() *httptest.ResponseRecorder {
		return call(f.router, http.MethodPost, runPath+"/fork", `{"through_seq":1,"undo_after":true}`)
	}
	refused := fork()
	assert.Equal(t, http.StatusConflict, refused.Code)
	assert.Equal(t, "undo_not_ended", decodeJSONBody[Error](t, refused).Code)

	plan = postOK[UndoPlan](t, f, undoPath+"/2:done", `{"outcome":"done","note":"removed`+strings.Repeat("ž", maxUndoNote-7)+`"}`)
	assert.Equal(t, UndoItemStateDone, plan.Items[1].State)
	assert.Contains(t, *plan.Items[1].Note, "removed")
	assert.Equal(t, http.StatusOK, fork().Code, "each step after the first one is settled (#605)")
	plan = postOK[UndoPlan](t, f, undoPath+"/1:done", `{"outcome":"skipped"}`)
	assert.Equal(t, UndoItemStateSkipped, plan.Items[2].State)
	assert.Nil(t, plan.CliCommand)

	otherRun := "/v1/runs/" + uuid.NewString()
	for _, tt := range []struct {
		path, body string
		status     int
		code       string
	}{
		{undoPath, `{}`, http.StatusBadRequest, "invalid_request"},
		{undoPath, `{"from_seq":1,"seqs":[1]}`, http.StatusBadRequest, "invalid_request"},
		{undoPath, `{"seqs":[9]}`, http.StatusBadRequest, "invalid_request"},
		{undoPath, `{"seqs":[1` + strings.Repeat(",1", maxUndoSeqs) + `]}`, http.StatusBadRequest, "invalid_request"},
		{otherRun + "/undo", `{"from_seq":1}`, http.StatusNotFound, "not_found"},
		{undoPath + "/1:done", `{"outcome":"done"}`, http.StatusConflict, "undo_item_conflict"},
		{undoPath + "/4:done", `{"outcome":"done"}`, http.StatusConflict, "undo_item_conflict"},
		{undoPath + "/9:done", `{"outcome":"done"}`, http.StatusNotFound, "not_found"},
		{undoPath + "/1:done", `{"outcome":"later"}`, http.StatusBadRequest, "invalid_request"},
		{undoPath + "/1:done", `{"outcome":"done","note":"` + strings.Repeat("ž", maxUndoNote+1) + `"}`, http.StatusBadRequest, "invalid_request"},
	} {
		rec := call(f.router, http.MethodPost, tt.path, tt.body)
		assert.Equal(t, tt.status, rec.Code, "%s %.80s", tt.path, tt.body)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, "%s %.80s", tt.path, tt.body)
	}
	assert.Equal(t, http.StatusNotFound, call(f.router, http.MethodGet, otherRun+"/undo", "").Code)
}

// An attached shim asks for the compensation of a call that it ran, and completes it (#603).
func TestPollForACompensation(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"github": {"tools": [
		{"match": "merge", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}"}}}]}}}}`).Code)
	hash := strings.Repeat("ab", 32)
	postOK[Executor](t, f, "/v1/executors", `{"executor_id":"shim-1","kind":"shim","cwd":"/work","pid_chain":[],"server":"github","upstream_sha256":"`+hash+`"}`)
	const poll = `{"executor_id":"shim-1","servers":["github"],"wait_ms":0}`
	assert.Equal(t, http.StatusNoContent, call(f.router, http.MethodPost, "/v1/executors/poll", poll).Code)

	run := postOK[Run](t, f, "/v1/runs?project_id="+f.namedProject(t, "it's mine"), `{"origin":"gateway","name":"agent"}`)
	in := "?project_id=" + run.ProjectId.String()
	runPath := "/v1/runs/" + run.Id.String()
	postOK[CallBeginResponse](t, f, runPath+"/calls:begin"+in, beginBody("c1", `{"pr":9007199254740993}`))
	postOK[RunStep](t, f, runPath+"/calls/1:complete"+in, `{"client_call_id":"c1","result":{"content":[]}}`)
	postOK[Executor](t, f, "/v1/executors", `{"executor_id":"shim-2","kind":"shim","cwd":"/other","pid_chain":[],"server":"github","upstream_sha256":"`+hash+`"}`)
	plan := postOK[UndoPlan](t, f, runPath+"/undo"+in, `{"from_seq":1}`)
	assert.True(t, *plan.Items[0].ExecutorLive)
	assert.Equal(t, "shim-1", *plan.Items[0].UpstreamExecutorId)
	assert.Nil(t, plan.CliCommand)

	rec := call(f.router, http.MethodPost, "/v1/executors/poll", poll)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"args":{"pr":9007199254740993}`)
	work := decodeJSONBody[ExecutorWork](t, rec)
	assert.Equal(t, ExecutorWork{
		RunId: run.Id, ProjectId: run.ProjectId, Seq: 2, ClientCallId: work.ClientCallId, Server: "github", Tool: "revert",
		Args: work.Args, IdempotencyKey: "undo:" + run.Id.String() + ":1", Attempt: 1,
	}, work)
	step := postOK[RunStep](t, f, runPath+"/calls/2:complete?project_id="+work.ProjectId.String(),
		`{"client_call_id":"`+work.ClientCallId+`","result":{"content":[]}}`)
	assert.Equal(t, StepStatusCompleted, step.Status)
	assert.Equal(t, UndoItemStateDone, getOK[UndoPlan](t, f, runPath+"/undo"+in).Items[0].State)

	for _, tt := range []struct {
		body   string
		status int
		code   string
	}{
		{`{"executor_id":"shim-1","servers":[]}`, http.StatusBadRequest, "invalid_request"},
		{`{"servers":["github"]}`, http.StatusBadRequest, "invalid_request"},
		{`{"executor_id":"shim-1","servers":["github"],"wait_ms":55001}`, http.StatusBadRequest, "invalid_request"},
		{`{"executor_id":"shim-1","servers":["github"],"wait_ms":-1}`, http.StatusBadRequest, "invalid_request"},
		{`{"executor_id":"shim-2","servers":["github"],"wait_ms":0}`, http.StatusConflict, "executor_not_attached"},
		{`{"executor_id":"shim-9","servers":["github"],"wait_ms":0}`, http.StatusNotFound, "not_found"},
	} {
		rec := call(f.router, http.MethodPost, "/v1/executors/poll", tt.body)
		assert.Equal(t, tt.status, rec.Code, tt.body)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.body)
	}
}

func (f *callsFixture) namedProject(t *testing.T, name string) string {
	t.Helper()
	project, err := f.server.store.GetOrCreateProjectByName(t.Context(), name)
	require.NoError(t, err)
	return project.ID.String()
}

func TestTheCommandOfAnUndo(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	want := "continua engine undo --run " + id.String()
	assert.Equal(t, want, undoCommand("default", id))
	assert.Equal(t, want+" --project=my-app_1.0", undoCommand("my-app_1.0", id))
	assert.Equal(t, want+` --project='it'\''s $mine'`, undoCommand("it's $mine", id))
	assert.Equal(t, want+" --project=-x", undoCommand("-x", id))
}
