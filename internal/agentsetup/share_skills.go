package agentsetup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/continua-ai/continua/internal/agentlog"
)

// SkillState is which agents of a project have a skill.
type SkillState string

// The states. Those with CanShare have a way to give the skill to all agents.
const (
	// SkillShared is for one folder that all agents read.
	SkillShared SkillState = "shared"
	// SkillAlone is for a skill that only one side has, and SkillCopied for two folders with the same files.
	SkillAlone  SkillState = "alone"
	SkillCopied SkillState = "copied"
	// SkillDiffers is for two folders with other files. The user picks one.
	SkillDiffers SkillState = "differs"
	// SkillStays is for one that Continua does not share, see SkillStay.
	SkillStays SkillState = "stays"
)

// SkillStay is why a skill stays with its agent.
type SkillStay string

// The reasons.
const (
	// StayCommands is for a text with commands that Claude Code runs before the agent reads it.
	StayCommands SkillStay = "commands"
	// StayGuard is for hooks and forbidden tools: another agent would run the skill without this protection.
	StayGuard SkillStay = "guard"
	// StaySubagent is for one that runs in a subagent of Claude Code.
	StaySubagent SkillStay = "subagent"
	// StayArguments is for a text with places that only Claude Code fills.
	StayArguments SkillStay = "arguments"
	// StayHead is for one without a name or a description, which Codex does not read.
	StayHead SkillStay = "head"
	// StayOnlyUser is for one that the agent may not start itself, when the other agent would not know that.
	StayOnlyUser SkillStay = "only_user"
	// StayTaken is for a place that has something else, StayName for another skill of the same name, and StayLink for a
	// folder that a link takes out of the project.
	StayTaken SkillStay = "taken"
	StayName  SkillStay = "same_name"
	StayLink  SkillStay = "link"
	// StayByHand is for two folders of which none can go, because Continua could not bring it back.
	StayByHand SkillStay = "by_hand"
)

// ProjectSkill is a skill of a project, by the name of its folder.
type ProjectSkill struct {
	Name        string
	Description string
	State       SkillState
	Stay        SkillStay
	// InClaude and InShared say which side has it: Claude Code reads .claude/skills, and the others .agents/skills.
	InClaude, InShared bool
	// OnlyUser is true when Codex needs one more file, so that it does not start the skill itself.
	OnlyUser bool

	claude, shared *sharedFolder
}

// Texts returns the SKILL.md of both sides, for one that differs.
func (s *ProjectSkill) Texts() (claude, shared string) { return s.claude.text, s.shared.text }

// CanShare reports whether Continua can give it to all agents.
func (s *ProjectSkill) CanShare() bool {
	return s.State == SkillAlone || s.State == SkillCopied || s.State == SkillDiffers
}

// CanTake reports whether the one of this side can stay for both, so that the other folder goes for a link.
func (s *ProjectSkill) CanTake(pick Pick) bool {
	one := s.shared
	if pick == PickShared {
		one = s.claude
	}
	return one != nil && one.canGo
}

// sharedFolder is a folder with a skill.
type sharedFolder struct {
	path string
	info fs.FileInfo
	text string
	head skillHead
	// files are all of them, only when canGo is true: then Continua can bring the folder back.
	files []FileCopy
	canGo bool
}

type skillHead struct {
	Name        string    `yaml:"name"`
	Description string    `yaml:"description"`
	OnlyUser    bool      `yaml:"disable-model-invocation"`
	Context     string    `yaml:"context"`
	Hooks       yaml.Node `yaml:"hooks"`
	Forbidden   yaml.Node `yaml:"disallowed-tools"`
	Arguments   yaml.Node `yaml:"arguments"`
}

// FileCopy is a file of a folder that went away.
type FileCopy struct {
	// Path is from the folder, with slashes.
	Path string      `json:"path"`
	Text string      `json:"text"`
	Mode fs.FileMode `json:"mode"`
}

// SkillLink is a link in the place of a skill, to the folder that all agents read.
type SkillLink struct {
	// Path is where the link stands, and Target what it says.
	Path   string `json:"path"`
	Target string `json:"target"`
	// Files are those of the folder that stood there before, or none.
	Files []FileCopy `json:"files,omitempty"`
}

