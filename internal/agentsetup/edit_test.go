package agentsetup

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fileWith(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(text), 0o640))
	return path
}

func textOf(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

// kept is an edit as the database gives it back.
func kept(t *testing.T, e *Edit) *Edit {
	t.Helper()
	data, err := json.Marshal(e)
	require.NoError(t, err)
	var back Edit
	require.NoError(t, json.Unmarshal(data, &back))
	return &back
}

func TestEdit(t *testing.T) {
	off := Edit{Form: SetMember, Path: []string{"skillOverrides", "pdf"}, Value: "off"}
	deny := Edit{Form: AddElement, Path: []string{"deniedMcpServers"}, Value: map[string]any{"serverName": "old \"one\""}}
	stop := Edit{Form: StopServer, Value: "tracker"}
	for name, tt := range map[string]struct {
		edit         Edit
		before, want string
	}{
		"a new key":                 {off, "{\n    \"model\": \"opus\"\n}\n", "{\n    \"model\": \"opus\",\n    \"skillOverrides\": {\n        \"pdf\": \"off\"\n    }\n}\n"},
		"a key beside others":       {off, "{\n\t\"skillOverrides\": {\n\t\t\"a\": \"on\"\n\t},\n\t\"z\": 1\n}", "{\n\t\"skillOverrides\": {\n\t\t\"a\": \"on\",\n\t\t\"pdf\": \"off\"\n\t},\n\t\"z\": 1\n}"},
		"another value":             {off, `{"skillOverrides": {"pdf": "name-only"}}`, `{"skillOverrides": {"pdf": "off"}}`},
		"an empty object":           {off, "{}", "{\n  \"skillOverrides\": {\n    \"pdf\": \"off\"\n  }\n}"},
		"one line":                  {off, `{"a": [1, "}"], "skillOverrides": {"b": "off"}}`, `{"a": [1, "}"], "skillOverrides": {"b": "off", "pdf": "off"}}`},
		"a new list":                {deny, "{\n  \"a\": \"<b>\"\n}\n", "{\n  \"a\": \"<b>\",\n  \"deniedMcpServers\": [\n    {\n      \"serverName\": \"old \\\"one\\\"\"\n    }\n  ]\n}\n"},
		"a list with an element":    {deny, `{"deniedMcpServers": [{"serverName": "x"}]}`, "{\"deniedMcpServers\": [{\"serverName\": \"x\"}, {\n  \"serverName\": \"old \\\"one\\\"\"\n}]}"},
		"a server":                  {stop, "# mine\n[mcp_servers.tracker] # work\ncommand = \"npx\"\n\n[mcp_servers.other]\nenabled = true\n", "# mine\n[mcp_servers.tracker] # work\nenabled = false\ncommand = \"npx\"\n\n[mcp_servers.other]\nenabled = true\n"},
		"a server that says it":     {stop, "[mcp_servers.\"tracker\"]\ncommand = \"npx\"\nenabled = true # yes\n[mcp_servers.tracker.env]\nA = \"b\"\n", "[mcp_servers.\"tracker\"]\ncommand = \"npx\"\nenabled = false # yes\n[mcp_servers.tracker.env]\nA = \"b\"\n"},
		"a server at the end":       {stop, "[mcp_servers.tracker.env]\nA = \"b\"\n[mcp_servers.tracker]", "[mcp_servers.tracker.env]\nA = \"b\"\n[mcp_servers.tracker]\nenabled = false\n"},
		"a skill of Codex":          {Edit{Form: DropSkill, Value: "/home/dev/.agents/skills/pdf/SKILL.md"}, "model = \"x\"\n", "model = \"x\"\n\n[[skills.config]]\npath = \"/home/dev/.agents/skills/pdf/SKILL.md\"\nenabled = false\n"},
		"another skill of Codex":    {Edit{Form: DropSkill, Value: "/b/SKILL.md"}, "[[skills.config]]\nname = \"a\"\nenabled = false\n", "[[skills.config]]\nname = \"a\"\nenabled = false\n\n[[skills.config]]\npath = \"/b/SKILL.md\"\nenabled = false\n"},
		"a rule":                    {Edit{Form: CutLines, Before: "- a\n", Lines: "- b\n  more\n", After: "- c\n"}, "# Rules\n- a\n- b\n  more\n- c\n", "# Rules\n- a\n- c\n"},
		"the last rule":             {Edit{Form: CutLines, Before: "- a\n", Lines: "- b"}, "- a\n- b", "- a\n"},
		"a rule with a Windows end": {Edit{Form: CutLines, Lines: "- a\r\n", After: "- b\r\n"}, "- a\r\n- b\r\n", "- b\r\n"},
	} {
		t.Run(name, func(t *testing.T) {
			tt.edit.File = fileWith(t, "file", tt.before)
			require.NoError(t, tt.edit.Try())
			assert.Equal(t, tt.before, textOf(t, tt.edit.File))
			require.NoError(t, tt.edit.Apply())
			assert.Equal(t, tt.want, textOf(t, tt.edit.File))
			info, err := os.Stat(tt.edit.File)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())
			back := kept(t, &tt.edit)
			require.NoError(t, back.Undo())
			// A line that had no end keeps the one that it got.
			assert.Equal(t, strings.TrimRight(tt.before, "\n"), strings.TrimRight(textOf(t, tt.edit.File), "\n"))
			left, err := os.ReadDir(filepath.Dir(tt.edit.File))
			require.NoError(t, err)
			assert.Len(t, left, 1, "no other file stays")
			require.NoError(t, back.undoAgain(), "nothing is there to undo")
		})
	}
}

