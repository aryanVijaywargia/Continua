package codex

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/agentlog/build"
)

// The first three forms are those of real programs, with made-up names.
func TestCommandsOf(t *testing.T) {
	t.Parallel()
	const list = "const files = ['/s/skills/a/SKILL.md', \"/s/skills/b/SKILL.md\"];\n"
	const run = "{ const r = await tools.exec_command({cmd: `sed -n '1,360p' ${JSON.stringify(f)}`, workdir: '/w'}); text(r.output) }"
	for name, test := range map[string]struct {
		source string
		want   []string
	}{
		"a loop":                      {list + "for (const f of files) " + run, []string{"a", "b"}},
		"a list in the loop":          {"for (const path of ['/s/skills/a/SKILL.md', '/s/skills/b/SKILL.md']) { text(await tools.exec_command({cmd: `cat '${path}'`})) }", []string{"a", "b"}},
		"all at once":                 {list + "const out = await Promise.all(files.map(f => tools.exec_command({cmd:`sed -n '1,360p' ${JSON.stringify(f)}`})));\nout.forEach(r => text(r.output))", []string{"a", "b"}},
		"a map with a block":          {list + "await Promise.all(files.map(async (f, i) => { const r = await tools.exec_command({cmd:`cat ${f}`}); text(r.output) }))", []string{"a", "b"}},
		"one path":                    {"const path = '/s/skills/a/SKILL.md'\nconst r = await tools.exec_command({cmd: `cat \"${path}\"`})\ntext(r)", []string{"a"}},
		"a joined text":               {"const path = '/s/skills/a/SKILL.md'; text(await tools.exec_command({cmd: 'cat ' + path}))", []string{"a"}},
		"names of folders":            {"const root = '/s/skills'; for (const n of ['a', 'b']) { const p = `${root}/${n}/SKILL.md`; text(await tools.exec_command({cmd: `cat ${p}`})) }", []string{"a", "b"}},
		"a command in a variable":     {list + "for (const f of files) { const cmd = `cat ${f}`; text(await tools.exec_command({cmd})) }", []string{"a", "b"}},
		"pairs":                       {"for (const [name, path] of [['x', '/s/skills/a/SKILL.md'], ['y', '/s/skills/b/SKILL.md']]) text(await tools.exec_command({cmd: `cat ${path}`}))", []string{"a", "b"}},
		"objects":                     {"const all = [{name: 'x', path: '/s/skills/a/SKILL.md'}]; for (const s of all) text(await tools.exec_command({cmd: `cat ${s.path}`}))", []string{"a"}},
		"objects taken apart":         {"const all = [{name: 'x', path: '/s/skills/a/SKILL.md'}]; for (const {path: p} of all) text(await tools.exec_command({cmd: `cat ${p}`}))", []string{"a"}},
		"a function":                  {"const read = async (p) => { const r = await tools.exec_command({cmd: `cat ${p}`}); return r.output };\ntext(await read('/s/skills/a/SKILL.md'));\ntext(await read('/s/skills/b/SKILL.md'))", []string{"a", "b"}},
		"a function for a list":       {list + "const read = p => tools.exec_command({cmd: `cat ${p}`});\nconst all = await Promise.all(files.map(read));\ntext(all)", []string{"a", "b"}},
		"all in one command":          {list + "text(await tools.exec_command({cmd: `cat ${files.join(' ')}`}))", []string{"a", "b"}},
		"all in one, quoted":          {list + "text(await tools.exec_command({cmd: 'cat ' + files.map(f => JSON.stringify(f)).join(' ')}))", []string{"a", "b"}},
		"two calls":                   {"const a = await tools.exec_command({cmd: 'cat /s/skills/a/SKILL.md'}); const b = await tools.exec_command({cmd: 'cat SKILL.md', workdir: '/s/skills/b'}); text(a); text(b)", []string{"a", "b"}},
		"another part is not known":   {list + "for (const f of files) text(await tools.exec_command({cmd: `sed -n '1,${max}p' '${f}'`}))", []string{"a", "b"}},
		"two loops with one name":     {list + "for (const f of files) { text(f) }\nfor (const f of ['/s/skills/c/SKILL.md']) { text(await tools.exec_command({cmd: `cat ${f}`})) }", []string{"c"}},
		"only their size":             {list + "for (const f of files) text(await tools.exec_command({cmd: `wc -l ${JSON.stringify(f)}`}))", nil},
		"only the names":              {list + "for (const f of files) text(await tools.exec_command({cmd: `ls ${f}`}))", nil},
		"only in a text":              {list + "text(files.join(' ')); text(await tools.exec_command({cmd: 'cat README.md'}))", nil},
		"another list":                {list + "const docs = ['a.md']; for (const f of docs) text(await tools.exec_command({cmd: `cat ${f}`}))", nil},
		"a changed file":              {list + "for (const f of files) text(await tools.exec_command({cmd: `sed -i s/a/b/ ${f}`}))", nil},
		"an unknown name":             {"for (const n of names) text(await tools.exec_command({cmd: `cat /s/skills/${n}/SKILL.md`}))", nil},
		"a name that is not known":    {"const n = pick(); text(await tools.exec_command({cmd: `cat /s/skills/${n}/SKILL.md`}))", nil},
		"a variable that changes":     {"let p = '/s/skills/a/SKILL.md'; p = other; text(await tools.exec_command({cmd: `cat ${p}`}))", nil},
		"a comment":                   {"// tools.exec_command({cmd: 'cat /s/skills/a/SKILL.md'})\ntext(1)", nil},
		"a function that nobody uses": {"const read = async (p) => tools.exec_command({cmd: `cat ${p}`}); text('/s/skills/a/SKILL.md')", nil},
	} {
		var skills []string
		for _, command := range commandsOf(test.source) {
			for _, file := range build.SkillFiles(command.line, command.folder) {
				if skill := build.SkillOf(file); skill != "" {
					skills = append(skills, skill)
				}
			}
		}
		assert.Equal(t, test.want, skills, name)
	}
}

