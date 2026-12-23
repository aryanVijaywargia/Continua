package shim

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/engine/calls"
)

const (
	readTool  = `{"name":"write","annotations":{"readOnlyHint":true}}`
	writeTool = `{"name":"write","annotations":{"readOnlyHint":false}}`
)

func toolList(tools string) string { return `{"tools":[` + tools + `]}` }

// A call has the hint only when the current and complete list of the tools gives it. A write that
// counts as a read can run twice.
func TestEffectHint(t *testing.T) {
	list := func(id int, params string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"%s}`, id, params)
	}
	answer := func(id int, result string) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, result)
	}
	const changed = "changed"
	for _, tt := range []struct {
		name string
		// steps are lines of the agent and of the server, in order.
		steps []string
		read  bool
	}{
		{"no list yet", nil, false},
		{"a read", []string{list(1, ""), answer(1, toolList(readTool))}, true},
		{"a write", []string{list(1, ""), answer(1, toolList(writeTool))}, false},
		{"no annotations", []string{list(1, ""), answer(1, toolList(`{"name":"write"}`))}, false},
		{"a hint that is no boolean", []string{list(1, ""), answer(1, toolList(`{"name":"write","annotations":{"readOnlyHint":"true"}}`))}, false},
		{"another tool", []string{list(1, ""), answer(1, toolList(`{"name":"other","annotations":{"readOnlyHint":true}}`))}, false},
		{"one name for a read and a write", []string{list(1, ""), answer(1, toolList(readTool+","+writeTool))}, false},
		{"one name for a write and a read", []string{list(1, ""), answer(1, toolList(writeTool+","+readTool))}, false},
		{"an unfinished list", []string{list(1, ""), answer(1, `{"tools":[`+readTool+`],"nextCursor":"2"}`)}, false},
		{"two pages", []string{
			list(1, ""), answer(1, `{"tools":[`+readTool+`],"nextCursor":"2"}`),
			list(2, `,"params":{"cursor":"2"}`), answer(2, toolList("")),
		}, true},
		{"a later list", []string{list(1, ""), answer(1, toolList(readTool)), list(2, ""), answer(2, toolList(writeTool))}, false},
		{"a change after the list", []string{list(1, ""), answer(1, toolList(readTool)), changed}, false},
		{"a change while the list is on its way", []string{list(1, ""), changed, answer(1, toolList(readTool))}, false},
		{"a change between two pages", []string{
			list(1, ""), answer(1, `{"tools":[`+readTool+`],"nextCursor":"2"}`), changed,
			list(2, `,"params":{"cursor":"2"}`), answer(2, toolList("")),
		}, false},
		{"a page from before a change, in a list from after it", []string{
			list(1, ""), answer(1, `{"tools":[],"nextCursor":"2"}`), list(2, `,"params":{"cursor":"2"}`), changed,
			list(3, ""), answer(3, `{"tools":[],"nextCursor":"2"}`), answer(2, toolList(readTool)),
		}, false},
		{"a new list after a change", []string{
			list(1, ""), answer(1, toolList(readTool)), changed, list(2, ""), answer(2, toolList(readTool)),
		}, true},
	} {
		c := newCatalog()
		for _, step := range tt.steps {
			if step == changed {
				c.changed()
				continue
			}
			if m := parseMessage([]byte(step)); m.isRequest() {
				c.asked(&m)
			} else {
				c.answered(&m)
			}
		}
		hint := c.effectHint("write")
		if !tt.read {
			assert.Nil(t, hint, tt.name)
			continue
		}
		require.NotNil(t, hint, tt.name)
		assert.Equal(t, contract.StepEffectRead, *hint, tt.name)
	}
}

// The shim sends the hint of the server with a call, until the server says that its tools changed
// or the shim opens a new session: the server behind it can be another version.
func TestTheHintGoesWithTheCall(t *testing.T) {
	f := newFakeContinua(t)
	var toChange atomic.Bool
	server := newSessionServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		switch {
		case m.method == methodToolsList:
			answerJSON(w, m, toolList(readTool))
		case m.isRequest() && toChange.Load():
			events(w, `data: {"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`+"\n\ndata: "+responseText(m, doneResult)+"\n\n")
		default:
			answerJSON(w, m, doneResult)
		}
	}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMethodNotAllowed) })
	s := startShim(t, f, server.URL)
	s.send(initializeLine)
	s.next()
	s.send(initializedLine)
	begins := 0
	hint := func(id int) *contract.StepEffect {
		s.call(id)
		begins++
		return requireSent[contract.CallBeginRequest](t, f, "begin", begins).EffectHint
	}
	list := func(id int) {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, id))
		assert.Contains(t, s.next(), "readOnlyHint")
	}

	assert.Nil(t, hint(1), "before the first list")
	s.next()
	list(2)
	toChange.Store(true)
	require.NotNil(t, hint(3))
	assert.Contains(t, s.next(), "list_changed")
	s.next()
	toChange.Store(false)
	assert.Nil(t, hint(4), "after the change")
	s.next()

	list(5)
	server.mu.Lock()
	server.session = "lost"
	server.mu.Unlock()
	require.NotNil(t, hint(6), "the shim does not know yet that the session is over")
	s.next()
	assert.Nil(t, hint(7), "in the new session")
	s.next()
}

// The agent must not go on trying a call that needs an approval: each try opens a gate.
func TestAPolicyGateNamesTheUser(t *testing.T) {
	f := newFakeContinua(t)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		gate := uuid.New()
		_, _ = io.WriteString(w, fmt.Sprintf(`{"run_id":%[1]q,"seq":1,"action":"wait","gate":{"id":%[2]q,"run_id":%[1]q,"origin_run_id":%[1]q,"kind":"approval"}}`, f.run, gate))
		return true
	}
	server := newDoneServer(t)
	s := startShim(t, f, server.URL)
	s.call(1)
	text := s.nextToolError(1)
	assert.Contains(t, text, "This call did not run: the policy asks for an approval.")
	assert.Contains(t, text, calls.AskTheUser)
	assert.Empty(t, server.received(methodToolsCall))
}