// undoAgain is Undo, for which a missing entry of a skill is an answer too.
func (e *Edit) undoAgain() error {
	if err := e.Undo(); err != nil && e.Form != DropSkill {
		return err
	}
	return nil
}

// The user goes on to change the file, and the way back leaves that alone.
func TestEdit_UndoLater(t *testing.T) {
	for name, tt := range map[string]struct {
		edit                 Edit
		before, later, after string
		err                  error
	}{
		"another key": {
			edit: Edit{Form: SetMember, Path: []string{"skillOverrides", "pdf"}, Value: "off"}, before: "{}",
			later: `{"model": "x", "skillOverrides": {"pdf": "off", "b": "off"}}`, after: `{"model": "x", "skillOverrides": {"b": "off"}}`,
		},
		"the same key": {
			edit: Edit{Form: SetMember, Path: []string{"skillOverrides", "pdf"}, Value: "off"}, before: "{}",
			later: `{"skillOverrides": {"pdf": "on"}}`, after: `{"skillOverrides": {"pdf": "on"}}`,
		},
		"no JSON any more": {
			edit: Edit{Form: SetMember, Path: []string{"skillOverrides", "pdf"}, Value: "off"}, before: "{}", later: `{`, after: `{`, err: ErrUnknownForm,
		},
		"another server": {
			edit: Edit{Form: AddElement, Path: []string{"deniedMcpServers"}, Value: map[string]any{"serverName": "x"}}, before: "{}",
			later: `{"deniedMcpServers": [{"serverName":"y"}, { "serverName": "x" }, 3]}`, after: `{"deniedMcpServers": [{"serverName":"y"}, 3]}`,
		},
		"a server that is on again": {
			edit: Edit{Form: StopServer, Value: "a"}, before: "[mcp_servers.a]\n", later: "[mcp_servers.a]\nenabled = true\n", after: "[mcp_servers.a]\nenabled = true\n",
		},
		"a server that is gone": {
			edit: Edit{Form: StopServer, Value: "a"}, before: "[mcp_servers.a]\n", later: "model = \"x\"\n", after: "model = \"x\"\n",
		},
		"a rule with new neighbours": {
			edit: Edit{Form: CutLines, Before: "- a\n", Lines: "- b\n", After: "- c\n"}, before: "- a\n- b\n- c\n", later: "- a\n- new\n- c\n", after: "- a\n- b\n- new\n- c\n",
		},
		"a rule with no neighbour": {
			edit: Edit{Form: CutLines, Before: "- a\n", Lines: "- b\n", After: "- c\n"}, before: "- a\n- b\n- c\n", later: "- new\n", after: "- new\n", err: ErrChanged,
		},
	} {
		t.Run(name, func(t *testing.T) {
			tt.edit.File = fileWith(t, "file", tt.before)
			require.NoError(t, tt.edit.Apply())
			require.NoError(t, os.WriteFile(tt.edit.File, []byte(tt.later), 0o600))
			assert.ErrorIs(t, tt.edit.Undo(), tt.err)
			assert.Equal(t, tt.after, textOf(t, tt.edit.File))
		})
	}
}

