// Package agentsetup reads what the user set up for their coding agents: skills, MCP servers and
// the rules in the instruction files. It can switch one of them off, and on again. It is the only
// code of Continua that writes in the files of an agent.
//
// ReplaceAll writes the text of skills that the user's agent repaired, after the user has seen it.
//
// An Edit is one small change of one file. It is made in the text, so that comments, order and the
// form of the file stay, and then the old and the new file are read and compared: nothing but the
// one entry may be different. It deletes no skill, no server and no file of the user, and it
// changes no hook, no permission rule and no script.
package agentsetup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	// ErrChanged reports that the file is not any more as it was, so the change does not fit.
	ErrChanged = errors.New("the file was changed since")
	// ErrLater reports that a later change of the same files has to be undone first.
	ErrLater = errors.New("a later change has the same files")
	// ErrUnknownForm reports a file that this package cannot change safely.
	ErrUnknownForm = errors.New("the file has a form that Continua does not change")
	// ErrAlready reports that it is switched off already.
	ErrAlready = errors.New("it is off already")
	// ErrOutside reports a file of a project that is a link to another place.
	ErrOutside = errors.New("the file is a link to another place")
	// ErrInside reports a rule that is a part of another one, which is out of the file now.
	ErrInside = errors.New("it is a part of a rule that is off")
)

// Form is what an Edit does.
type Form string

// The forms.
const (
	// SetMember gives a key of a JSON file a value, and AddElement adds a value to a list in it.
	SetMember  Form = "set_member"
	AddElement Form = "add_element"
	// StopServer and DropSkill are for config.toml of Codex.
	StopServer Form = "stop_server"
	DropSkill  Form = "drop_skill"
	// CutLines takes lines out of an instruction file.
	CutLines Form = "cut_lines"
	// AddLines writes an advice into an instruction file.
	AddLines Form = "add_lines"
	// ReplaceFiles writes several files, or none.
	ReplaceFiles Form = "replace_files"
	// ShareSkills puts links to skills into the folder of the agents that miss them.
	ShareSkills Form = "share_skills"
)

