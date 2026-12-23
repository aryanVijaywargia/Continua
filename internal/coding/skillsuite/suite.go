// Package skillsuite is the test of one skill of a person: the file that says what is tested, the proof that its
// checks work, and the runs with and without the skill in locked copies of the project.
//
// The person's own agent writes the file, because Continua has no model of its own. The person starts the test
// in a terminal, with their own Claude Code. internal/coding/skilltest does a single run, and
// internal/coding/verdict says what all of them show.
package skillsuite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// FileName is the name of the file of a test, in a folder of its own.
const FileName = "test.json"

const (
	leastTasks, mostTasks = 6, 12
	mostRequests          = 40
	mostText              = 20_000
	mostFile              = 1 << 20
	mostSuite             = 4 << 20
)

// ErrSuite is for a file that can't be a test. Its text says what to change.
var ErrSuite = errors.New("this is not a test yet")

// Suite is the file of a test.
type Suite struct {
	// Skill is the name of the skill, as in its folder.
	Skill string `json:"skill"`
	// Project is the folder of the project in which the tasks are done.
	Project string `json:"project"`
	// Promise says in one sentence what the skill is for. The tasks have to show just that.
	Promise string `json:"promise"`
	// Requests are for the opening check, and Tasks for the test itself. A file can have only one of them.
	Requests []Request `json:"requests,omitempty"`
	Tasks    []Task    `json:"tasks,omitempty"`
}

// Request is something that a person could ask, and what it has to do with the skill.
type Request struct {
	Kind verdict.RequestKind `json:"kind"`
	Ask  string              `json:"ask"`
}

// Task is one small piece of work whose result shows in files.
type Task struct {
	Name string `json:"name"`
	Ask  string `json:"ask"`
	// Checks must all hold. They only read, so nothing that an agent wrote runs outside of its lock.
	Checks []Check `json:"checks"`
	// Right is one good answer and Wrong one that is nearly good, as the files that the agent would write. They prove
	// that the checks tell the two apart.
	Right Files `json:"right"`
	Wrong Files `json:"wrong"`
}

// Check is one thing that must be true after a run. It has exactly one condition. Without a file, the ones about a
// text look at the lines that the run added, in all files.
type Check struct {
	File string `json:"file,omitempty"`
	// In is for a condition about the added lines. Only those in these files count: a folder ends with a slash, a name
	// without one is in any folder, and * stands for a part of a name.
	In []string `json:"in,omitempty"`

	Is         *string  `json:"is,omitempty"`
	Has        string   `json:"has,omitempty"`
	Lacks      string   `json:"lacks,omitempty"`
	Matches    string   `json:"matches,omitempty"`
	MatchesNot string   `json:"matches_not,omitempty"`
	Same       bool     `json:"same,omitempty"`
	Gone       bool     `json:"gone,omitempty"`
	Only       []string `json:"only,omitempty"`
	MostAdded  *int     `json:"most_added,omitempty"`

	// Most goes with Has or Matches, which then hold when the text is there at most so many times. It is for a file that
	// had some of them before, of which the task changes one.
	Most *int `json:"most,omitempty"`
}

// Parse reads the file of a test. All that is wrong with it is in one error, so that an agent can repair it at once.
func Parse(data []byte) (*Suite, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields() // A condition with a wrong name would never fail.
	s := &Suite{}
	if err := decoder.Decode(s); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSuite, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: there is more after the end of the test", ErrSuite)
	}
	if wrong := s.wrong(); len(wrong) > 0 {
		return nil, fmt.Errorf("%w:\n- %s", ErrSuite, strings.Join(wrong, "\n- "))
	}
	return s, nil
}

var (
	skillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	taskName  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
)

