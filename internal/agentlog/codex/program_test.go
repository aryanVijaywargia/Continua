package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseProgram(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, source string
		want         program
	}{
		{"a command", `const r = await tools.exec_command({cmd:"go test ./...", yield_time_ms:1000}); text(r.output)`, program{tool: "exec_command", line: "go test ./..."}},
		{"another order and quotes", "// a note: tools.apply_patch(\ntext(await tools.exec_command({ 'workdir': '/a', \"cmd\": 'ls \\'x\\'' }))", program{tool: "exec_command", line: "ls 'x'"}},
		{"a template", "await tools.exec_command({cmd:`ls\n-la`})", program{tool: "exec_command", line: "ls\n-la"}},
		{"a computed command", "await tools.exec_command({cmd:`ls ${dir}`})", program{tool: "exec_command"}},
		{"a joined command", `await tools.exec_command({cmd:"ls " + dir})`, program{tool: "exec_command"}},
		{"a command in a variable", `const cmd = "ls"; await tools.exec_command({cmd})`, program{tool: "exec_command"}},
		{"cmd of an inner object", `await tools.exec_command({env:{cmd:"no"}, cmd:"yes"})`, program{tool: "exec_command", line: "yes"}},
		{"two calls", `await tools.exec_command({cmd:"a"}); await tools.exec_command({cmd:"b"})`, program{}},
		{"a loop", `for (const f of files) await tools.exec_command({cmd:"a"})`, program{}},
		{"a map", `await Promise.all(files.map(f => tools.exec_command({cmd:"a"})))`, program{}},
		{"a hidden tool", `await tools[name]({cmd:"a"}); await tools.exec_command({cmd:"a"})`, program{}},
		{"another name of the tools", `const t = tools; await tools.exec_command({cmd:"a"}); t.wait()`, program{}},
		{"a call in a text", `text("tools.exec_command({cmd:1})")`, program{}},
		{"no call", `text(1)`, program{}},
		{"an MCP server", `await tools.mcp__tracker.get_issue({query:"open"})`, program{tool: "mcp__tracker__get_issue", title: "open"}},
		{"a patch", `await tools.apply_patch("*** Begin Patch\n*** Update File: a.go\n*** End Patch")`, program{tool: "apply_patch", title: "a.go"}},
		{"a subagent", `await tools.collaboration.spawn_agent({task_name:"look", message:"x"})`, program{tool: "spawn_agent", title: "look"}},
		{"a running command", `await tools.write_stdin({session_id: 12, chars:""})`, program{tool: "write_stdin", session: "12"}},
		{"a text that does not end", `await tools.exec_command({cmd:"ls`, program{tool: "exec_command"}},
		{"a quote in a pattern", `text(a.split(/["/]/)[0]); await tools.exec_command({cmd:"a"}); text(b.replace(/'/g, "")); await tools.exec_command({cmd:"b"})`, program{}},
		{"a division", `const n = size / 2; await tools.exec_command({cmd:"a / b"}); text(n / 2)`, program{tool: "exec_command", line: "a / b"}},
		{"long characters", `await tools.exec_command({cmd:"echo \ud83d\ude00 \u{1F600} \u00e9"})`, program{tool: "exec_command", line: "echo 😀 😀 é"}},
		{"half a character", `await tools.exec_command({cmd:"echo \ud83d"})`, program{tool: "exec_command"}},
		{"nothing", "", program{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, parseProgram(tt.source))
		})
	}
}

func FuzzParseProgram(f *testing.F) {
	f.Add("await tools.exec_command({cmd:`ls ${a}`, x:'\\u0041'}) // x")
	f.Add("tools.a({\"cmd\"")
	f.Fuzz(func(_ *testing.T, source string) { parseProgram(source) })
}