func TestCommandsOf_StopsInALargeProgram(t *testing.T) {
	t.Parallel()
	doubled := ""
	for i := range 9 {
		doubled += fmt.Sprintf("const v%d = [%s].map(a => a%s).join('');", i+1, strings.Repeat(fmt.Sprintf("v%d,", i), 60), strings.Repeat("+a", 60))
	}
	for _, source := range []string{
		"const a = ['SKILL.md'" + strings.Repeat(", 'x'", 9000) + "]; for (const f of a) for (const g of a) for (const h of a) tools.exec_command({cmd: `cat ${f}${g}${h}`})",
		"const a = b, b = a; // SKILL.md\ntools.exec_command({cmd: a})",
		"const f = p => f(p) + tools.exec_command({cmd: p}); f('SKILL.md')",
		"/* SKILL.md */" + strings.Repeat("for (const a of [1,2,3,4]) {", 1500) + "tools.exec_command({cmd: a})",
		"/* SKILL.md */ tools.exec_command({cmd: " + strings.Repeat("`${", 9000) + "a",
		"/* SKILL.md */" + strings.Repeat("const x = p => p;\n", 3500) + "tools.exec_command({cmd: x})",
		"/* SKILL.md */ const v0 = '" + strings.Repeat("x", 1000) + "';" + doubled + "tools.exec_command({cmd: v9})",
		"/* SKILL.md */ tools.exec_command({cmd: ['" + strings.Repeat("x", 1000) + "']" + strings.Repeat(".map(a => a"+strings.Repeat("+a", 60)+")", 10) + ".join('')})",
		"/* SKILL.md */" + strings.Repeat("const f = p => { tools.exec_command({cmd: p}); f(f(p)) };", 900),
	} {
		start := time.Now()
		assert.LessOrEqual(t, len(commandsOf(source)), maxCommands)
		assert.Less(t, time.Since(start), 2*time.Second, source[:60])
	}
}

func FuzzCommandsOf(f *testing.F) {
	f.Add("const a = ['/s/skills/a/SKILL.md']; for (const f of a) text(await tools.exec_command({cmd: `cat ${JSON.stringify(f)}`}))")
	f.Add("const r = p => tools.exec_command({cmd: 'cat ' + p.x[0]}); [{x:['SKILL.md']}].map(r)")
	f.Add("const {a, b: c} = {...x, a: `${`${1}`}`}; tools.exec_command({cmd: [a].map(q).join('SKILL.md')})")
	f.Fuzz(func(_ *testing.T, source string) { commandsOf(source) })
}