const (
	claudeSkills = ".claude/skills"
	sharedSkills = ".agents/skills"
	policyFile   = "agents/openai.yaml"
	// onlyUserPolicy is what says to Codex the same as `disable-model-invocation: true`.
	onlyUserPolicy = "policy:\n  allow_implicit_invocation: false\n"
	mostSkillFiles = 200
	mostSkillBytes = 1 << 20
)

var (
	// runsCommands finds what Claude Code runs before it shows the text to the agent.
	runsCommands = regexp.MustCompile("(?m)(^|\\s)!`[^`]+`|^\\s*```+!")
	fillsIn      = regexp.MustCompile(`\$ARGUMENTS\b|\$\{CLAUDE_\w+\}`)
)

// ProjectSkills are the skills of a project, for all its agents.
type ProjectSkills struct {
	Skills []ProjectSkill
	// Token is another one when a file of a skill changed.
	Token string

	project string
}

// ReadProjectSkills compares the skills of the agents of a project. OpenCode reads both folders, so for it alone only
// Claude Code can miss one.
func ReadProjectSkills(project string, agents []agentlog.Agent) *ProjectSkills {
	all := &ProjectSkills{project: project}
	inClaude, inShared := foldersIn(project, claudeSkills), foldersIn(project, sharedSkills)
	names := map[string]bool{}
	for name := range inClaude {
		names[name] = true
	}
	for name := range inShared {
		names[name] = true
	}
	needsShared := slices.Contains(agents, agentlog.Codex) || slices.Contains(agents, agentlog.Antigravity)
	sum := sha256.New()
	for _, name := range sortedKeys(names) {
		skill := ProjectSkill{Name: name, claude: inClaude[name], shared: inShared[name]}
		if skill.claude != nil && skill.shared != nil { // Only one of two folders can go.
			skill.claude.copyFiles()
			skill.shared.copyFiles()
		}
		skill.InClaude, skill.InShared = skill.claude != nil, skill.shared != nil
		skill.Description = cmp.Or(skill.claude, skill.shared).head.Description
		skill.settle(project, needsShared, inClaude, inShared)
		all.Skills = append(all.Skills, skill)
		fmt.Fprintf(sum, "%s\x00%s\x00%s\x00", name, skill.State, skill.Stay)
		for _, one := range []*sharedFolder{skill.claude, skill.shared} {
			if one != nil {
				fmt.Fprintf(sum, "%s\x00%s\x00%v\x00", one.path, one.text, one.files)
			}
		}
	}
	all.Token = hex.EncodeToString(sum.Sum(nil)[:12])
	return all
}

func (s *ProjectSkill) settle(project string, needsShared bool, inClaude, inShared map[string]*sharedFolder) {
	s.State = SkillStays
	switch {
	case s.claude != nil && s.shared != nil && os.SameFile(s.claude.info, s.shared.info), s.shared == nil && !needsShared:
		s.State = SkillShared
	case s.claude != nil && s.shared != nil:
		s.Stay = cmp.Or(s.claude.stay(), s.shared.stay())
		switch {
		case s.Stay != "":
		case !s.claude.canGo && !s.shared.canGo:
			s.Stay = StayByHand
		case slices.Equal(s.claude.files, s.shared.files) && s.claude.canGo && s.shared.canGo:
			s.State = SkillCopied
		default:
			s.State = SkillDiffers
		}
	default:
		one, others, place := s.claude, inShared, sharedSkills
		if one == nil {
			one, others, place = s.shared, inClaude, claudeSkills
		}
		s.OnlyUser = s.claude != nil && one.head.OnlyUser && !onlyUserStarts(one.path)
		_, err := os.Lstat(filepath.Join(project, filepath.FromSlash(place), s.Name))
		_, policyErr := os.Lstat(filepath.Join(one.path, filepath.FromSlash(policyFile)))
		switch {
		case one.stay() != "":
			s.Stay = one.stay()
		case !errors.Is(err, fs.ErrNotExist):
			s.Stay = StayTaken
		case hasName(others, one.head.Name):
			s.Stay = StayName
		case !IsInside(project, one.path) || !canHold(project, place):
			s.Stay = StayLink
		case s.OnlyUser && !errors.Is(policyErr, fs.ErrNotExist), s.claude == nil && onlyUserStarts(one.path) && !one.head.OnlyUser:
			s.Stay = StayOnlyUser
		default:
			s.State = SkillAlone
		}
	}
	if s.State == SkillDiffers || s.State == SkillCopied {
		if !IsInside(project, s.claude.path) || !IsInside(project, s.shared.path) {
			s.State, s.Stay = SkillStays, StayLink
		} else if s.claude.head.OnlyUser != onlyUserStarts(s.shared.path) || s.claude.head.OnlyUser != s.shared.head.OnlyUser {
			// One of the agents would start it itself from then on, or could not any more.
			s.State, s.Stay = SkillStays, StayOnlyUser
		}
	}
}

