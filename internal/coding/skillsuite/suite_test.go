package skillsuite

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/skilltest"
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
			Right:  Files{file: {Text: "Changed: the search box\n"}}, Wrong: Files{file: {Text: "- search box\n"}},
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
	assert.Equal(t, Runs{Fewest: 32 + 22, Most: 128 + 42}, both.Runs(true))
	assert.Equal(t, Runs{Fewest: 8, Usual: 24, Most: 29}, both.Runs(false), "the small test has no requests")
	assert.Equal(t, "usually 8 to 24 runs, and at most 29", both.Runs(false).String())
	both.Tasks = nil
	assert.Equal(t, both.Runs(true), both.Runs(false))
	assert.Equal(t, "22 to 42 runs", both.Runs(false).String())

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
		"neither with file nor":      func(s *Suite) { s.Tasks[1].Checks[0].In = []string{"notes/"} },
		"nor a folder":               func(s *Suite) { s.Tasks[1].Checks[0] = Check{Has: "x", In: []string{"/notes"}} },
		"nor a folder, such as":      func(s *Suite) { s.Tasks[1].Checks[0] = Check{Has: "x", In: []string{"[a"}} },
		"has a **":                   func(s *Suite) { s.Tasks[1].Checks[0] = Check{Has: "x", In: []string{"**/*_test.go"}} },
		"can't have a *":             func(s *Suite) { s.Tasks[1].Checks[0] = Check{Has: "x", In: []string{"a*/"}} },
		`"../x" is no file`:          func(s *Suite) { s.Tasks[1].Checks[0].File = "../x" },
		`right has ".git/config"`:    func(s *Suite) { s.Tasks[1].Right[".git/config"] = &File{Text: "x"} },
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
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", s.Project).Run())
	saveRules(t, s.Project)
	assert.NoError(t, s.Prove(t.Context(), s.Project))

	_, rest, _ = strings.Cut(text, `"do this too"`)
	_, rest, _ = strings.Cut(rest, "```json\n")
	example, _, _ = strings.Cut(rest, "```")
	task := Task{Name: "free-shipping"}
	require.NoError(t, json.Unmarshal([]byte("{"+example+"}"), &task))
	for i := range task.Checks {
		require.NoError(t, task.Checks[i].valid())
	}
	code := &File{Text: "package shop\n\nconst free = 100\n"}
	task.Wrong = Files{"shop/shipping.go": code}
	task.Right = Files{"shop/shipping.go": code, "shop/shipping_test.go": {Text: "package shop\n\nfunc TestFree(t *testing.T) { ship(99) }\n"}}
	s.Tasks = []Task{task}
	assert.NoError(t, s.Prove(t.Context(), s.Project))
}

func TestGrade(t *testing.T) {
	project := t.TempDir()
	write(t, project, "a.txt", "one\ntwo\n")
	write(t, project, "b.txt", "bee\n")
	made := answer(map[string]*string{"a.txt": ptr("one\ntwo\nthree\n\n"), "new.txt": ptr("new\n"), "b.txt": nil}, project)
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
		{Check{File: "a.txt", Has: "t", Most: ptr(2)}, true},
		{Check{File: "a.txt", Has: "t", Most: ptr(1)}, false},
		{Check{File: "a.txt", Matches: "(?m)^t", Most: ptr(1)}, false},
		{Check{File: "b.txt", Has: "bee", Most: ptr(1)}, false}, // It is not there.
		{Check{Has: "t", Most: ptr(1)}, true},                   // Only the added lines.
		{Check{Has: "e", Most: ptr(2)}, false},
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
		{Check{File: "none.txt", MostAdded: ptr(1)}, false},
	} {
		require.NoError(t, tt.check.valid())
		assert.NotEmpty(t, tt.check.Text())
		assert.Equal(t, tt.holds, tt.check.look(made) == "", "%+v: %s", tt.check, tt.check.look(made))
	}
}

