package skillsuite

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

// outcome is what a run made of the project. Everything in it was read without running anything, because an agent can
// change the settings of Git in its copy, and Git would then start its programs.
type outcome struct {
	// changed has the new text of each file that the run changed or made.
	changed map[string]string
	// unread are those of them that have no text here: too large, a link out of the copy, or closed by the run.
	unread map[string]bool
	gone   map[string]bool
	// start is the text of a file before the run.
	start func(name string) (text string, isThere bool)
	// had says if a file was there, also one that is too large to read.
	had func(name string) bool
}

// answer is an outcome that nobody has to run for.
func answer(files map[string]*string, project string) *outcome {
	start, had := startOf(project), func(name string) bool {
		info, err := os.Lstat(filepath.Join(project, filepath.FromSlash(name)))
		return err == nil && !info.IsDir()
	}
	o := &outcome{changed: map[string]string{}, gone: map[string]bool{}, start: start, had: had}
	for name, text := range files {
		before, wasThere := start(name)
		switch {
		case text == nil:
			o.gone[name] = had(name)
		case !wasThere || before != *text:
			o.changed[name] = *text
		}
	}
	return o
}

func (o *outcome) text(name string) (string, bool) {
	if o.gone[name] {
		return "", false
	}
	if text, isThere := o.changed[name]; isThere {
		return text, true
	}
	return o.start(name)
}

// added are the lines of a file that it did not have before, or did not have as often.
func (o *outcome) added(name string) (lines []string) {
	before := map[string]int{}
	if text, isThere := o.start(name); isThere {
		for line := range strings.Lines(text) {
			before[strings.TrimRight(line, "\r\n")]++
		}
	}
	for line := range strings.Lines(o.changed[name]) {
		line = strings.TrimRight(line, "\r\n")
		before[line]--
		if before[line] < 0 {
			lines = append(lines, line)
		}
	}
	return lines
}

// grade returns the first check that does not hold, in words, or nothing when all do.
func (t *Task) grade(o *outcome) (failed string) {
	failed, _ = t.firstFailed(o)
	return failed
}

// firstFailed is grade with the place of the check, from 1.
func (t *Task) firstFailed(o *outcome) (failed string, place int) {
	for i := range t.Checks {
		if why := t.Checks[i].look(o); why != "" {
			return why, i + 1
		}
	}
	return "", 0
}

func (c *Check) look(o *outcome) (failed string) {
	where := c.File
	if where == "" {
		where = "what the run added" + c.inWords()
	}
	if c.Gone {
		_, isChanged := o.changed[c.File]
		return unless(o.gone[c.File] || !isChanged && !o.had(c.File), "%s is still there", where)
	}
	text, isThere := o.text(c.File)
	texts := []string{text}
	if c.File == "" {
		texts, isThere = o.addedIn(c), true
	} else if c.MostAdded != nil {
		texts[0] = strings.Join(o.added(c.File), "\n")
	}
	if c.Same {
		_, isChanged := o.changed[c.File]
		return unless(!isChanged && !o.gone[c.File], "%s is not as it was", where)
	}
	if len(c.Only) > 0 {
		return c.onlyIn(o)
	}
	if !isThere {
		return where + " is not there"
	}
	if why := c.unread(o); why != "" {
		return why
	}
	if c.Most != nil {
		n := 0
		for _, text := range texts {
			if c.Matches != "" {
				n += count(c.Matches, text)
			} else {
				n += strings.Count(text, c.Has)
			}
		}
		return unless(n <= *c.Most, "%s has %s %d times", where, c.wanted(), n)
	}
	switch {
	case c.Is != nil:
		return unless(strings.TrimSpace(text) == strings.TrimSpace(*c.Is), "%s has another text", where)
	case c.Has != "":
		return unless(slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, c.Has) }), "%s does not have %q", where, c.Has)
	case c.Lacks != "":
		return unless(!slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(text, c.Lacks) }), "%s has %q", where, c.Lacks)
	case c.Matches != "":
		return unless(slices.ContainsFunc(texts, func(text string) bool { return matches(c.Matches, text) }), "%s does not match %s", where, c.Matches)
	case c.MatchesNot != "":
		return unless(!slices.ContainsFunc(texts, func(text string) bool { return matches(c.MatchesNot, text) }), "%s matches %s", where, c.MatchesNot)
	default:
		n := 0
		for line := range strings.Lines(strings.Join(texts, "\n")) {
			if strings.TrimSpace(line) != "" {
				n++
			}
		}
		return unless(n <= *c.MostAdded, "%s has %d new lines", where, n)
	}
}