// Edit is one change of a file, with all that it takes to undo it.
type Edit struct {
	Form Form   `json:"form"`
	File string `json:"file"`
	// Project is the folder that the file has to be in, or "" for a file of the user.
	Project string `json:"project,omitempty"`
	// Path leads to the entry in a JSON file.
	Path []string `json:"path,omitempty"`
	// Value is what the entry gets, or the name of the server or the path of the skill.
	Value any `json:"value,omitempty"`
	// Lines is what goes away, and Before and After are the lines around it. For AddLines it is what
	// comes in, and Before what Continua wrote above it.
	Lines  string `json:"lines,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Copies is how many times the same lines were still in the file after the change.
	Copies int `json:"copies,omitempty"`

	// Files are those of ReplaceFiles. File is then the one to name.
	Files []Replacement `json:"files,omitempty"`
	// Links are those of ShareSkills, which can have new Files too.
	Links []SkillLink `json:"links,omitempty"`
	// Made are the folders that came with them, the outer one first.
	Made []string `json:"made,omitempty"`

	// Old is what the entry had, Known how many keys of the path were there, and IsNew is true when
	// there was no file. Apply sets them.
	Old   json.RawMessage `json:"old,omitempty"`
	Known int             `json:"known,omitempty"`
	IsNew bool            `json:"is_new,omitempty"`
}

const (
	maxFile = 16 << 20
	newMode = 0o600
)

// Apply makes the change, and keeps in e what it takes to undo it.
func (e *Edit) Apply() error {
	if e.Form == ShareSkills {
		return e.shareSkills()
	}
	if e.Form == ReplaceFiles {
		if err := e.Try(); err != nil {
			return err
		}
		return ReplaceAll(e.Files)
	}
	return e.rewrite(func(data []byte, isNew bool) (changed []byte, err error) {
		e.IsNew = isNew
		return e.do(data)
	})
}

// Try is Apply that writes nothing.
func (e *Edit) Try() error {
	switch e.Form {
	case ReplaceFiles:
		return e.tryFiles()
	case ShareSkills:
		return e.tryLinks()
	}
	data, isNew, _, err := e.read()
	if err != nil {
		return err
	}
	e.IsNew = isNew
	_, err = e.do(data)
	return err
}

func (e *Edit) tryFiles() error {
	isDone := true
	for i := range e.Files {
		file := &e.Files[i]
		if file.IsDone() {
			continue
		}
		isDone = false
		if err := file.Try(); err != nil {
			return err
		}
	}
	if isDone {
		return ErrAlready
	}
	return nil
}

func (e *Edit) do(data []byte) (changed []byte, err error) {
	switch e.Form {
	case SetMember, AddElement:
		if len(data) == 0 {
			data = []byte("{}\n")
		}
		if !json.Valid(data) || data[skipSpace(data, 0)] != '{' {
			return nil, fmt.Errorf("%w: it is no JSON object", ErrUnknownForm)
		}
		if hasJSON(data, e.Path, e.Value, e.Form == AddElement) {
			return nil, ErrAlready
		}
		if e.Form == SetMember {
			changed, e.Old, e.Known, err = setJSON(data, e.Path, e.Value)
		} else {
			changed, e.Known, err = addJSON(data, e.Path, e.Value)
		}
		if err == nil && !json.Valid(changed) {
			err = ErrUnknownForm
		}
		return changed, err
	case StopServer:
		name, _ := e.Value.(string)
		changed, old, err := setServer(data, name, "false")
		if old == "false" {
			return nil, ErrAlready
		}
		if old != "" {
			e.Old = json.RawMessage(old)
		}
		return changed, err
	case DropSkill:
		path, _ := e.Value.(string)
		if isDropped(data, path) {
			return nil, ErrAlready
		}
		return dropSkill(data, path)
	case CutLines:
		text := string(data)
		at := e.placeOf(text)
		if at < 0 {
			return nil, ErrChanged
		}
		return []byte(e.cut(text, at)), nil
	case AddLines:
		text, err := e.addLines(string(data))
		return []byte(text), err
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownForm, e.Form)
}

// cut takes the lines at this place out of the text, and keeps so many lines around them that the
// place can be found again.
func (e *Edit) cut(text string, at int) string {
	above, below := text[:at], text[at+len(e.Lines):]
	before, after := strings.SplitAfter(above, "\n"), strings.SplitAfter(below, "\n")
	e.Before, e.After = lastText(before), firstText(after)
	for onlyAt(above+below, e.Before+e.After) < 0 && len(e.Before)+len(e.After) < len(above)+len(below) {
		e.Before = lastText(strings.SplitAfter(strings.TrimSuffix(above, e.Before), "\n")) + e.Before
		e.After += firstText(strings.SplitAfter(strings.TrimPrefix(below, e.After), "\n"))
	}
	e.Copies = copiesOf(above+below, e.Lines)
	return above + below
}

// copiesOf counts the places that have just these lines.
func copiesOf(text, lines string) (n int) {
	lines = strings.Trim(lines, "\r\n")
	for from := 0; lines != ""; {
		at := strings.Index(text[from:], lines)
		if at < 0 {
			break
		}
		at += from
		end := at + len(lines)
		if (at == 0 || text[at-1] == '\n') && (end == len(text) || text[end] == '\n' || text[end] == '\r') {
			n++
		}
		from = at + 1
	}
	return n
}

// onlyAt returns where a text is, or -1 when it is not there or more than one time.
func onlyAt(text, what string) int {
	at := strings.Index(text, what)
	if what == "" || at < 0 || strings.Contains(text[at+1:], what) {
		return -1
	}
	return at
}

// placeOf finds the lines between those around them.
func (e *Edit) placeOf(text string) int {
	whole := e.Before + e.Lines + e.After
	at := strings.Index(text, whole)
	if e.Lines == "" || at < 0 || strings.Contains(text[at+1:], whole) {
		return -1
	}
	return at + len(e.Before)
}

// Undo takes the change back. later has the changes of the same file that were made after this one
// and that are still there: each one says how the file was before it, so they get what they need to be
// undone after this one. The caller has to store them again.
//
// It works too when the user changed something else in the file since, and changes nothing when the
// entry is not there any more.
func (e *Edit) Undo(later ...*Edit) error {
	if e.Form == ShareSkills {
		return e.unshareSkills(later)
	}
	if e.Form == ReplaceFiles {
		if slices.ContainsFunc(later, func(other *Edit) bool { return other.Form == ReplaceFiles }) {
			return ErrLater
		}
		back := make([]Replacement, len(e.Files))
		for i := range e.Files {
			back[i] = e.Files[i].Back()
			if _, err := os.Lstat(back[i].File); errors.Is(err, fs.ErrNotExist) {
				back[i].Before = nil // The user deleted it, so its old text overwrites nothing.
			}
		}
		return ReplaceAll(back)
	}
	if _, err := os.Lstat(e.File); errors.Is(err, fs.ErrNotExist) && e.Form != CutLines {
		return nil // Without the file, nothing is switched off in it.
	}
	return e.rewrite(func(data []byte, _ bool) ([]byte, error) {
		if e.Form == CutLines {
			return e.putBack(string(data), slices.DeleteFunc(slices.Clone(later), func(other *Edit) bool { return other.Form != CutLines }))
		}
		if e.Form == AddLines {
			return []byte(e.takeLines(string(data), later)), nil
		}
		if len(later) > 0 {
			if changed := e.undoBelow(data, later); changed != nil {
				return changed, nil
			}
		}
		return e.undo(data)
	})
}

// undoBelow takes the later changes back, then this one, and makes the later ones again. It returns
// nil when that does not work.
func (e *Edit) undoBelow(data []byte, later []*Edit) []byte {
	again := make([]*Edit, 0, len(later))
	for _, other := range slices.Backward(later) {
		before, err := other.undo(data)
		if err != nil {
			return nil
		}
		if !bytes.Equal(before, data) { // Else the user took it back in the file.
			data, again = before, append(again, other)
		}
	}
	data, err := e.undo(data)
	if err != nil {
		return nil
	}
	isNew := e.IsNew
	redone := make([]Edit, len(again))
	for i := range again {
		redone[i] = *again[i]
	}
	for i := range slices.Backward(redone) {
		one := &redone[i]
		one.Old, one.Known = nil, 0
		one.IsNew, isNew = isNew || one.IsNew, false
		if data, err = one.do(data); err != nil {
			return nil
		}
	}
	for i := range again {
		*again[i] = redone[i]
	}
	return data
}

// IsUndone is true when the file is as if the change was not there: the user took it back in the file.
func (e *Edit) IsUndone() bool {
	now := *e
	if e.Form == ShareSkills {
		return e.isUnshared()
	}
	if e.Form == ReplaceFiles {
		return !slices.ContainsFunc(e.Files, func(file Replacement) bool { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			back := file.Back()
			return !back.IsDone()
		})
	}
	if e.Form != CutLines {
		return now.Try() == nil
	}
	data, _, _, err := now.read()
	return err == nil && copiesOf(string(data), e.Lines) > e.Copies
}

// putBack puts the lines back. The later cuts of the file come back before that and go again after
// it, because the lines around a place change with each of them.
func (e *Edit) putBack(text string, later []*Edit) ([]byte, error) {
	type cut struct {
		edit     *Edit
		from, to int
	}
	var cuts []cut
	var lost []*Edit
	now := text
	for _, one := range slices.Backward(append([]*Edit{e}, later...)) {
		at, lines, err := one.placeBack(text)
		if one == e && (err != nil || lines == "") {
			return []byte(now), err
		}
		if err != nil {
			lost = append(lost, one) // It has no place now.
			continue
		}
		if lines == "" {
			continue // The user put it back.
		}
		text = text[:at] + lines + text[at:]
		for i := range cuts {
			c := &cuts[i]
			isPart := at < c.to || at == c.to && widthOf(indentOf(lines)) > widthOf(indentOf(text[c.from:]))
			switch {
			case at <= c.from:
				c.from, c.to = c.from+len(lines), c.to+len(lines)
			case isPart && one == e:
				return nil, ErrInside
			case isPart:
				c.to += len(lines)
			}
		}
		cuts = append(cuts, cut{one, at, at + len(lines)})
	}
	redone := make([]Edit, len(cuts))
	for i := range slices.Backward(cuts[:len(cuts)-1]) { // The last one is e. The others go in their old order.
		redone[i] = *cuts[i].edit
		from, to := cuts[i].from, cuts[i].to
		redone[i].Lines = text[from:to]
		text = redone[i].cut(text, from)
		for j := range cuts[:i] {
			c := &cuts[j]
			switch {
			case from < c.from:
				c.from, c.to = c.from-(to-from), c.to-(to-from)
			case from < c.to:
				c.to -= to - from
			}
		}
	}
	for i := range cuts[:len(cuts)-1] {
		*cuts[i].edit = redone[i]
	}
	for _, one := range lost { // What came back can have the same lines.
		one.Copies += copiesOf(text, one.Lines) - copiesOf(now, one.Lines)
	}
	return []byte(text), nil
}

func (e *Edit) undo(data []byte) ([]byte, error) {
	switch e.Form {
	case SetMember:
		return e.undoMember(data)
	case AddElement:
		if !json.Valid(data) {
			return nil, ErrUnknownForm
		}
		return takeJSON(data, e.Path, e.Value, e.Known), nil
	case StopServer:
		name, _ := e.Value.(string)
		changed, now, err := setServer(data, name, string(e.Old))
		if now != "false" {
			return data, nil // The user has it on again, or took it out.
		}
		return changed, err
	case DropSkill:
		path, _ := e.Value.(string)
		return keepSkill(data, path)
	}
	return nil, fmt.Errorf("%w: %q", ErrUnknownForm, e.Form)
}

func (e *Edit) undoMember(data []byte) ([]byte, error) {
	if !json.Valid(data) || data[skipSpace(data, 0)] != '{' {
		return nil, ErrUnknownForm
	}
	at, known := place(data, e.Path)
	if known < len(e.Path) || !sameJSON(data[at:endOf(data, at)], e.Value) {
		return data, nil // The user gave it another value.
	}
	if e.Old == nil {
		return removeJSON(data, e.Path, e.Known), nil
	}
	return splice(data, at, endOf(data, at), string(e.Old)), nil
}

// firstText returns the lines up to the first one that is not empty.
func firstText(lines []string) string {
	for i, line := range lines {
		if strings.TrimSpace(line) != "" {
			return strings.Join(lines[:i+1], "")
		}
	}
	return strings.Join(lines, "")
}

// lastText returns the lines from the last one on that is not empty.
func lastText(lines []string) string {
	for i, line := range slices.Backward(lines) {
		if strings.TrimSpace(line) != "" {
			return strings.Join(lines[i:], "")
		}
	}
	return strings.Join(lines, "")
}

// placeAfter moves a place for a rule behind all that belongs to the rule or the paragraph above it.
func placeAfter(text string, at, width int) int {
	lines := strings.SplitAfter(text, "\n")
	hidden := hiddenIn(lines)
	n := strings.Count(text[:at], "\n")
	for i := range n {
		if m := pointLine.FindStringSubmatch(lines[i]); len(m) > 0 && !hidden[i] && widthOf(m[1]) >= width {
			n = max(n, pointEnd(lines, i, widthOf(m[1])))
		}
	}
	for n < len(lines) && (hidden[n] || strings.TrimSpace(lines[n]) != "" && !noText.MatchString(lines[n])) {
		n++
	}
	return max(at, len(strings.Join(lines[:n], "")))
}

// placeBack says where the lines were and what to write there: between the two lines around them, or
// else behind the first or before the second one, when there is only one such line. The lines are ""
// when they are there already.
func (e *Edit) placeBack(text string) (at int, lines string, err error) {
	if copiesOf(text, e.Lines) > e.Copies {
		return 0, "", nil
	}
	before, after := lastText(strings.SplitAfter(e.Before, "\n")), firstText(strings.SplitAfter(e.After, "\n"))
	at = -1
	places := [][2]string{{e.Before, e.After}, {before, after}, {e.Before, ""}, {before, ""}, {"", e.After}, {"", after}}
	if indentOf(e.Lines) != "" {
		places = places[:4] // Without the line above, it can be the part of another rule.
	}
	for _, around := range places {
		if found := onlyAt(text, around[0]+around[1]); found >= 0 && strings.TrimSpace(around[0]+around[1]) != "" {
			at = found + len(around[0])
			if around[1] == "" {
				at = placeAfter(text, at, widthOf(indentOf(e.Lines)))
			}
			break
		}
	}
	if at < 0 && strings.TrimSpace(e.Before+e.After+text) == "" {
		at = min(len(e.Before), len(text)) // There was nothing else in the file.
	}
	lines = e.Lines
	switch {
	case at < 0:
		return 0, "", ErrChanged
	case at > 0 && text[at-1] != '\n':
		if at < len(text) && text[at] != '\n' {
			return 0, "", ErrChanged
		}
		lines = "\n" + strings.Trim(lines, "\n") // The line before had no end.
	case at < len(text) && !strings.HasSuffix(lines, "\n"):
		lines += "\n" // It was the last line, and something is behind it now.
	}
	return at, lines, nil
}

// read returns the text of the file, and the file that a link leads to.
func (e *Edit) read() (data []byte, isNew bool, target string, err error) {
	target, err = filepath.EvalSymlinks(e.File)
	switch {
	case errors.Is(err, fs.ErrNotExist) && (e.Form == SetMember || e.Form == AddElement || e.Form == DropSkill || e.Form == AddLines):
		if _, err := os.Lstat(e.File); err == nil {
			return nil, false, "", fmt.Errorf("%w: it is a link to nothing", ErrUnknownForm)
		}
		folder, target, err := existing(filepath.Dir(e.File))
		if err != nil {
			return nil, false, "", err
		}
		return nil, true, e.File, e.inside(folder, target)
	case err != nil:
		return nil, false, "", err
	}
	if err := e.inside(e.File, target); err != nil {
		return nil, false, "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, false, "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFile {
		return nil, false, "", ErrUnknownForm
	}
	data, err = os.ReadFile(target) //nolint:gosec // G304: the path is one of the known files of an agent.
	if err == nil && !utf8.Valid(data) {
		err = fmt.Errorf("%w: it is no UTF-8", ErrUnknownForm) // An Edit is stored as JSON.
	}
	return data, false, target, err
}

// Target is the file that the change is in. When File is a link, it is the one that the link leads to.
func (e *Edit) Target() string {
	target, err := filepath.EvalSymlinks(e.File)
	if err != nil {
		return e.File // It is not there yet.
	}
	home, _ := os.UserHomeDir() //nolint:errcheck // Without one there is only the real path.
	for _, folder := range []string{e.Project, home} {
		if folder == "" {
			continue
		}
		// The person knows the folder by its own name, also when that is a link.
		if named, err := filepath.EvalSymlinks(folder); err == nil {
			if path, err := filepath.Rel(named, target); err == nil && filepath.IsLocal(path) {
				return filepath.Join(folder, path)
			}
		}
	}
	return target
}

// existing returns the nearest folder that is there, and its real path.
func existing(folder string) (nearest, target string, err error) {
	for {
		target, err := filepath.EvalSymlinks(folder)
		if err == nil || !errors.Is(err, fs.ErrNotExist) || filepath.Dir(folder) == folder {
			return folder, target, err
		}
		folder = filepath.Dir(folder)
	}
}

// inside reports ErrOutside for a file of a project that a link takes to another place. A repository
// of somebody else can have a link to any file of the user. Settings have to be where they are named;
// an instruction file can be another name of one in the same project.
func (e *Edit) inside(file, target string) error {
	if e.Project == "" {
		return nil
	}
	project, err := filepath.EvalSymlinks(e.Project)
	if err != nil {
		return err
	}
	named, err := filepath.Rel(e.Project, file)
	if err != nil {
		return err
	}
	path, err := filepath.Rel(project, target)
	if err != nil || !filepath.IsLocal(path) || e.Form != CutLines && e.Form != AddLines && path != named {
		return ErrOutside
	}
	return nil
}

// rewrite changes the file in one step: a reader sees the old text or the new one.
func (e *Edit) rewrite(change func(data []byte, isNew bool) ([]byte, error)) error {
	data, isNew, target, err := e.read()
	if err != nil {
		return err
	}
	changed, err := change(data, isNew)
	if err != nil || bytes.Equal(changed, data) {
		return err
	}
	if left := strings.TrimSpace(string(changed)); e.IsNew && !isNew && (left == "{}" || left == "") {
		return os.Remove(target) // Apply made it, and nobody else put something in it.
	}
	mode := fs.FileMode(newMode)
	if isNew {
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return err
		}
	} else if info, err := os.Stat(target); err == nil {
		if mode = info.Mode().Perm(); mode&0o200 == 0 {
			return &fs.PathError{Op: "write", Path: target, Err: fs.ErrPermission}
		}
	}
	return replaceFile(target, changed, mode, func() error {
		if now, err := readAgain(target); err != nil || !bytes.Equal(now, data) {
			return errors.Join(ErrChanged, err)
		}
		return nil
	})
}

// replaceFile writes a new file and gives it the name of the old one, when that is still as it was.
func replaceFile(target string, data []byte, mode fs.FileMode, isSame func() error) (err error) {
	file, err := os.CreateTemp(filepath.Dir(target), ".continua-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Chmod(mode), file.Sync(), file.Close()); err != nil {
		return err
	}
	if err := isSame(); err != nil {
		return err
	}
	return os.Rename(file.Name(), target)
}

func readAgain(target string) ([]byte, error) {
	file, err := os.Open(target) //nolint:gosec // G304: rewrite has read it before.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	return data, errors.Join(err, file.Close())
}
