package api

import (
	"net/http"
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

	plan = postOK[UndoPlan](t, f, undoPath+"/2:done", `{"outcome":"done","note":"removed`+strings.Repeat("ž", maxUndoNote-7)+`"}`)
	assert.Equal(t, UndoItemStateDone, plan.Items[1].State)
	assert.Contains(t, *plan.Items[1].Note, "removed")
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