// unread fails a check about a text that nobody can read here: it must not hold only because nothing was found.
func (c *Check) unread(o *outcome) string {
	const why = " can't be read: it is too large, a link out of the project, or closed"
	if c.File != "" {
		return unless(!o.unread[c.File], "%s"+why, c.File)
	}
	if c.Most == nil && (c.Has != "" || c.Matches != "") { // Another file can have it.
		return ""
	}
	for _, name := range sorted(o.unread) {
		if c.isIn(name) {
			return name + why
		}
	}
	return ""
}

// addedIn has the added lines of each file that the check is about. The files stay apart, so that no pattern goes from
// one into the next.
func (o *outcome) addedIn(c *Check) []string {
	texts := []string{}
	for name := range o.changed {
		if c.isIn(name) {
			texts = append(texts, strings.Join(o.added(name), "\n"))
		}
	}
	if len(texts) == 0 {
		return []string{""}
	}
	return texts
}

func (c *Check) isIn(name string) bool {
	return len(c.In) == 0 || slices.ContainsFunc(c.In, func(place string) bool {
		if strings.HasSuffix(place, "/") {
			return strings.HasPrefix(name, place)
		}
		of := name
		if !strings.Contains(place, "/") {
			of = path.Base(name)
		}
		is, err := path.Match(place, of)
		return err == nil && is || name == place // Its own name can have brackets.
	})
}

func (c *Check) inWords() string {
	if len(c.In) == 0 {
		return ""
	}
	return " in " + strings.Join(c.In, ", ")
}

// wanted is what a check with has or matches looks for.
func (c *Check) wanted() string {
	if c.Has != "" {
		return strconv.Quote(c.Has)
	}
	return c.Matches
}

func count(pattern, text string) int {
	expression, err := regexp.Compile(pattern)
	if err != nil { // Parse has refused it.
		return 0
	}
	return len(expression.FindAllStringIndex(text, -1))
}

func matches(pattern, text string) bool {
	expression, err := regexp.Compile(pattern)
	return err == nil && expression.MatchString(text)
}

func unless(is bool, format string, args ...any) string {
	if is {
		return ""
	}
	return fmt.Sprintf(format, args...)
}

// onlyIn fails for a change outside of the named files and folders. A folder ends with a slash.
func (c *Check) onlyIn(o *outcome) string {
	names := make([]string, 0, len(o.changed)+len(o.gone))
	for name := range o.changed {
		names = append(names, name)
	}
	for name, isGone := range o.gone {
		if isGone {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if !slices.ContainsFunc(c.Only, func(place string) bool {
			return name == place || strings.HasSuffix(place, "/") && strings.HasPrefix(name, place)
		}) {
			return name + " was changed too"
		}
	}
	return ""
}

// startOf reads the files of a project as they were before any run.
func startOf(project string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		root, err := os.OpenRoot(project)
		if err != nil {
			return "", false
		}
		defer func() { _ = root.Close() }()
		text, err := readIn(root, name)
		return text, err == nil
	}
}

// readIn reads a file, but never through a link that leads out of the folder: an agent can make one to a file of the
// person.
func readIn(root *os.Root, name string) (string, error) {
	info, err := root.Stat(filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() { // Opening a pipe would wait for ever.
		return "", errors.New("not a file")
	}
	file, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	text, err := io.ReadAll(io.LimitReader(file, mostFile+1))
	if err != nil || len(text) > mostFile {
		return "", errors.Join(err, errors.New("too large"))
	}
	return string(text), nil
}

// filesOf lists the files in a copy, without those of Git and without the packages of the project.
func filesOf(folder string, packages ...string) (names map[string]bool, err error) {
	names = map[string]bool{}
	err = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		name, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			names[filepath.ToSlash(name)] = true
		} else if slices.Contains(packages, filepath.ToSlash(name)) {
			return fs.SkipDir
		}
		return nil
	})
	return names, err
}