func (s *Suite) wrong() (wrong []string) {
	say := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	if !skillName.MatchString(s.Skill) {
		say("skill: %q is not the name of a skill folder; the skills of plugins can't be tested yet", s.Skill)
	}
	if !filepath.IsAbs(s.Project) {
		say("project: needs the full path of a folder")
	}
	if text := strings.TrimSpace(s.Promise); text == "" || strings.Contains(text, "\n") {
		say("promise: needs one sentence that says what the skill is for")
	}
	if len(s.Tasks) == 0 && len(s.Requests) == 0 {
		say("there are neither tasks nor requests")
	}
	if n := len(s.Tasks); n > 0 && (n < leastTasks || n > mostTasks) {
		say("tasks: there are %d, and a test needs %d to %d; 8 are good", n, leastTasks, mostTasks)
	}
	asks, names := map[string]bool{}, map[string]bool{}
	ask := func(where, text string) {
		switch text = strings.TrimSpace(text); {
		case text == "":
			say("%s: ask is empty", where)
		case len(text) > mostText:
			say("%s: ask is too long", where)
		case asks[text]:
			say("%s: another one asks the same", where)
		case strings.HasPrefix(text, "/"):
			say("%s: ask starts with a slash, which is a command and no request", where)
		case s.Skill != "" && s.names(text):
			say("%s: ask names the skill, so the side without it would look for it", where)
		}
		asks[text] = true
	}
	for i := range s.Tasks {
		t := &s.Tasks[i]
		where := fmt.Sprintf("task %d (%s)", i+1, t.Name)
		if !taskName.MatchString(t.Name) || names[t.Name] {
			say("%s: name needs a short name of its own, of small letters, digits and dashes", where)
		}
		names[t.Name] = true
		ask(where, t.Ask)
		if len(t.Checks) == 0 {
			say("%s: there is no check", where)
		}
		for j := range t.Checks {
			if err := t.Checks[j].valid(); err != nil {
				say("%s, check %d: %v", where, j+1, err)
			}
		}
		for side, files := range map[string]Files{"right": t.Right, "wrong": t.Wrong} {
			if len(files) == 0 {
				say("%s: %s is missing: the files of such an answer", where, side)
			}
			for name, file := range files {
				if !isFileName(name) {
					say("%s: %s has %q, which is no file in the project", where, side, name)
				}
				if file != nil && file.isBad {
					say(`%s: %s has %q in another form than its whole text, null, {"replace": "old text", "with": "new text"} or a list of these`, where, side, name)
				}
			}
		}
	}
	return append(wrong, s.wrongRequests(ask)...)
}

func (s *Suite) wrongRequests(ask func(where, text string)) []string {
	if len(s.Requests) == 0 {
		return nil
	}
	if len(s.Requests) > mostRequests {
		return []string{fmt.Sprintf("requests: there are more than %d", mostRequests)}
	}
	requests := make([]verdict.Request, 0, len(s.Requests))
	for i := range s.Requests {
		ask(fmt.Sprintf("request %d", i+1), s.Requests[i].Ask)
		requests = append(requests, verdict.Request{Kind: s.Requests[i].Kind, Opened: []bool{false}})
	}
	if _, err := verdict.Openings(requests, 0); err != nil {
		return []string{"requests: it needs 6 of the kind named, 6 unnamed and 8 near; far ones are optional"}
	}
	return nil
}

// names says if a text has the name of the skill, also with spaces. A name of one common word is in many texts, so
// only one with several parts counts.
func (s *Suite) names(text string) bool {
	flat := func(text string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < '0' || r > '9')
		}), " ") + " "
	}
	name := flat(s.Skill)
	return strings.Count(name, " ") > 2 && strings.Contains(flat(text), name)
}

func isFileName(name string) bool {
	return name != "" && name != "." && filepath.IsLocal(name) && path.Clean(name) == name && !strings.Contains(name, `\`) &&
		!slices.Contains(strings.Split(name, "/"), ".git")
}

func (c *Check) valid() error {
	conditions := 0
	for _, isThere := range []bool{
		c.Is != nil, c.Has != "", c.Lacks != "", c.Matches != "", c.MatchesNot != "", c.Same, c.Gone, len(c.Only) > 0, c.MostAdded != nil,
	} {
		if isThere {
			conditions++
		}
	}
	switch {
	case conditions != 1:
		return errors.New("it needs exactly one of is, has, lacks, matches, matches_not, same, gone, only and most_added")
	case c.File != "" && !isFileName(c.File):
		return fmt.Errorf("%q is no file in the project", c.File)
	case c.File == "" && (c.Is != nil || c.Same || c.Gone):
		return errors.New("is, same and gone need a file")
	case c.File != "" && len(c.Only) > 0:
		return errors.New("only is about all files, so it has no file")
	case len(c.In) > 0 && (c.File != "" || len(c.Only) > 0):
		return errors.New("in is about the lines that the run adds, so it goes neither with file nor with only")
	case c.MostAdded != nil && *c.MostAdded < 0:
		return errors.New("most_added is below zero")
	case c.Most != nil && c.Has == "" && c.Matches == "":
		return errors.New("most needs has or matches beside it")
	case c.Most != nil && *c.Most < 0:
		return errors.New("most is below zero")
	}
	for _, place := range c.In {
		if _, err := path.Match(place, ""); err != nil || !isFileName(strings.TrimSuffix(place, "/")) {
			return fmt.Errorf(`in: %q is neither a file, such as "*_test.go", nor a folder, such as "tests/"`, place)
		}
		if strings.Contains(place, "**") {
			return fmt.Errorf(`in: %q has a **, which is not known here; a name without a slash, such as "*_test.go", is in any folder`, place)
		}
		if strings.HasSuffix(place, "/") && strings.Contains(place, "*") {
			return fmt.Errorf("in: a folder has its full name, so %q can't have a *", place)
		}
	}
	for _, pattern := range []string{c.Matches, c.MatchesNot} {
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("the pattern is not valid: %w", err)
		}
	}
	return nil
}
