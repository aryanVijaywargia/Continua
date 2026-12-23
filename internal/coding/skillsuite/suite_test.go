package skillsuite

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

func ptr[T any](value T) *T { return &value }

// notes is a test of a skill that knows how release notes look.
func notes(project string) *Suite {
	s := &Suite{Skill: "release-notes", Project: project, Promise: "Notes have the form that the shop team reads."}
	for i := range 8 {
		file := fmt.Sprintf("notes/%d.md", i)
		s.Tasks = append(s.Tasks, Task{
			Name: fmt.Sprintf("note-%d", i), Ask: fmt.Sprintf("Write the notes for version %d to %s.", i, file),
			Checks: []Check{{File: file, Matches: "(?m)^Changed: "}, {Only: []string{"notes/"}}},
			Right:  map[string]*string{file: ptr("Changed: the search box\n")}, Wrong: map[string]*string{file: ptr("- search box\n")},
		})
	}
	return s
}

func requests() (all []Request) {
	for _, kind := range []struct {
		kind verdict.RequestKind
		n    int
	}{{verdict.Far, 2}, {verdict.Named, 6}, {verdict.Unnamed, 6}, {verdict.Near, 8}} {
		for i := range kind.n {
			all = append(all, Request{Kind: kind.kind, Ask: fmt.Sprintf("%s request %d", kind.kind, i)})
		}
	}
	return all
}

func parse(t *testing.T, s *Suite) error {
	t.Helper()
	text, err := json.Marshal(s)
	require.NoError(t, err)
	_, err = Parse(text)
	return err
}

func TestParse(t *testing.T) {
	require.NoError(t, parse(t, notes("/shop")))
	both := notes("/shop")
	both.Requests = requests()
	require.NoError(t, parse(t, both))
	fewest, most := both.Runs()
	assert.Equal(t, []int{32 + 22, 128 + 42}, []int{fewest, most})

	for want, change := range map[string]func(*Suite){
		"skill: ":                    func(s *Suite) { s.Skill = "../x" },
		"project: ":                  func(s *Suite) { s.Project = "shop" },
		"promise: ":                  func(s *Suite) { s.Promise = " " },
		"there are 5":                func(s *Suite) { s.Tasks = s.Tasks[:5] },
		"neither tasks nor requests": func(s *Suite) { s.Tasks = nil },
		"names the skill":            func(s *Suite) { s.Tasks[1].Ask = "Use the Release Notes skill." },
		"asks the same":              func(s *Suite) { s.Tasks[1].Ask = s.Tasks[0].Ask },
		"starts with a slash":        func(s *Suite) { s.Tasks[1].Ask = "/notes" },
		"a short name of its own":    func(s *Suite) { s.Tasks[1].Name = s.Tasks[0].Name },
		"there is no check":          func(s *Suite) { s.Tasks[1].Checks = nil },
		"exactly one of":             func(s *Suite) { s.Tasks[1].Checks[0].Has = "x" },
		"the pattern is not valid":   func(s *Suite) { s.Tasks[1].Checks[0].Matches = "(" },
		"need a file":                func(s *Suite) { s.Tasks[1].Checks[0] = Check{Same: true} },
		`"../x" is no file`:          func(s *Suite) { s.Tasks[1].Checks[0].File = "../x" },
		`right has ".git/config"`:    func(s *Suite) { s.Tasks[1].Right[".git/config"] = ptr("x") },
		"wrong is missing":           func(s *Suite) { s.Tasks[1].Wrong = nil },
		"6 of the kind named":        func(s *Suite) { s.Requests = requests()[:20] },
	} {
		s := notes("/shop")
		change(s)
		err := parse(t, s)
		require.ErrorIs(t, err, ErrSuite, want)
		assert.ErrorContains(t, err, want)
	}

	_, err := Parse([]byte(`{"skill":"x","tasks":[{"checks":[{"contains":"x"}]}]}`))
	assert.ErrorContains(t, err, "contains", "a condition that does not exist would never fail")
	one := notes("/shop")
	one.Skill = "notes" // A single word is in many requests.
	assert.NoError(t, parse(t, one))
}

func TestGuide(t *testing.T) {
	text := Guide("/home/me/.continua")
	assert.Contains(t, text, "/home/me/.continua/skill-tests/<name>/test.json")
	assert.NotContains(t, text, "%")
	_, rest, _ := strings.Cut(text, "```json\n")
	example, _, _ := strings.Cut(rest, "```")
	_, err := Parse([]byte(example))
	require.ErrorIs(t, err, ErrSuite)
	assert.Equal(t, 1, strings.Count(err.Error(), "\n"), "only the number of tasks is wrong: %v", err)
	s := &Suite{}
	require.NoError(t, json.Unmarshal([]byte(example), s))
	s.Project = t.TempDir()
	assert.NoError(t, s.Prove(s.Project))
}