// TestGrade_In has checks about the added lines of only some files.
func TestGrade_In(t *testing.T) {
	project := t.TempDir()
	write(t, project, "a.txt", "one\ntwo\n")
	made := answer(map[string]*string{
		"a.txt": ptr("one\ntwo\nthree\n\n"), "new.txt": ptr("new\n"),
		"sub/a_test.go": ptr("func TestA()\n\nfunc TestB()\n"), "sub/[id].ts": ptr("page\n"),
	}, project)
	for _, tt := range []struct {
		check Check
		holds bool
	}{
		{Check{In: []string{"new.txt"}, Has: "new"}, true},
		{Check{In: []string{"a.txt"}, Has: "new"}, false},
		{Check{In: []string{"a.txt"}, Lacks: "new"}, true},
		{Check{In: []string{"a.txt", "n*.txt"}, Lacks: "new"}, false},
		{Check{In: []string{"*_test.go"}, Matches: "(?m)^func Test"}, true}, // In any folder.
		{Check{In: []string{"sub/*_test.go"}, Has: "func"}, true},
		{Check{In: []string{"other/*_test.go"}, Has: "func"}, false},
		{Check{In: []string{"sub/"}, Has: "func"}, true},
		{Check{In: []string{"su/"}, Has: "func"}, false},
		{Check{In: []string{"sub/[id].ts"}, Has: "page"}, true},
		{Check{In: []string{"*.txt"}, Has: "e", Most: ptr(2)}, false},
		{Check{In: []string{"*.txt"}, Has: "e", Most: ptr(3)}, true},
		{Check{In: []string{"*.txt"}, MostAdded: ptr(1)}, false},
		{Check{In: []string{"new.txt"}, MostAdded: ptr(1)}, true},
		{Check{In: []string{"new.txt"}, MatchesNot: "n.w"}, false},
		{Check{In: []string{"none.txt"}, Matches: "^$"}, true},
		{Check{Matches: "(?s)new.*three|three.*new"}, false}, // No pattern goes from one file into the next.
		{Check{Matches: "(?s)TestA.*TestB"}, true},
		{Check{MostAdded: ptr(4)}, false}, // Of all files together.
		{Check{MostAdded: ptr(5)}, true},
	} {
		require.NoError(t, tt.check.valid())
		assert.Contains(t, tt.check.Text(), strings.Join(tt.check.In, ", "))
		assert.Equal(t, tt.holds, tt.check.look(made) == "", "%+v: %s", tt.check, tt.check.look(made))
	}

	made.unread = map[string]bool{"sub/large.txt": true}
	assert.Contains(t, (&Check{In: []string{"sub/"}, Lacks: "x"}).look(made), "can't be read")
	assert.Empty(t, (&Check{In: []string{"a.txt"}, Lacks: "x"}).look(made), "the file that can't be read is another one")
}

func TestOnBothSides(t *testing.T) {
	project, config := t.TempDir(), t.TempDir()
	test := &Test{Suite: &Suite{Skill: "notes", Project: project}, Person: &skilltest.Person{Config: config}}
	write(t, project, ".claude/skills/notes/SKILL.md", "the skill itself")
	assert.Empty(t, test.OnBothSides())
	write(t, project, "CLAUDE.md", "x")
	write(t, project, ".claude/skills/style/SKILL.md", "x")
	write(t, project, ".claude/skills/empty/README.md", "x")
	write(t, config, "CLAUDE.md", "x")
	write(t, config, "skills/mine/SKILL.md", "x")
	assert.Contains(t, test.OnBothSides(), "can still use CLAUDE.md, the person's own CLAUDE.md, the skill style, the skill mine. ")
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
	require.NoError(t, os.Symlink("deep", filepath.Join(run, "way")))
	require.NoError(t, os.Symlink("deep", filepath.Join(run, "named")))
	write(t, run, "deep/.new.txt.swp", "x")
	require.NoError(t, os.RemoveAll(filepath.Join(project, "linked")))
	require.NoError(t, os.Symlink(home, filepath.Join(project, "linked"))) // Git answers nothing about what is below it.
	write(t, run, "linked/a.md", "x")
	write(t, run, ":(top) [a]*.md", "x")

	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	write(t, project, ".git/info/exclude", "dist/\n")
	write(t, run, "dist/out.txt", "made")
	write(t, run, "dist/more.txt", "made")
	write(t, run, "tools/__pycache__/x.pyc", "x")
	write(t, run, "huge.txt", strings.Repeat("TODO\n", mostFile/4))
	write(t, run, "closed/a.txt", "x")
	require.NoError(t, os.Chmod(filepath.Join(run, "closed"), 0))
	pipe := []string{"huge.txt", "door.txt", "house", "named"}
	if err := exec.CommandContext(t.Context(), "mkfifo", filepath.Join(run, "pipe")).Run(); err == nil {
		pipe = append(pipe, "pipe")
	}

	saveRules(t, project)
	o, err := outcomeOf(t.Context(), project, run, before, nil, []Check{{File: "dist/out.txt", Has: "made"}, {File: "named", Lacks: "x"}})
	require.NoError(t, err)
	want := map[string]string{"changed.txt": "two", "deep/new.txt": "new", "dist/out.txt": "made", "closed/a.txt": "x",
		"way": "", "linked/a.md": "x", ":(top) [a]*.md": "x"}
	for _, name := range pipe { // No link leads out, and nothing waits for a pipe.
		want[name] = ""
		assert.True(t, o.unread[name], name)
		for _, check := range []Check{{Lacks: "x"}, {MatchesNot: "x"}, {MostAdded: ptr(9)}, {Lacks: "x"}, {Is: ptr("")}} {
			check.File = name
			assert.NotEmpty(t, check.look(o), "%s passes %+v", name, check)
		}
	}
	assert.Equal(t, want, o.changed)
	assert.Len(t, o.unread, len(pipe))
	assert.NotEmpty(t, (&Check{Lacks: "nowhere"}).look(o), "one of the files can't be read")
	assert.Empty(t, (&Check{Has: "two"}).look(o))
	assert.NotEmpty(t, (&Check{Has: "nowhere", Most: ptr(1)}).look(o), "one of the files can't be read")
	assert.Equal(t, map[string]bool{"gone.txt": true}, o.gone)
	assert.Empty(t, (&Check{File: "large.bin", Same: true}).look(o))
	assert.NotEmpty(t, (&Check{File: "large.bin", Gone: true}).look(o))
	assert.Empty(t, (&Check{File: "never.bin", Gone: true}).look(o))
	assert.NotEmpty(t, (&Check{File: "house/secret", Has: "key"}).look(o))
}