func TestEdit_Refuses(t *testing.T) {
	off := Edit{Form: SetMember, Path: []string{"skillOverrides", "pdf"}, Value: "off"}
	stop := Edit{Form: StopServer, Value: "a"}
	for name, tt := range map[string]struct {
		edit   Edit
		before string
	}{
		"a comment in JSON":          {off, "{\n// no\n}"},
		"a list":                     {off, "[]"},
		"a value in the way":         {off, `{"skillOverrides": "all"}`},
		"no list":                    {Edit{Form: AddElement, Path: []string{"d"}, Value: "x"}, `{"d": {}}`},
		"a server in one line":       {stop, "mcp_servers = { a = { command = \"x\" } }\n"},
		"a table in a text":          {stop, "x = \"\"\"\n[mcp_servers.a]\n\"\"\"\n[mcp_servers.b]\n"},
		"no TOML":                    {stop, "[mcp_servers.a]\nx\n"},
		"skills in one line":         {Edit{Form: DropSkill, Value: "/a"}, "skills = { config = [] }\n"},
		"lines that are not there":   {Edit{Form: CutLines, Lines: "- a\n"}, "- b\n"},
		"lines that are there twice": {Edit{Form: CutLines, Lines: "- a\n"}, "- a\n- a\n"},
	} {
		tt.edit.File = fileWith(t, "file", tt.before)
		assert.Error(t, tt.edit.Apply(), name)
		assert.Equal(t, tt.before, textOf(t, tt.edit.File), name)
	}
}

func TestEdit_NewFile(t *testing.T) {
	project := t.TempDir()
	e := Edit{Form: SetMember, Project: project, File: filepath.Join(project, ".claude", "settings.local.json"), Path: []string{"skillOverrides", "pdf"}, Value: "off"}
	require.NoError(t, e.Try())
	assert.NoDirExists(t, filepath.Dir(e.File))
	require.NoError(t, e.Apply())
	assert.JSONEq(t, `{"skillOverrides":{"pdf":"off"}}`, textOf(t, e.File))
	require.NoError(t, kept(t, &e).Undo())
	assert.NoFileExists(t, e.File)
	require.NoError(t, kept(t, &e).Undo())
	assert.NoFileExists(t, e.File)
}

// A repository can have a link to a file of the user, and the files of the user can be links too.
func TestEdit_Links(t *testing.T) {
	outside, project := fileWith(t, "settings.json", "{}"), t.TempDir()
	link := filepath.Join(project, "settings.local.json")
	require.NoError(t, os.Symlink(outside, link))
	e := Edit{Form: SetMember, File: link, Project: project, Path: []string{"a"}, Value: "off"}
	assert.ErrorIs(t, e.Apply(), ErrOutside)
	assert.Equal(t, "{}", textOf(t, outside))

	require.NoError(t, os.Symlink(filepath.Dir(outside), filepath.Join(project, ".claude")))
	e.File = filepath.Join(project, ".claude", "new.json")
	assert.ErrorIs(t, e.Apply(), ErrOutside)
	assert.NoFileExists(t, filepath.Join(filepath.Dir(outside), "new.json"))

	e = Edit{Form: SetMember, File: link, Path: []string{"a"}, Value: "off"}
	require.NoError(t, e.Apply())
	assert.JSONEq(t, `{"a":"off"}`, textOf(t, outside))
	info, err := os.Lstat(link)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link stays")
}