func hasName(folders map[string]*sharedFolder, name string) bool {
	for _, one := range folders {
		if one.head.Name == name {
			return true
		}
	}
	return false
}

// canHold reports whether a new entry of the folder is in the project.
func canHold(project, place string) bool {
	nearest, _, err := existing(filepath.Join(project, filepath.FromSlash(place)))
	return err == nil && IsInside(project, nearest)
}

// stay is why the text of the skill works only with one agent.
func (f *sharedFolder) stay() SkillStay {
	switch {
	case !f.head.Hooks.IsZero(), !f.head.Forbidden.IsZero():
		return StayGuard
	case f.head.Context == "fork":
		return StaySubagent
	case runsCommands.MatchString(f.text):
		return StayCommands
	case fillsIn.MatchString(f.text), !f.head.Arguments.IsZero():
		return StayArguments
	case f.head.Name == "" || f.head.Description == "":
		return StayHead
	}
	return ""
}

func foldersIn(project, place string) map[string]*sharedFolder {
	folder := filepath.Join(project, filepath.FromSlash(place))
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	found := map[string]*sharedFolder{}
	for _, entry := range entries {
		path := filepath.Join(folder, entry.Name())
		text := textAt(filepath.Join(path, "SKILL.md"))
		info, err := os.Stat(path)
		if err != nil || text == nil || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		one := &sharedFolder{path: path, info: info, text: string(text)}
		matter, _ := frontMatter(text)
		if yaml.Unmarshal(matter, &one.head) != nil {
			one.head = skillHead{} // Codex does not read it either.
		}
		found[entry.Name()] = one
	}
	return found
}

// copyFiles sets canGo. A link can't go, because the folder is somewhere else.
func (f *sharedFolder) copyFiles() {
	if info, err := os.Lstat(f.path); err == nil && info.IsDir() {
		f.files, f.canGo = copyFolder(f.path)
	}
}

// copyFolder returns all files of a folder, or false when Continua could not bring it back: with a link, a picture, a
// key, or too much in it.
func copyFolder(folder string) (files []FileCopy, isWhole bool) {
	size := 0
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += int(min(info.Size(), mostSkillBytes+1))
		if !info.Mode().IsRegular() || size > mostSkillBytes || len(files) == mostSkillFiles {
			return errCantCopy
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: a file of the project.
		if err != nil {
			return err
		}
		if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 || countSecrets(string(text)) > 0 {
			return errCantCopy
		}
		rel, err := filepath.Rel(folder, path)
		files = append(files, FileCopy{Path: filepath.ToSlash(rel), Text: string(text), Mode: info.Mode().Perm()})
		return err
	})
	if err != nil {
		return nil, false
	}
	return files, true
}

var errCantCopy = errors.New("continua could not bring this folder back")

