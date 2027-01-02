package shim

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

const editsNote = `{"type":"text","text":"Continua: a person edited the arguments of this call before it ran."}`

// The agent hears first that a person edited the arguments, also when the call fails. The journal
// gets what the server answered.
func TestAnEditedCallSaysSo(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ response, want string }{
		"a result": {
			`"result":{"content":[{"type":"text","text":"done"}],"structuredContent":{"id":12345678901234567890}}`,
			`"result":{"content":[` + editsNote + `,{"type":"text","text":"done"}],"structuredContent":{"id":12345678901234567890}}`,
		},
		"an error of the tool": {
			`"result":{"content":[{"type":"text","text":"no"}],"isError":true}`,
			`"result":{"content":[` + editsNote + `,{"type":"text","text":"no"}],"isError":true}`,
		},
		"a JSON-RPC error": {
			`"error":{"code":-32602,"message":"no pr","data":{"n":1}}`,
			`"error":{"code":-32602,"message":"Continua: a person edited the arguments of this call before it ran. no pr","data":{"n":1}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,%s}`, m.id, tt.response)
			}, nil)
			f.gated(contract.GateKindApproval, time.Minute, func(_ int, w http.ResponseWriter) {
				_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"execute","effective_args":{"n":2},"args_edited":true}`, f.run)
			})
			s := startShim(t, f, server.URL)
			s.call(1)
			line := s.next()
			assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,`+tt.want+`}`, line)
			assert.Equal(t, strings.Contains(tt.want, "12345678901234567890"), strings.Contains(line, "12345678901234567890"))
			sent := server.received(methodToolsCall)
			require.Len(t, sent, 1)
			assert.Contains(t, string(sent[0].line), `"arguments":{"n":2}`)
			s.end()
			assert.NotContains(t, string(f.sent("complete")[0].body), "a person edited")
		})
	}
}

// An idempotent call that broke off runs again at once, with the edits of its approval.
func TestACallRunsAgainWithItsEdits(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op == "begin" {
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"execute","effective_args":{"n":2},"args_edited":true}`, f.run)
		}
		return op == "begin"
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":{"content":[`+editsNote+`,{"type":"text","text":"done"}]}}`, s.next())
	sent := server.received(methodToolsCall)
	require.Len(t, sent, 1)
	assert.Contains(t, string(sent[0].line), `"arguments":{"n":2}`)
}

// A recorded outcome of an edited call says so too, and that it is recorded.
func TestARecordedEditedCallSaysSo(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ answer, want string }{
		"a result": {
			`"action":"replay","reason":"It is recorded.","result":` + doneResult,
			`{"content":[` + editsNote + `,{"type":"text","text":"done"},{"type":"text","text":"Continua: It is recorded."}]}`,
		},
		"a result that was too large to keep": {
			`"action":"replay","truncated":true`,
			`{"content":[{"type":"text","text":"Continua: a person edited the arguments of this call before it ran.\nThis call ran before, ` +
				`in this run or in the run that it replays, and does not run again. Its result was over 8 MiB, so Continua kept only the start of it."}],"isError":true}`,
		},
		"an error": {
			`"action":"deny","recorded":true,"reason":"It failed."`,
			`{"content":[{"type":"text","text":"Continua: a person edited the arguments of this call before it ran.\nIt failed. Do not call the tool again. Ask the user what to do."}],"isError":true}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.answer = func(op string, _ int, w http.ResponseWriter) bool {
				if op == "begin" {
					_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"args_edited":true,%s}`, f.run, tt.answer)
				}
				return op == "begin"
			}
			s := startShim(t, f, server.URL)
			s.call(1)
			assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":`+tt.want+`}`, s.next())
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}