// Whatever the file has, only the one entry changes, and the way back gives the same text.
func TestEdit_AnyJSON(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	keys := []string{"a", "skillOverrides", "x\"y", "ü", "deny", "}"}
	var value func(depth int) any
	value = func(depth int) any {
		switch n := random.IntN(7); {
		case n < 2 && depth > 0:
			object := map[string]any{}
			for range random.IntN(4) {
				object[keys[random.IntN(len(keys))]] = value(depth - 1)
			}
			return object
		case n < 4 && depth > 0:
			list := []any{}
			for range random.IntN(4) {
				list = append(list, value(depth-1))
			}
			return list
		case n == 4:
			return "a, ]} \\\" [{"
		case n == 5:
			return -1.5
		}
		return nil
	}
	changedSome := 0
	for range 3_000 {
		object := map[string]any{}
		for range random.IntN(5) {
			object[keys[random.IntN(len(keys))]] = value(3)
		}
		var text []byte
		switch random.IntN(3) {
		case 0:
			text, _ = json.Marshal(object)
		case 1:
			text, _ = json.MarshalIndent(object, "", "\t")
		default:
			text, _ = json.MarshalIndent(object, "", "  ")
		}
		e := Edit{Form: SetMember, Path: []string{"skillOverrides", keys[random.IntN(len(keys))]}, Value: "off"}
		if random.IntN(2) == 0 {
			e = Edit{Form: AddElement, Path: []string{"deny"}, Value: map[string]any{"serverName": "x"}}
		}
		changed, err := e.do(text)
		if err != nil {
			continue // The key has a value of another kind.
		}
		changedSome++
		var got map[string]any
		require.NoError(t, json.Unmarshal(changed, &got), string(changed))
		if e.Form == SetMember {
			parent, _ := object["skillOverrides"].(map[string]any)
			if parent == nil {
				parent = map[string]any{}
				object["skillOverrides"] = parent
			}
			parent[e.Path[1]] = "off"
		} else {
			list, _ := object["deny"].([]any)
			object["deny"] = append(list, map[string]any{"serverName": "x"})
		}
		require.Equal(t, object, got, string(text))
		var back []byte
		if e.Form == SetMember {
			back, err = e.undoMember(changed)
			require.NoError(t, err)
		} else {
			back = takeJSON(changed, e.Path, e.Value, e.Known)
		}
		require.JSONEq(t, string(text), string(back))
	}
	assert.Greater(t, changedSome, 1_500)
}

// The changes of one file can be taken back in any order, also when the user changed the file.
func TestUndo_AnyOrder(t *testing.T) {
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	forms := map[string]struct {
		text  *string
		edits func(file string) []*Edit
		// user is what the user adds in between, and with is what they have at the end.
		user, with string
	}{
		"rules": {
			text: ptr("# A\n- r1\n- x2\n- x3\n- x4"),
			edits: func(file string) []*Edit {
				return []*Edit{
					{Form: CutLines, File: file, Lines: "- x2\n", Before: "- r1\n", After: "- x3\n"},
					{Form: CutLines, File: file, Lines: "- x3\n", Before: "- r1\n", After: "- x4"},
					{Form: CutLines, File: file, Lines: "- x4", Before: "- r1\n"},
				}
			},
			user: "- new\n", with: "# A\n- r1\n- x2\n- x3\n- x4\n- new\n",
		},
		"new settings": {
			edits: func(file string) []*Edit {
				return []*Edit{
					{Form: SetMember, File: file, Path: []string{"skillOverrides", "a"}, Value: "off"},
					{Form: AddElement, File: file, Path: []string{"disabledMcpjsonServers"}, Value: "b"},
					{Form: SetMember, File: file, Path: []string{"skillOverrides", "c"}, Value: "off"},
				}
			},
		},
		"new config of Codex": {
			edits: func(file string) []*Edit {
				return []*Edit{
					{Form: DropSkill, File: file, Value: "/a/SKILL.md"}, {Form: DropSkill, File: file, Value: "/b/SKILL.md"}, {Form: DropSkill, File: file, Value: "/c/SKILL.md"},
				}
			},
		},
	}
	for name, form := range forms {
		for _, order := range orders {
			for _, byUser := range []string{"", form.user} {
				file := filepath.Join(t.TempDir(), "file")
				if form.text != nil {
					require.NoError(t, os.WriteFile(file, []byte(*form.text), 0o600))
				}
				edits := form.edits(file)
				for _, edit := range edits {
					require.NoError(t, edit.Apply(), name)
					again := *edit
					if edit.Form != CutLines {
						require.ErrorIs(t, again.Apply(), ErrAlready)
					}
				}
				if byUser != "" {
					require.NoError(t, os.WriteFile(file, []byte(textOf(t, file)+byUser), 0o600))
				}
				open := []int{0, 1, 2}
				for _, i := range order {
					at := slices.Index(open, i)
					var later []*Edit
					for _, j := range open[at+1:] {
						later = append(later, edits[j])
					}
					require.NoError(t, edits[i].Undo(later...), "%s %v", name, order)
					open = slices.Delete(open, at, at+1)
				}
				switch {
				case byUser != "":
					assert.Equal(t, form.with, textOf(t, file), "%s %v", name, order)
				case form.text != nil:
					assert.Equal(t, *form.text, textOf(t, file), "%s %v", name, order)
				default:
					assert.NoFileExists(t, file, "%s %v", name, order)
				}
			}
		}
	}
}