// loosen gives the person back the right to read and delete the folders in a copy. Some programs take it away, such as
// Go in the folder of its modules.
func loosen(folder string) {
	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() && err == nil { // It comes here before its files are read.
			_ = os.Chmod(path, 0o700) //nolint:gosec // G302: a folder needs the x.
		}
		return nil
	})
}

// takeAway deletes a folder of copies.
func takeAway(folder string) error {
	loosen(folder)
	return os.RemoveAll(folder)
}

// leftovers are what programs leave behind, also in a project that does not ignore them. The last ones are of editors, for
// a file that is open.
var leftovers = regexp.MustCompile(`(^|/)(__pycache__|\.pytest_cache|\.mypy_cache|\.ruff_cache|node_modules|\.venv|\.DS_Store)(/|$)` +
	`|(^|/)(\.[^/]*\.sw[a-z]|\.#[^/]*|#[^/]*#|[^/]*~|4913)$`)

// outcomeOf compares a copy after its run with the project that it came from. before has the files that the copy had.
// packages are the folders that Fill put there. New files that the project ignores do not count, but for those that a check names.
func outcomeOf(ctx context.Context, project, folder string, before map[string]bool, packages []string, checks []Check) (*outcome, error) {
	loosen(folder)
	after, err := filesOf(folder, packages...)
	if err != nil {
		return nil, fmt.Errorf("read what the run made: %w", err)
	}
	was, err := os.OpenRoot(project)
	if err != nil {
		return nil, err
	}
	defer func() { _ = was.Close() }()
	is, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer func() { _ = is.Close() }()
	o := &outcome{
		changed: map[string]string{}, unread: map[string]bool{}, gone: map[string]bool{}, start: startOf(project),
		had: func(name string) bool { return before[name] },
	}
	made := []string{}
	for name := range after {
		if !before[name] {
			made = append(made, name)
		}
	}
	out, err := leftOut(ctx, project, made, checks)
	if err != nil {
		return nil, err
	}
	for name := range out {
		delete(after, name)
	}
	for name := range before {
		if !after[name] {
			o.gone[name] = true
		}
	}
	for name := range after {
		if before[name] && isSame(was, is, name) {
			continue
		}
		text, err := readIn(is, name)
		o.changed[name] = text
		isNamed := slices.ContainsFunc(checks, func(c Check) bool { return c.File == name })
		if err != nil && (isNamed || !isFolder(is, name)) {
			o.unread[name] = true
		}
	}
	return o, nil
}

// leftOut are those of the new files that do not count as changes: the project ignores them or a program left them
// behind, and no check names them.
func leftOut(ctx context.Context, project string, made []string, checks []Check) (map[string]bool, error) {
	out, err := skilltest.Ignored(ctx, rulesOf(project), made)
	if err != nil {
		return nil, err
	}
	for _, name := range made {
		if leftovers.MatchString(name) {
			out[name] = true
		}
	}
	for i := range checks {
		delete(out, checks[i].File)
	}
	return out, nil
}

func isSame(was, is *os.Root, name string) bool {
	old, err := was.Lstat(filepath.FromSlash(name))
	if err != nil {
		return false
	}
	now, err := is.Lstat(filepath.FromSlash(name))
	if err != nil || old.Mode().Type() != now.Mode().Type() {
		return false
	}
	if old.Mode()&fs.ModeSymlink != 0 {
		a, errA := was.Readlink(filepath.FromSlash(name))
		b, errB := is.Readlink(filepath.FromSlash(name))
		return errA == nil && errB == nil && a == b
	}
	if old.Size() != now.Size() {
		return false
	}
	a, err := was.Open(filepath.FromSlash(name))
	if err != nil {
		return false
	}
	defer func() { _ = a.Close() }()
	b, err := is.Open(filepath.FromSlash(name))
	if err != nil {
		return false
	}
	defer func() { _ = b.Close() }()
	one, two := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		n, errA := io.ReadFull(a, one)
		m, errB := io.ReadFull(b, two)
		if !bytes.Equal(one[:n], two[:m]) {
			return false
		}
		if errA != nil || errB != nil {
			return isEnd(errA) && isEnd(errB)
		}
	}
}

// isFolder is true for a link to a folder in the copy, which has no text of its own.
func isFolder(root *os.Root, name string) bool {
	info, err := root.Stat(filepath.FromSlash(name))
	return err == nil && info.IsDir()
}

func isEnd(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }
