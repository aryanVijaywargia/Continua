package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A plan that reaches its usage limit stops the eval: the question is no wrong answer, and the
// report is no result.
func TestAPlanWithoutRoomStopsTheEval(t *testing.T) {
	t.Parallel()
	runs := 0
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/ai/threads", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"id":"t1"}`) })
	mux.HandleFunc("POST /api/ai/threads/t1/runs", func(w http.ResponseWriter, _ *http.Request) {
		runs++
		if runs == 1 {
			fmt.Fprint(w, `data: {"type":"run.finished","status":"done"}`+"\n\n")
			return
		}
		fmt.Fprint(w, `data: {"type":"run.finished","status":"budget","reason":"plan_limit"}`+"\n\n")
	})
	mux.HandleFunc("GET /limit", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"code":"plan_limit","message":"No room."}`)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	questions, err := loadQuestions(questionsJSON)
	require.NoError(t, err)
	d := demoFromFiles(t)
	c := &continua{baseURL: server.URL}
	require.ErrorIs(t, c.call(t.Context(), http.MethodGet, "/limit", nil, &struct{}{}), errPlanLimit)

	rep := report{Label: "hosted", Require: "all"}
	err = rep.askAll(t.Context(), &serverClient{c: c, demo: d, mode: "fast"}, questions, d, time.Minute)
	require.ErrorIs(t, err, errPlanLimit)
	assert.Equal(t, 2, runs)
	assert.Len(t, rep.Results, 1)
	rep.Stopped = "the plan is used up"
	rep.summarize()
	assert.False(t, rep.Pass)
	assert.Contains(t, rep.Verdict, "NOT DONE: the plan is used up")
	assert.NotContains(t, rep.Verdict, "FAIL")
}

// The eval's server uses the sign-in in the CONTINUA_HOME of the user, and only for chatgpt.
func TestPlanHome(t *testing.T) {
	t.Setenv("CONTINUA_AI_CHATGPT_HOME", "")
	t.Setenv("CONTINUA_HOME", "")
	t.Setenv("CONTINUA_AI_PROVIDER", "anthropic")
	env, err := planHome()
	require.NoError(t, err)
	assert.Empty(t, env)
	t.Setenv("CONTINUA_AI_PROVIDER", "chatgpt")
	user, err := os.UserHomeDir()
	require.NoError(t, err)
	env, err = planHome()
	require.NoError(t, err)
	assert.Equal(t, []string{"CONTINUA_AI_CHATGPT_HOME=" + filepath.Join(user, ".continua")}, env)
	home := t.TempDir()
	t.Setenv("CONTINUA_HOME", home)
	env, err = planHome()
	require.NoError(t, err)
	assert.Equal(t, []string{"CONTINUA_AI_CHATGPT_HOME=" + home}, env)
}