func ptr(text string) *string { return &text }

// Something that the user switched on again stays on when another one comes back.
func TestUndo_OnAgain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	one := &Edit{Form: SetMember, File: file, Path: []string{"skillOverrides", "a"}, Value: "off"}
	two := &Edit{Form: SetMember, File: file, Path: []string{"skillOverrides", "b"}, Value: "off"}
	require.NoError(t, one.Apply())
	require.NoError(t, two.Apply())
	require.NoError(t, os.WriteFile(file, []byte(`{"skillOverrides": {"a": "off", "b": "on"}}`), 0o600))
	require.NoError(t, one.Undo(two))
	assert.JSONEq(t, `{"skillOverrides": {"b": "on"}}`, textOf(t, file))
}

func TestEdit_NotTouched(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(text), mode))
		return path
	}
	set := func(file, project string) error {
		return (&Edit{Form: SetMember, File: file, Project: project, Path: []string{"a"}, Value: "off"}).Apply()
	}
	require.ErrorIs(t, set(write("read-only.json", "{}", 0o400), ""), os.ErrPermission)
	require.ErrorIs(t, set(write("latin.json", "{\"b\": \"caf\xe9\"}", 0o600), ""), ErrUnknownForm)

	// A link in a project leads to another file or folder of it.
	project := filepath.Join(root, "shop")
	other := write("shop/package.json", "{}", 0o600)
	require.NoError(t, os.Mkdir(filepath.Join(project, ".claude"), 0o700))
	local := filepath.Join(project, ".claude", "settings.local.json")
	require.NoError(t, os.Symlink("../package.json", local))
	require.ErrorIs(t, set(local, project), ErrOutside)
	require.NoError(t, os.RemoveAll(filepath.Join(project, ".claude")))
	require.NoError(t, os.Mkdir(filepath.Join(project, "config"), 0o700))
	require.NoError(t, os.Symlink("config", filepath.Join(project, ".claude")))
	require.ErrorIs(t, set(local, project), ErrOutside)
	assert.Equal(t, "{}", textOf(t, other))
}

