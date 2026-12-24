package agentsetup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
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
	// StayOff is for one that the settings of an agent switch off or forbid.
	StayOff SkillStay = "off"
)

// ProjectSkill is a skill of a project, by the name of its folder.
type ProjectSkill struct {
	Name        string
	Description string
	State       SkillState
	Stay        SkillStay
	// InClaude and InShared say which side has it: Claude Code reads .claude/skills, and the others .agents/skills.
	InClaude, InShared bool
	// OnlyUser is true when the folder of Claude Code gets one more file if it is for all agents, so that Codex does not
	// start the skill itself.
	OnlyUser bool

	claude, shared         *sharedFolder
	takeClaude, takeShared bool
}

// Texts returns the SKILL.md of both sides, for one that differs.
func (s *ProjectSkill) Texts() (claude, shared string) { return s.claude.text, s.shared.text }

// CanShare reports whether Continua can give it to all agents.
func (s *ProjectSkill) CanShare() bool {
	return s.State == SkillAlone || s.State == SkillCopied || s.State == SkillDiffers
}

// CanTake reports whether the one of this side can stay for both, so that the other folder goes for a link.
func (s *ProjectSkill) CanTake(pick Pick) bool {
	return pick == PickClaude && s.takeClaude || pick == PickShared && s.takeShared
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

// FileCopy is a file of a folder that went away, or a folder in it. Its mode says which.
type FileCopy struct {
	// Path is from the folder, with slashes. The folder itself is ".".
	Path string      `json:"path"`
	Text string      `json:"text,omitempty"`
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
	// A skill with more entries than that is not searched for links.
	mostSkillEntries = 5000
)

var (
	// runsCommands finds what Claude Code runs before it shows the text to the agent.
	runsCommands = regexp.MustCompile("(?m)(^|\\s)!`[^`]+`|^\\s*```+!")
	fillsIn      = regexp.MustCompile(`\$ARGUMENTS\b|\$\{CLAUDE_\w+\}`)
	// secretFile and mayBeSecret are what no copy of Continua has, even when it is harmless.
	secretFile  = regexp.MustCompile(`(?i)^\.env|^\.?netrc$|^\.npmrc$|^\.pypirc$|^id_(rsa|dsa|ecdsa|ed25519)|\.(pem|key|p12|pfx|jks|keystore)$`)
	mayBeSecret = regexp.MustCompile(`(?im)^\s*(export\s+)?\w*(PASS|PWD|SECRET|TOKEN|API_?KEY)\w*=[^\s$<]`)
	// deniesSkill finds the name in a rule such as `Skill(name)` or `Skill(name:*)`.
	deniesSkill = regexp.MustCompile(`^Skill(?:\(([^)]*?)[: ]*\*?\))?$`)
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
func ReadProjectSkills(places *Places, project string, agents []agentlog.Agent) *ProjectSkills {
	all := &ProjectSkills{project: project}
	with := &skillsOf{project: project, agents: agents, claudeOff: claudeOffIn(places, project), codexOff: codexOffIn(places)}
	with.inClaude, with.inShared = foldersIn(project, claudeSkills), foldersIn(project, sharedSkills)
	inClaude, inShared := with.inClaude, with.inShared
	names := map[string]bool{}
	for name := range inClaude {
		names[name] = true
	}
	for name := range inShared {
		names[name] = true
	}
	sum := sha256.New()
	for _, name := range sortedKeys(names) {
		skill := ProjectSkill{Name: name, claude: inClaude[name], shared: inShared[name]}
		if skill.claude != nil && skill.shared != nil { // Only one of two folders can go.
			skill.claude.copyFiles()
			skill.shared.copyFiles()
		}
		skill.InClaude, skill.InShared = skill.claude != nil, skill.shared != nil
		skill.Description = cmp.Or(skill.claude, skill.shared).head.Description
		skill.settle(with)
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

// skillsOf is what the state of a skill depends on, besides its own files.
type skillsOf struct {
	project            string
	agents             []agentlog.Agent
	inClaude, inShared map[string]*sharedFolder
	// claudeOff and codexOff report whether the settings of an agent switch a skill off or forbid it.
	claudeOff, codexOff func(name string, folder *sharedFolder) bool
}

func (s *ProjectSkill) settle(with *skillsOf) {
	s.State = SkillStays
	readsShared := slices.Contains(with.agents, agentlog.Codex) || slices.Contains(with.agents, agentlog.Antigravity)
	switch {
	case s.claude != nil && s.shared != nil && os.SameFile(s.claude.info, s.shared.info), s.shared == nil && !readsShared:
		s.State = SkillShared
	case s.claude != nil && s.shared != nil:
		s.settleTwo(with.project)
	default:
		s.settleOne(with)
	}
}

// settleTwo looks at two folders with the same name.
func (s *ProjectSkill) settleTwo(project string) {
	s.takeClaude, s.takeShared = s.shared.canGo && !leadsInto(s.claude.path, s.shared.path), s.claude.canGo && !leadsInto(s.shared.path, s.claude.path)
	onlyUser, claudePolicy := s.claude.head.OnlyUser, onlyUserStarts(s.claude.path)
	s.Stay = cmp.Or(s.claude.stay(), s.shared.stay())
	switch {
	case s.Stay != "":
	case !IsInside(project, s.claude.path) || !IsInside(project, s.shared.path):
		s.Stay = StayLink
	case s.shared.head.OnlyUser != onlyUser || onlyUserStarts(s.shared.path) != onlyUser || claudePolicy && !onlyUser || onlyUser && !claudePolicy && !s.claude.canHavePolicy():
		s.Stay = StayOnlyUser // One of the agents would start it itself from then on, or could not any more.
	case !s.takeClaude && !s.takeShared:
		s.Stay = StayByHand
	case s.takeShared && sameFiles(s.claude.files, s.shared.files):
		s.State = SkillCopied
	default:
		s.State, s.OnlyUser = SkillDiffers, onlyUser && !claudePolicy
	}
}

// settleOne looks at a skill that only one side has.
func (s *ProjectSkill) settleOne(with *skillsOf) {
	one, own, others, place := s.claude, with.inClaude, with.inShared, sharedSkills
	if one == nil {
		one, own, others, place = s.shared, with.inShared, with.inClaude, claudeSkills
	}
	policy := onlyUserStarts(one.path)
	s.OnlyUser = s.claude != nil && one.head.OnlyUser && !policy
	_, err := os.Lstat(filepath.Join(with.project, filepath.FromSlash(place), s.Name))
	switch {
	case one.stay() != "":
		s.Stay = one.stay()
	case with.claudeOff(s.Name, one) || with.codexOff(s.Name, one):
		s.Stay = StayOff
	case !errors.Is(err, fs.ErrNotExist):
		s.Stay = StayTaken
	case countName(others, one.head.Name) > 0 || countName(own, one.head.Name) > 1:
		s.Stay = StayName
	case !IsInside(with.project, one.path) || !canHold(with.project, place):
		s.Stay = StayLink
	case s.OnlyUser && !one.canHavePolicy(), s.claude == nil && policy && !one.head.OnlyUser,
		// Antigravity has nothing that says so.
		s.claude != nil && (one.head.OnlyUser || policy) && slices.Contains(with.agents, agentlog.Antigravity):
		s.Stay = StayOnlyUser
	default:
		s.State = SkillAlone
	}
}

// canHavePolicy reports whether the file for Codex can come into the folder.
func (f *sharedFolder) canHavePolicy() bool {
	file := filepath.Join(f.path, filepath.FromSlash(policyFile))
	_, err := os.Lstat(file)
	info, folderErr := os.Lstat(filepath.Dir(file))
	return errors.Is(err, fs.ErrNotExist) && (errors.Is(folderErr, fs.ErrNotExist) || folderErr == nil && info.IsDir())
}

// leadsInto reports whether something in the folder is a link into the other one, so that it would lead nowhere when
// that one goes. A link that leads nowhere already, or too much to look at, is one too.
func leadsInto(folder, goes string) bool {
	goes, err := filepath.EvalSymlinks(goes)
	if err != nil {
		return true
	}
	if folder, err = filepath.EvalSymlinks(folder); err != nil || IsInside(goes, folder) || IsInside(folder, goes) {
		return true
	}
	entries := 0
	err = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		entries++
		if entries > mostSkillEntries {
			return errCantCopy
		}
		if entry.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if _, err := os.Stat(path); err != nil || IsInside(goes, path) {
			return errCantCopy
		}
		return nil
	})
	return err != nil
}

// claudeOffIn reads which skills the settings of Claude Code switch off, hide from the agent or forbid.
func claudeOffIn(places *Places, project string) func(string, *sharedFolder) bool {
	names, allOff := map[string]bool{}, false
	for _, file := range []string{
		places.ClaudeManaged, filepath.Join(places.ClaudeFolder, "settings.json"),
		filepath.Join(project, ".claude", "settings.json"), filepath.Join(project, ".claude", "settings.local.json"),
	} {
		if !filepath.IsAbs(file) {
			continue // This agent has no folder here.
		}
		var settings struct{ Permissions struct{ Deny []string } }
		text := textAt(file)
		_ = json.Unmarshal(text, &settings) // A file that nobody can read forbids nothing.
		for _, rule := range settings.Permissions.Deny {
			if m := deniesSkill.FindStringSubmatch(rule); len(m) > 0 {
				names[m[1]] = true
				allOff = allOff || m[1] == ""
			}
		}
		overrides := settingsAt(file)
		for name := range overrides.SkillOverrides {
			names[name] = names[name] || overrides.hides(name)
		}
	}
	return func(name string, folder *sharedFolder) bool { return allOff || names[name] || names[folder.head.Name] }
}

// codexOffIn reads which skills the settings of Codex switch off.
func codexOffIn(places *Places) func(string, *sharedFolder) bool {
	if places.CodexFolder == "" {
		return func(string, *sharedFolder) bool { return false }
	}
	config := codexConfigAt(filepath.Join(places.CodexFolder, "config.toml"))
	return func(name string, folder *sharedFolder) bool {
		for _, entry := range config.Skills.Config {
			isIt := entry.Path != "" && filepath.Clean(entry.Path) == filepath.Join(folder.path, "SKILL.md") || entry.Path == "" && (entry.Name == name || entry.Name == folder.head.Name)
			if isIt && entry.Enabled != nil && !*entry.Enabled {
				return true
			}
		}
		return false
	}
}

func countName(folders map[string]*sharedFolder, name string) (count int) {
	for _, one := range folders {
		if one.head.Name == name {
			count++
		}
	}
	return count
}

// sameFiles compares two folders. An empty folder, or who else may read a file, makes no other skill.
func sameFiles(a, b []FileCopy) bool {
	files := func(all []FileCopy) (some []FileCopy) {
		for _, file := range all {
			if !file.Mode.IsDir() {
				some = append(some, FileCopy{Path: file.Path, Text: file.Text, Mode: file.Mode & 0o100})
			}
		}
		return some
	}
	return slices.Equal(files(a), files(b))
}

// canHold reports whether a new entry of the folder is in the project.
func canHold(project, place string) bool {
	folder := filepath.Join(project, filepath.FromSlash(place))
	for _, path := range []string{filepath.Dir(folder), folder} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() || err != nil && !isMissing(path) {
			return false // It is a file, or a link that leads nowhere.
		}
	}
	nearest, _, err := existing(folder)
	return err == nil && IsInside(project, nearest)
}

func isMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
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
		if err != nil || text == nil || strings.HasPrefix(entry.Name(), ".") || strings.ContainsFunc(entry.Name(), unicode.IsControl) {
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

// copyFolder returns all of a folder, or false when Continua could not bring it back: with a link, a picture, what can
// be a key, or too much in it.
func copyFolder(folder string) (files []FileCopy, isWhole bool) {
	size := 0
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		one := FileCopy{Path: filepath.ToSlash(rel), Mode: info.Mode() & (fs.ModeDir | fs.ModePerm)}
		if !utf8.ValidString(rel) || len(files) == mostSkillFiles {
			return errCantCopy
		}
		if entry.IsDir() {
			if one.Mode&0o700 != 0o700 { // It could not go.
				return errCantCopy
			}
			files = append(files, one)
			return nil
		}
		size += int(min(info.Size(), mostSkillBytes+1))
		if !info.Mode().IsRegular() || size > mostSkillBytes || secretFile.MatchString(entry.Name()) {
			return errCantCopy
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: a file of the project.
		if err != nil {
			return err
		}
		one.Text = string(text)
		if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 || countSecrets(one.Text) > 0 || mayBeSecret.Match(text) {
			return errCantCopy
		}
		files = append(files, one)
		return nil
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
		if skill.OnlyUser && stays == skill.claude {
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
	_ = os.RemoveAll(aside) // The link stands, and the store has what is in it.
	return nil
}

// isBack reports whether the place is as it was before the link.
func (l *SkillLink) isBack() bool {
	if len(l.Files) == 0 {
		return isMissing(l.Path)
	}
	info, err := os.Lstat(l.Path)
	if err != nil || !info.IsDir() {
		return false
	}
	files, isWhole := copyFolder(l.Path)
	return isWhole && slices.Equal(files, l.Files)
}

// undo takes the link away, and brings the folder back that stood there.
func (l *SkillLink) undo(project string) error {
	switch {
	case l.isBack():
		return nil
	case !l.isDone() && !isMissing(l.Path):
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
		return os.Remove(l.Path)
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
	for _, file := range l.Files { // A folder comes before what is in it.
		path := filepath.Join(folder, filepath.FromSlash(file.Path))
		if !filepath.IsLocal(filepath.FromSlash(file.Path)) {
			return ErrOutside
		}
		if file.Mode.IsDir() {
			if err := os.Mkdir(path, 0o700); err != nil {
				return err
			}
			if err := os.Chmod(path, file.Mode.Perm()); err != nil {
				return err
			}
			continue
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
	e.Made = nil
	for i := range e.Links {
		e.willMake(filepath.Dir(e.Links[i].Path))
	}
	for i := range e.Files {
		e.willMake(filepath.Dir(e.Files[i].File))
	}
	if err := ReplaceAll(e.Files); err != nil {
		return err
	}
	for i := range e.Links {
		if e.Links[i].isDone() {
			continue
		}
		if err := e.Links[i].make(e.Project); err != nil {
			return errors.Join(err, e.takeBack(e.Links[:i]))
		}
	}
	return nil
}

// willMake keeps which folders come with a change, the outer one first.
func (e *Edit) willMake(folder string) {
	var made []string
	for ; isMissing(folder) && !slices.Contains(e.Made, folder); folder = filepath.Dir(folder) {
		made = append(made, folder)
	}
	slices.Reverse(made)
	e.Made = append(e.Made, made...)
}

func (e *Edit) unshareSkills() error { return e.takeBack(e.Links) }

// takeBack undoes these links, or none, and then what came with them. It goes on where an earlier try had to end.
func (e *Edit) takeBack(links []SkillLink) error {
	for i := range links {
		if l := &links[i]; !l.isDone() && !l.isBack() && !isMissing(l.Path) {
			return ErrChanged
		}
	}
	for i := range slices.Backward(links) {
		if err := links[i].undo(e.Project); err != nil {
			errs := []error{err}
			for j := i + 1; j < len(links); j++ {
				errs = append(errs, links[j].make(e.Project))
			}
			return errors.Join(errs...)
		}
	}
	// A file that the user changed since stays: without the link, it says nothing to anybody.
	for i := range e.Files {
		if err := ReplaceAll([]Replacement{e.Files[i].Back()}); err != nil && !errors.Is(err, ErrChanged) {
			return err
		}
	}
	for _, folder := range slices.Backward(e.Made) {
		removeEmpty(folder)
	}
	return nil
}

// isUnshared is false while a folder that Continua took away is not there again: only Continua has its files.
func (e *Edit) isUnshared() bool {
	return !slices.ContainsFunc(e.Links, func(l SkillLink) bool {
		info, err := os.Lstat(l.Path)
		return l.isDone() || len(l.Files) > 0 && (err != nil || !info.IsDir())
	})
}

// Ignored returns which one of the two folders Git leaves out, when it is only one. A link from the other one leads
// nowhere for others who have the repository.
func (all *ProjectSkills) Ignored(ctx context.Context) Pick {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	ignores := func(place string) bool {
		return strings.TrimSpace(git(ctx, all.project, "check-ignore", "--", place+"/x")) != ""
	}
	switch claude, shared := ignores(claudeSkills), ignores(sharedSkills); {
	case claude && !shared:
		return PickClaude
	case shared && !claude:
		return PickShared
	}
	return ""
}
