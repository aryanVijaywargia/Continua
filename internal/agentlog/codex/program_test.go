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
		{"in a function", `const run = async (c) => { await tools.exec_command({cmd:"a"}) }; await run(); await run()`, program{}},
		{"in a short function", `const run = () => tools.exec_command({cmd:"a"}); await run()`, program{}},
		{"in a method", `const o = { async run() { await tools.exec_command({cmd:"a"}) } }; await o.run()`, program{}},
		{"in a function with braces in a template", "const f = async () => { x(`}`+`${a}}`); await tools.exec_command({cmd:\"a\"}) }", program{}},
		{"after a function", `const cut = (s) => s.trim(), n = function (a) { return a }; const r = await tools.exec_command({cmd:"a"}); text(cut(r.output))`, program{tool: "exec_command", line: "a"}},
		{"after a condition", `if (ok) { await tools.exec_command({cmd:"a"}) }`, program{tool: "exec_command", line: "a"}},
		{"before a loop", `const r = await tools.mcp__a__b({}); for (const c of r.content) text(c.text)`, program{tool: "mcp__a__b"}},
		{"a loop that ends with its condition", `do { await tools.exec_command({cmd:"a"}) } while (x)`, program{}},
		{"a tool without its call", `await tools.exec_command({cmd:"a"}); go(tools.exec_command)`, program{}},
		{"a computed session", `await tools.write_stdin({session_id: 4+1})`, program{tool: "write_stdin"}},
		{"a session at the end", `await tools.write_stdin({chars:"", session_id: 12 })`, program{tool: "write_stdin", session: "12"}},
		{"a session of an inner object", `await tools.write_stdin({a:{session_id: 12}})`, program{tool: "write_stdin"}},
		{"another object in it", `await tools.exec_command({cmd:"a", ...more})`, program{tool: "exec_command"}},
		{"a computed name in it", `await tools.exec_command({cmd:"a", [key]:"b"})`, program{tool: "exec_command"}},
		{"a list in it", `await tools.exec_command({cmd:"a", env:[...more]})`, program{tool: "exec_command", line: "a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := parseProgram(tt.source)
			got.proof = proof{} // TestProofOf has it.
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProofOf(t *testing.T) {
	t.Parallel()
	const run = `const r = await tools.exec_command({cmd:"a"}); `
	all, unprinted := proof{Prints: true, Returns: true, Fails: true}, proof{Returns: true, Fails: true}
	tests := []struct {
		name, source string
		want         proof
	}{
		{"printed", run + `text(r)`, all},
		{"printed at once", `text(await tools.exec_command({cmd:"a"}))`, all},
		{"printed as JSON", run + `text(JSON.stringify(r, null, 2))`, all},
		{"printed as JSON at once", `text(JSON.stringify(await tools.exec_command({cmd:"a"})));`, all},
		{"a line for each", "let r;\nr = await tools.exec_command({cmd:`a ${b} )`})\ntext(r) // done", all},
		{"a part is read too", run + "const {output} = r; if (r.exit_code >= 1) x = `${r.output[0]}`; text(r)", all},
		{"only the output", run + `text(r.output)`, unprinted},
		{"only the output at once", `text((await tools.exec_command({cmd:"a"})).output)`, unprinted},
		{"an object of the program", run + `text({wall_time_seconds: 1, exit_code: 0, output: r.output})`, unprinted},
		{"a changed result", run + `r.exit_code = 0; text(r)`, unprinted},
		{"a deleted field", run + `delete r.exit_code; text(r)`, unprinted},
		{"a changed list", run + `r.content.push(1); text(r)`, unprinted},
		{"given to a function", run + `fix(r); text(r)`, unprinted},
		{"another value", run + `r = other; text(r)`, unprinted},
		{"a part of it", `const r = (await tools.exec_command({cmd:"a"})).x; text(r)`, unprinted},
		{"with an operator", `const r = await tools.exec_command({cmd:"a"}) ?? {}; text(r)`, unprinted},
		{"another variable with its name", `let r = {}; { let r = await tools.exec_command({cmd:"a"}); } text(r)`, unprinted},
		{"a longer name", run + `const rr = 1; text(rr)`, unprinted},
		{"another printer", run + `log.text(r)`, unprinted},
		{"changed while it is printed", run + `text(JSON.stringify(r, fix))`, unprinted},
		{"perhaps the output", run + `if (x) text(r); else text(r.output)`, unprinted},
		{"perhaps a made-up result", `try { ` + run + `text(r) } catch (e) { text({wall_time_seconds: 1, exit_code: 0, output: ""}) }`, proof{Fails: true}},
		{"printed, or nothing", `try { ` + run + `text(r) } catch (e) {}`, proof{Prints: true, Fails: true}},
		{"a caught error", `try { await tools.apply_patch("x") } catch (e) { text("failed") }`, proof{Fails: true}},
		{"another caught error", `await tools.apply_patch("x").then(a, b)`, proof{Fails: true}},
		{"nobody waits for it", `tools.apply_patch("x")`, proof{Fails: true}},
		{"perhaps no call", `if (x) await tools.apply_patch("x")`, proof{Fails: true}},
		{"an early end", `if (x) exit(); await tools.apply_patch("x")`, proof{Fails: true}},
		{"a condition after it", `await tools.apply_patch("x"); if (y) text(1)`, unprinted},
		{"an error of the program", run + `if (r.exit_code) throw new Error(r.output)`, proof{Returns: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := parseProgram(tt.source)
			assert.NotEmpty(t, p.tool)
			assert.Equal(t, tt.want, p.proof)
		})
	}
}

func FuzzParseProgram(f *testing.F) {
	f.Add("await tools.exec_command({cmd:`ls ${a}`, x:'\\u0041'}) // x")
	f.Add("tools.a({\"cmd\"")
	f.Add("let r; const f = () => {}; r = await tools.a({...x}); r.b++; text(JSON.stringify(r, null, 2))")
	f.Fuzz(func(_ *testing.T, source string) { parseProgram(source) })
}