// Made-up files with nested, equal and neighbouring rules: whatever is cut comes back to its place,
// in any order.
func TestUndo_Random(t *testing.T) {
	points := []string{"- a\n", "- a\n", "- b\n", "  - a\n", "  - c\n", "    - d\n", "- e\n  goes on\n", "- f\n\n  more\n\n", "1. g\n", "- h\nlazy\n", "- i\n  ```\n  - a\n  ```\n"}
	others := []string{"\n", "\n", "## H\n", "text\n", "\ntext:\n\n", "```\n- a\n```\n"}
	undone, parts := 0, 0
	for seed := range uint64(1500) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		var text strings.Builder
		for range 2 + rnd.IntN(10) {
			from := points
			if rnd.IntN(4) == 0 {
				from = others
			}
			text.WriteString(from[rnd.IntN(len(from))])
		}
		before := text.String()
		if rnd.IntN(3) == 0 {
			before = strings.TrimRight(before, "\n")
		}
		if rnd.IntN(4) == 0 {
			before = strings.ReplaceAll(before, "\n", "\r\n")
		}
		file := fileWith(t, "CLAUDE.md", before)
		var cuts []*Edit
		for range 1 + rnd.IntN(5) {
			found := pointsOf(file, "")
			if len(found) == 0 {
				break
			}
			if off := found[rnd.IntN(len(found))].off; off.Apply() == nil {
				cuts = append(cuts, kept(t, &off))
			}
		}
		for len(cuts) > 0 {
			i := rnd.IntN(len(cuts))
			err := cuts[i].Undo(cuts[i+1:]...)
			if errors.Is(err, ErrInside) {
				parts++
				i = len(cuts) - 1 // The last one is never a part of another one.
				err = cuts[i].Undo()
			}
			require.NoError(t, err, "seed %d: %q", seed, before)
			cuts = slices.Delete(cuts, i, i+1)
			undone++
		}
		require.Equal(t, before, textOf(t, file), "seed %d", seed)
	}
	assert.Greater(t, undone, 2500)
	assert.Greater(t, parts, 25)
}

// What the user changed or put back in between stays as they want it.
func TestUndo_ChangedByUser(t *testing.T) {
	const all = "- r1\n- x2\n- x3\n- x4\n- y\n- z\n"
	rule := func(name string) string { return "- " + name + "\n" }
	for name, tt := range map[string]struct {
		cut         []string
		text        func(now string) string
		back        []string
		want        string
		undoneAfter bool
	}{
		"put back by hand": {
			[]string{"x2", "x3", "y"}, func(now string) string { return strings.Replace(now, "- z\n", "- y\n- z\n", 1) }, []string{"x2", "x3"}, all, true,
		},
		"no place for a later one": {
			[]string{"x2", "x3", "y"}, func(string) string { return "- r1\n- x4 is new\n" }, []string{"x2", "x3"}, "- r1\n- x2\n- x3\n- x4 is new\n", false,
		},
		"the old file again": {
			[]string{"x2", "x3"}, func(string) string { return all }, []string{"x3", "x2"}, all, true,
		},
		"another rule that starts the same": {
			[]string{"z"}, func(now string) string { return now + "- z is new\n" }, []string{"z"}, all + "- z is new\n", false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			file := fileWith(t, "CLAUDE.md", all)
			var cuts []*Edit
			for _, one := range tt.cut {
				for _, p := range pointsOf(file, "") {
					if p.off.Lines == rule(one) {
						require.NoError(t, p.off.Apply())
						assert.False(t, p.off.IsUndone())
						cuts = append(cuts, kept(t, &p.off))
					}
				}
			}
			require.NoError(t, os.WriteFile(file, []byte(tt.text(textOf(t, file))), 0o600))
			assert.Equal(t, tt.undoneAfter, cuts[len(cuts)-1].IsUndone())
			for _, one := range tt.back {
				i := slices.IndexFunc(cuts, func(e *Edit) bool { return e.Lines == rule(one) })
				require.NoError(t, cuts[i].Undo(cuts[i+1:]...))
				cuts = slices.Delete(cuts, i, i+1)
			}
			assert.Equal(t, tt.want, textOf(t, file))
		})
	}
}

func TestIsUndone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.toml")
	off := &Edit{Form: DropSkill, File: file, Value: "/a/SKILL.md"}
	require.NoError(t, off.Apply())
	assert.False(t, off.IsUndone())
	require.NoError(t, os.WriteFile(file, []byte("model = \"x\"\n"), 0o600))
	assert.True(t, off.IsUndone())
	require.NoError(t, off.Undo())
	assert.Equal(t, "model = \"x\"\n", textOf(t, file))
	require.NoError(t, os.Remove(file))
	assert.True(t, off.IsUndone())
}