// Share returns the change that gives these skills to all agents: a link in the folder that misses one. Of a skill
// that differs, the pick stays. The files of a skill never move, so what they name is still there.
func (all *ProjectSkills) Share(names []string, picks map[string]Pick) (*Edit, error) {
	edit := &Edit{Form: ShareSkills, File: filepath.Join(all.project, filepath.FromSlash(sharedSkills)), Project: all.project}
	for i := range all.Skills {
		skill := &all.Skills[i]
		if !slices.Contains(names, skill.Name) {
			continue
		}
		if !skill.CanShare() {
			return nil, ErrCantShare
		}
		link := SkillLink{}
		stays := skill.claude
		switch {
		case skill.claude == nil:
			stays, link.Path = skill.shared, filepath.Join(all.project, filepath.FromSlash(claudeSkills), skill.Name)
		case skill.shared == nil:
			link.Path = filepath.Join(all.project, filepath.FromSlash(sharedSkills), skill.Name)
		default:
			pick := picks[skill.Name]
			if skill.State == SkillCopied {
				pick = PickShared
			}
			if pick != PickClaude && pick != PickShared || !skill.CanTake(pick) {
				return nil, ErrCantShare
			}
			goes := skill.shared
			if pick == PickShared {
				stays, goes = skill.shared, skill.claude
			}
			link.Path, link.Files = goes.path, goes.files
		}
		var err error
		if link.Target, err = linkTo(link.Path, stays.path); err != nil {
			return nil, err
		}
		edit.Links = append(edit.Links, link)
		if skill.OnlyUser {
			policy := onlyUserPolicy
			edit.Files = append(edit.Files, Replacement{File: filepath.Join(stays.path, filepath.FromSlash(policyFile)), Project: all.project, After: &policy})
		}
	}
	if len(edit.Links) == 0 || len(edit.Links) != len(names) {
		return nil, ErrCantShare
	}
	return edit, nil
}

// linkTo is the way from a link to its target. The folder of the link can be behind another link.
func linkTo(link, target string) (string, error) {
	nearest, resolved, err := existing(filepath.Dir(link))
	if err != nil {
		return "", err
	}
	rest, err := filepath.Rel(nearest, filepath.Dir(link))
	if err != nil {
		return "", err
	}
	if target, err = filepath.EvalSymlinks(target); err != nil {
		return "", err
	}
	return filepath.Rel(filepath.Join(resolved, rest), target)
}

func (l *SkillLink) isDone() bool {
	target, err := os.Readlink(l.Path)
	return err == nil && target == l.Target
}

// check looks if the place of the link is as it was.
func (l *SkillLink) check(project string) error {
	info, err := os.Lstat(l.Path)
	if errors.Is(err, fs.ErrNotExist) {
		if len(l.Files) > 0 {
			return ErrChanged
		}
		nearest, _, err := existing(filepath.Dir(l.Path))
		if err != nil {
			return err
		}
		if !IsInside(project, nearest) {
			return ErrOutside
		}
		return nil
	}
	if err != nil {
		return err
	}
	if len(l.Files) == 0 || !info.IsDir() {
		return ErrChanged
	}
	if !IsInside(project, l.Path) {
		return ErrOutside
	}
	if files, isWhole := copyFolder(l.Path); !isWhole || !slices.Equal(files, l.Files) {
		return ErrChanged
	}
	return nil
}

// make puts the link there. A folder in its place goes only once the link stands.
func (l *SkillLink) make(project string) error {
	if err := l.check(project); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil { //nolint:gosec // G301: others of the repository read it.
		return err
	}
	if len(l.Files) == 0 {
		return os.Symlink(l.Target, l.Path)
	}
	aside, err := os.MkdirTemp(filepath.Dir(l.Path), ".continua-*")
	if err != nil {
		return err
	}
	old := filepath.Join(aside, "old")
	if err := os.Rename(l.Path, old); err != nil {
		return errors.Join(err, os.Remove(aside))
	}
	if err := os.Symlink(l.Target, l.Path); err != nil {
		return errors.Join(err, os.Rename(old, l.Path), os.Remove(aside))
	}
	if files, isWhole := copyFolder(old); !isWhole || !slices.Equal(files, l.Files) { // Somebody wrote into it in this moment.
		return errors.Join(ErrChanged, os.Remove(l.Path), os.Rename(old, l.Path), os.Remove(aside))
	}
	return os.RemoveAll(aside)
}