func TestProve(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	write(t, project, ".git/info/exclude", "*.log\n")
	saveRules(t, project)
	require.NoError(t, notes(project).Prove(t.Context(), project))
	for want, change := range map[string]func(*Task){
		": all checks hold before anybody": func(task *Task) { task.Checks = []Check{{Only: []string{"notes/"}}} },
		": the right answer fails":         func(task *Task) { task.Right = Files{"notes/1.md": {Text: "x"}} },
		", check 3: neither the right nor": func(task *Task) { task.Checks = append(task.Checks, Check{In: []string{"note/"}, Lacks: "x"}) },
		`, check 3: notes is a folder, so write "notes/"`: func(task *Task) {
			task.Checks = append(task.Checks, Check{In: []string{"notes", "*.md"}, Lacks: "x"})
		},
		": the wrong answer passes": func(task *Task) { task.Wrong = task.Right },
	} {
		s := notes(project)
		change(&s.Tasks[1])
		assert.ErrorContains(t, s.Prove(t.Context(), project), "note-1"+want)
	}

	write(t, project, "large.bin", strings.Repeat("x", mostFile+10))
	large := notes(project)
	large.Tasks[1].Checks = []Check{{File: "large.bin", Gone: true}}
	large.Tasks[1].Right, large.Tasks[1].Wrong = Files{"large.bin": nil}, Files{"a.md": {Text: "x"}}
	require.NoError(t, large.Prove(t.Context(), project))

	// What does not count after a run does not count here, but for a file that a check names.
	s := notes(project)
	task := &s.Tasks[1]
	task.Checks = append(task.Checks, Check{Only: []string{"notes/"}})
	task.Right["build.log"], task.Right["node_modules/x.js"] = &File{Text: "x"}, &File{Text: "x"}
	require.NoError(t, s.Prove(t.Context(), project))
	task.Checks = append(task.Checks, Check{File: "build.log", Lacks: "y"})
	require.ErrorContains(t, s.Prove(t.Context(), project), "build.log was changed too")
}

// TestProve_Edits has answers that name only what changes in a file.
func TestProve_Edits(t *testing.T) {
	project := t.TempDir()
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	saveRules(t, project)
	write(t, project, "cart.go", "log.Println(a)\nreturn total\nlog.Println(b)\nlog.Println(c)\n")
	edited := func(right, wrong string, checks ...Check) error {
		s := notes(project)
		text, err := json.Marshal(s)
		require.NoError(t, err)
		for side, files := range map[string]string{`"right":{"notes/1.md":"Changed: the search box\n"}`: `"right":` + right, `"wrong":{"notes/1.md":"- search box\n"}`: `"wrong":` + wrong} {
			require.Contains(t, string(text), side)
			text = []byte(strings.Replace(string(text), side, files, 1))
		}
		s, err = Parse(text)
		if err != nil {
			return err
		}
		s.Tasks[1].Checks = checks
		again, err := json.Marshal(s)
		require.NoError(t, err)
		same, err := Parse(again)
		require.NoError(t, err)
		assert.Equal(t, s, same)
		return s.Prove(t.Context(), project)
	}
	const right = `{"cart.go":[{"replace":"log.Println(a)\n","with":""},{"replace":"return total","with":"return total.Round()"}]}`
	const wrong = `{"cart.go":{"replace":"return total","with":"return total.Round()"}}`
	round := Check{File: "cart.go", Has: "total.Round()"}
	err := edited(right, wrong, round, Check{File: "cart.go", Has: "log.Println(", Most: ptr(2)})
	require.NoError(t, err)
	err = edited(right, wrong, round, Check{File: "cart.go", Matches: `log\.\w+\(`, Most: ptr(2)})
	require.NoError(t, err)
	err = edited(right, wrong, round, Check{File: "cart.go", Lacks: "log.Println("})
	require.ErrorContains(t, err, `The file had it before the task too`)
	err = edited(right, wrong, round, Check{File: "cart.go", Lacks: "Round"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "before the task too")

	err = edited(`{"cart.go":{"replace":"log.Println(","with":""}}`, `{"gone.go":{"replace":"a","with":"b"}}`, round)
	require.ErrorContains(t, err, `note-1, right: cart.go has the text to replace 3 times, and it must be there once: "log.Println("`)
	require.ErrorContains(t, err, "note-1, wrong: gone.go has a text to replace, but the project has no such file")
	for _, bad := range []string{`{"replace":"a"}`, `{"replace":"","with":"b"}`, `[]`, `7`, `{"replace":"a","with":"b","all":true}`, `[["a"]]`} {
		err = edited(`{"cart.go":`+bad+`}`, wrong, round)
		require.ErrorIs(t, err, ErrSuite, bad)
		require.ErrorContains(t, err, `task 2 (note-1): right has "cart.go" in another form`, bad)
	}
}

func saveRules(t *testing.T, project string) {
	t.Helper()
	require.NoError(t, skilltest.SaveRules(t.Context(), project, project, rulesOf(project)))
	t.Cleanup(func() { _ = os.RemoveAll(rulesOf(project)) })
}

func write(t *testing.T, folder, name, text string) {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func forgetAll(data string) error {
	tests, err := HoldAll(data)
	if err != nil {
		return err
	}
	defer tests.Release()
	return tests.Forget()
}

// TestHoldAll_OddPlaces has a folder with a sign of a pattern in its name, and no home folder.
func TestHoldAll_OddPlaces(t *testing.T) {
	data := filepath.Join(t.TempDir(), "a[b")
	t.Setenv("HOME", "")
	require.NoError(t, forgetAll(data))
	write(t, data, "skill-tests/notes/0123abcd/made-by-continua", "")
	write(t, data, "skill-tests/notes/test.json", "{}")
	require.NoError(t, forgetAll(data))
	assert.NoDirExists(t, filepath.Join(data, "skill-tests/notes/0123abcd"))
}

func TestForgetAll(t *testing.T) {
	data, project := t.TempDir(), t.TempDir()
	require.NoError(t, forgetAll(data), "there are no tests")
	write(t, data, "skill-tests/notes/test.json", "{}")
	write(t, data, "skill-tests/notes/example/a.md", "of the person")
	write(t, data, "skill-tests/notes/0123abcd/runs/a.json", "{}")
	write(t, data, "skill-tests/notes/0123abcd/made-by-continua", "")
	write(t, data, "skill-tests/notes/89abcdef/a.json", "of the person")
	write(t, data, "0123abcd/a.json", "{}")
	write(t, project, "0123abcd/a.json", "of the person")
	require.NoError(t, os.Symlink(project, filepath.Join(data, "skill-tests", "linked")))
	require.NoError(t, os.Symlink(project, filepath.Join(data, "skill-tests", "notes", "4567abcd")))
	found, err := Results(data)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(data, "skill-tests/notes/0123abcd")}, found)
	write(t, data, "change-tests/change_3/lock", "")
	write(t, data, "change-tests/change_3/1/result.json", "{}")
	release, err := skilltest.Hold(filepath.Join(data, "change-tests/change_3/lock"))
	require.NoError(t, err)
	require.ErrorIs(t, forgetAll(data), skilltest.ErrBusy)
	assert.DirExists(t, found[0])
	require.NoError(t, release())
	require.NoError(t, forgetAll(data))
	assert.NoDirExists(t, found[0])
	assert.NoDirExists(t, filepath.Join(data, "change-tests/change_3/1"))
	assert.FileExists(t, filepath.Join(project, "0123abcd/a.json"))
	assert.FileExists(t, filepath.Join(data, "skill-tests/notes/example/a.md"))
	assert.FileExists(t, filepath.Join(data, "skill-tests/notes/test.json"))
	assert.FileExists(t, filepath.Join(data, "skill-tests/notes/89abcdef/a.json"))
	assert.FileExists(t, filepath.Join(data, "0123abcd/a.json"))
}

func TestPlain(t *testing.T) {
	assert.Equal(t, "a – ü\n    b<U+001B>[2J<U+202E>c", Plain("a – ü\nb\x1b[2J\u202ec"))
}