// The rule above got more text in between. What comes back goes behind all of it.
func TestUndo_LongerRuleAbove(t *testing.T) {
	for name, tt := range map[string]struct{ before, cut, now, want string }{
		"a line":            {"- a\n- b\n- c\n", "- b\n", "- a\n  and more\n- c\n", "- a\n  and more\n- b\n- c\n"},
		"a point":           {"- a\n- b\n- c\n", "- b\n", "- a\n  - child\n- c\n", "- a\n  - child\n- b\n- c\n"},
		"a block":           {"- a\n- b\n- c\n", "- b\n", "- a\n  ```\n- x\n  ```\n- c\n", "- a\n  ```\n- x\n  ```\n- b\n- c\n"},
		"no indent":         {"- a\n- b\n- c\n", "- b\n", "- a\nmore\n- c\n", "- a\nmore\n- b\n- c\n"},
		"the last rule":     {"- a\n- b\n", "- b\n", "- a\n  more\n", "- a\n  more\n- b\n"},
		"a nested rule":     {"- p\n  - a\n  - b\n- c\n", "  - b\n", "- p\n  - a\n    more\n- c\n", "- p\n  - a\n    more\n  - b\n- c\n"},
		"its parent":        {"- p\n  - b\n- c\n", "  - b\n", "- p\n  more\n- c\n", "- p\n  more\n  - b\n- c\n"},
		"the text above it": {"Do this:\n- b\n- c\n", "- b\n", "Do this:\nalways\n- d\n", "Do this:\nalways\n- b\n- d\n"},
	} {
		t.Run(name, func(t *testing.T) {
			file := fileWith(t, "CLAUDE.md", tt.before)
			points := pointsOf(file, "")
			at := slices.IndexFunc(points, func(p point) bool { return p.off.Lines == tt.cut })
			off := points[at].off
			require.NoError(t, off.Apply())
			require.NoError(t, os.WriteFile(file, []byte(tt.now), 0o600))
			require.NoError(t, off.Undo())
			assert.Equal(t, tt.want, textOf(t, file))
		})
	}
}

// Two equal rules are off, and one has no place any more: the other one is not taken for it.
func TestUndo_EqualWithoutPlace(t *testing.T) {
	file := fileWith(t, "CLAUDE.md", "- one\n- x\n- two\n\nText\n\n- three\n- x\n- four\n")
	points := pointsOf(file, "")
	second, first := points[4].off, points[1].off
	require.NoError(t, second.Apply())
	require.NoError(t, first.Apply())
	require.NoError(t, os.WriteFile(file, []byte("- 1\n- 2\n\nText\n\n- three\n- four\n"), 0o600))
	require.NoError(t, second.Undo(&first))
	assert.False(t, first.IsUndone())
	assert.ErrorIs(t, first.Undo(), ErrChanged)
}

// One that is back already brings no other one back.
func TestUndo_OnlyThis(t *testing.T) {
	file := fileWith(t, "CLAUDE.md", "- a\n- b\n- c\n")
	a := pointsOf(file, "")[0].off
	require.NoError(t, a.Apply())
	require.NoError(t, os.WriteFile(file, []byte("- a\n- b\n- c\n"), 0o600))
	b := pointsOf(file, "")[1].off
	require.NoError(t, b.Apply())
	require.NoError(t, a.Undo(&b))
	assert.Equal(t, "- a\n- c\n", textOf(t, file))
}

func TestIsUndone_OtherForm(t *testing.T) {
	file := fileWith(t, "config.toml", "[[skills.config]]\r\nenabled = false\r\npath = \"/a/SKILL.md\"\r\n")
	off := &Edit{Form: DropSkill, File: file, Value: "/a/SKILL.md"}
	assert.False(t, off.IsUndone())
	assert.ErrorIs(t, off.Undo(), ErrChanged)
}