// undo takes the link away, and brings the folder back that stood there.
func (l *SkillLink) undo(project string) error {
	if _, err := os.Lstat(l.Path); errors.Is(err, fs.ErrNotExist) {
		if len(l.Files) == 0 {
			return nil
		}
	} else if !l.isDone() {
		return ErrChanged
	}
	nearest, _, err := existing(filepath.Dir(l.Path))
	if err != nil {
		return err
	}
	if !IsInside(project, nearest) {
		return ErrOutside
	}
	if len(l.Files) == 0 {
		if err := os.Remove(l.Path); err != nil {
			return err
		}
		skills := filepath.Dir(l.Path)
		_ = os.Remove(skills) // Only when nothing else is in it, and so for the folder above it.
		_ = os.Remove(filepath.Dir(skills))
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil { //nolint:gosec // G301: as above.
		return err
	}
	aside, err := os.MkdirTemp(filepath.Dir(l.Path), ".continua-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(aside) }() // It has only copies.
	folder := filepath.Join(aside, "new")
	if err := os.Mkdir(folder, 0o755); err != nil { //nolint:gosec // G301: as above.
		return err
	}
	for _, file := range l.Files {
		path := filepath.Join(folder, filepath.FromSlash(file.Path))
		if !filepath.IsLocal(filepath.FromSlash(file.Path)) {
			return ErrOutside
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: as above.
			return err
		}
		if err := os.WriteFile(path, []byte(file.Text), 0o600); err != nil {
			return err
		}
		if err := os.Chmod(path, file.Mode); err != nil {
			return err
		}
	}
	if err := os.Remove(l.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(folder, l.Path); err != nil {
		return errors.Join(err, os.Symlink(l.Target, l.Path))
	}
	return nil
}

// tryLinks reports why the skills could not be shared now.
func (e *Edit) tryLinks() error {
	isDone := true
	for i := range e.Links {
		if e.Links[i].isDone() {
			continue
		}
		isDone = false
		if err := e.Links[i].check(e.Project); err != nil {
			return err
		}
	}
	if isDone {
		return ErrAlready
	}
	for i := range e.Files {
		if !e.Files[i].IsDone() {
			if err := e.Files[i].Try(); err != nil {
				return err
			}
		}
	}
	return nil
}

// shareSkills makes all links, or none. What says that only the user may start a skill comes first.
func (e *Edit) shareSkills() error {
	if err := e.tryLinks(); err != nil {
		return err
	}
	if err := ReplaceAll(e.Files); err != nil {
		return err
	}
	for i := range e.Links {
		if e.Links[i].isDone() {
			continue
		}
		if err := e.Links[i].make(e.Project); err != nil {
			errs := []error{err}
			for j := range slices.Backward(e.Links[:i]) {
				errs = append(errs, e.Links[j].undo(e.Project))
			}
			return errors.Join(append(errs, e.backFiles())...)
		}
	}
	return nil
}

func (e *Edit) unshareSkills() error {
	for i := range e.Links { // First look at all of them, so that none or all come back.
		if _, err := os.Lstat(e.Links[i].Path); err == nil && !e.Links[i].isDone() {
			return ErrChanged
		}
	}
	for i := range slices.Backward(e.Links) {
		if err := e.Links[i].undo(e.Project); err != nil {
			return err
		}
	}
	return e.backFiles()
}

// backFiles takes back the files that came to the skills. One that the user changed since stays: without the link, it
// says nothing to anybody.
func (e *Edit) backFiles() error {
	for i := range e.Files {
		back := e.Files[i].Back()
		if err := ReplaceAll([]Replacement{back}); err != nil && !errors.Is(err, ErrChanged) {
			return err
		}
		_ = os.Remove(filepath.Dir(back.File)) // Only when it is empty.
	}
	return nil
}

func (e *Edit) isUnshared() bool {
	return !slices.ContainsFunc(e.Links, func(l SkillLink) bool { return l.isDone() })
}

// IgnoresSkills reports whether Git leaves out the skills of Claude Code but not the links to them, so that others who
// have the repository get links to nothing.
func (all *ProjectSkills) IgnoresSkills(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	ignores := func(place string) bool {
		return strings.TrimSpace(git(ctx, all.project, "check-ignore", "--", place+"/x")) != ""
	}
	return ignores(claudeSkills) != ignores(sharedSkills)
}