func TestGrade(t *testing.T) {
	project := t.TempDir()
	write(t, project, "a.txt", "one\ntwo\n")
	write(t, project, "b.txt", "bee\n")
	made := answer(map[string]*string{"a.txt": ptr("one\ntwo\nthree\n\n"), "new.txt": ptr("new\n"), "b.txt": nil}, startOf(project))
	for _, tt := range []struct {
		check Check
		holds bool
	}{
		{Check{File: "a.txt", Is: ptr("one\ntwo\nthree")}, true},
		{Check{File: "a.txt", Is: ptr("one")}, false},
		{Check{File: "a.txt", Has: "one"}, true},
		{Check{File: "a.txt", Has: "four"}, false},
		{Check{File: "b.txt", Has: "bee"}, false},
		{Check{File: "b.txt", Lacks: "x"}, false}, // A file that is not there passes nothing.
		{Check{File: "a.txt", Lacks: "four"}, true},
		{Check{File: "a.txt", Matches: "(?m)^t.o$"}, true},
		{Check{File: "a.txt", MatchesNot: "(?m)^t.o$"}, false},
		{Check{Has: "three"}, true},
		{Check{Has: "two"}, false}, // The run did not add it.
		{Check{Lacks: "two"}, true},
		{Check{File: "a.txt", Same: true}, false},
		{Check{File: "b.txt", Same: true}, false},
		{Check{File: "other.txt", Same: true}, true},
		{Check{File: "b.txt", Gone: true}, true},
		{Check{File: "a.txt", Gone: true}, false},
		{Check{Only: []string{"a.txt", "b.txt", "new.txt"}}, true},
		{Check{Only: []string{"a.txt", "new.txt"}}, false},
		{Check{MostAdded: ptr(2)}, true},
		{Check{MostAdded: ptr(1)}, false},
		{Check{File: "a.txt", MostAdded: ptr(1)}, true},
	} {
		require.NoError(t, tt.check.valid())
		assert.NotEmpty(t, tt.check.Text())
		assert.Equal(t, tt.holds, tt.check.look(made) == "", "%+v: %s", tt.check, tt.check.look(made))
	}
}

func TestOutcomeOf(t *testing.T) {
	project, run, home := t.TempDir(), t.TempDir(), t.TempDir()
	for _, folder := range []string{project, run} {
		write(t, folder, "same.txt", "same")
		write(t, folder, "changed.txt", "one")
		write(t, folder, "gone.txt", "x")
		write(t, folder, "large.bin", strings.Repeat("x", mostFile+10))
	}
	before, err := filesOf(run)
	require.NoError(t, err)
	write(t, home, "secret", "the key of the person")
	write(t, run, "changed.txt", "two") // As long as before.
	write(t, run, "deep/new.txt", "new")
	write(t, run, ".git/config", "[core]")
	require.NoError(t, os.Remove(filepath.Join(run, "gone.txt")))
	require.NoError(t, os.Symlink(filepath.Join(home, "secret"), filepath.Join(run, "door.txt")))
	require.NoError(t, os.Symlink(home, filepath.Join(run, "house")))

	o, err := outcomeOf(project, run, before)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"changed.txt": "two", "deep/new.txt": "new", "door.txt": "", "house": ""}, o.changed, "no link leads out")
	assert.Equal(t, map[string]bool{"gone.txt": true}, o.gone)
	assert.Empty(t, (&Check{File: "large.bin", Same: true}).look(o))
	assert.NotEmpty(t, (&Check{File: "house/secret", Has: "key"}).look(o))
}

func TestProve(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, notes(project).Prove(project))
	for want, change := range map[string]func(*Task){
		"all checks hold before anybody": func(task *Task) { task.Checks = []Check{{Only: []string{"notes/"}}} },
		"the right answer fails":         func(task *Task) { task.Right = map[string]*string{"notes/1.md": ptr("x")} },
		"the wrong answer passes":        func(task *Task) { task.Wrong = task.Right },
	} {
		s := notes(project)
		change(&s.Tasks[1])
		assert.ErrorContains(t, s.Prove(project), "note-1: "+want)
	}
}

func write(t *testing.T, folder, name, text string) {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestForgetAll(t *testing.T) {
	data := t.TempDir()
	wasThere, err := ForgetAll(data)
	require.NoError(t, err)
	assert.False(t, wasThere)
	write(t, data, "skill-tests/notes/test.json", "{}")
	write(t, data, "skill-tests/notes/1234/runs/a.json", "{}")
	write(t, data, "other/notes/a.json", "{}")
	wasThere, err = ForgetAll(data)
	require.NoError(t, err)
	assert.True(t, wasThere)
	names, err := filesOf(data)
	require.NoError(t, err)
	assert.Equal(t, []string{"other/notes/a.json", "skill-tests/notes/test.json"}, sorted(names))
}
