package agentsetup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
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
	// StayCodex is for one that Codex has in .codex/skills, and StayHome for one that it has in a folder of the user, with
	// the same name: it would show both.
	StayCodex SkillStay = "in_codex"
	StayHome  SkillStay = "in_home"
	// StayCodexOnly is for one that is only in .codex/skills when Antigravity works in the project too. It does not read
	// that folder, and one link gives the skill only to Claude Code.
	StayCodexOnly SkillStay = "codex_folder"
)

// ProjectSkill is a skill of a project, by the name of its folder.
type ProjectSkill struct {
	Name        string
	Description string
	State       SkillState
	Stay        SkillStay
	// InClaude and InShared say which side has it: Claude Code reads .claude/skills, and the others .agents/skills.
	InClaude, InShared bool
	// InCodex is true when .codex/skills has it, which only Codex reads.
	InCodex bool
	// OnlyUser is true when the folder of Claude Code gets one more file if it is for all agents, so that Codex does not
	// start the skill itself.
	OnlyUser bool

	// shared is the one of .agents/skills, or the one of .codex/skills when only that folder has it.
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
	// Aside is the folder beside the link where they wait until all links stand.
	Aside string `json:"aside,omitempty"`
}

const (
	claudeSkills = ".claude/skills"
	sharedSkills = ".agents/skills"
	codexSkills  = ".codex/skills"
	policyFile   = "agents/openai.yaml"
	asidePrefix  = ".continua-"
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
	secretFile  = regexp.MustCompile(`(?i)(^|\.)env(\.|$)|^\.?netrc$|^\.npmrc$|^\.pypirc$|credentials|^secrets?\.|service[-_]?account.*\.json$|^id_(rsa|dsa|ecdsa|ed25519)|\.(pem|key|p12|pfx|jks|keystore)$`)
	mayBeSecret = regexp.MustCompile(`(?im)^\s*(export\s+)?\w*(PASS|PWD|SECRET|TOKEN|API_?KEY|_PAT)\w*=[^\s$<]|--password[= ]['"]?[^\s$<{\['"]|\bsshpass\s+-p|\b(mysql|mysqldump|mysqladmin|mariadb)\b.*\s-p[^\s$<{]|\blogin\b.*\s-p\s*[^\s$<{]|^\s*password\s+\S*\d`)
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
	if slices.Contains(agents, agentlog.Codex) {
		with.inCodex = foldersIn(project, codexSkills)
		for _, folder := range []string{places.SharedSkills, filepath.Join(places.CodexFolder, "skills"), filepath.Join(places.CodexFolder, "skills", ".system")} {
			if filepath.IsAbs(folder) {
				with.inHome = append(with.inHome, foldersAt(folder))
			}
		}
	}
	inClaude, inShared := with.inClaude, with.inShared
	names := map[string]bool{}
	for _, folders := range []map[string]*sharedFolder{inClaude, inShared, with.inCodex} {
		for name := range folders {
			names[name] = true
		}
	}
	sum := sha256.New()
	for _, name := range sortedKeys(names) {
		if own := with.inCodex[name]; inClaude[name] == nil && inShared[name] == nil && (sameIn(inClaude, own) != nil || sameIn(inShared, own) != nil) {
			continue // A link with another name leads to a skill that has its own place in the list.
		}
		skill := ProjectSkill{Name: name, claude: inClaude[name], shared: inShared[name]}
		if skill.claude != nil && skill.shared != nil { // Only one of two folders can go.
			skill.claude.copyFiles()
			skill.shared.copyFiles()
		}
		skill.InClaude, skill.InShared, skill.InCodex = skill.claude != nil, skill.shared != nil, with.inCodex[name] != nil || skill.claude != nil && sameIn(with.inCodex, skill.claude) != nil
		if skill.claude == nil && skill.shared == nil {
			skill.shared = with.inCodex[name]
		}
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
	// inCodex are those of .codex/skills, and inHome those of the user, when Codex works in the project. It reads them
	// besides .agents/skills, and shows two with one name.
	inCodex map[string]*sharedFolder
	inHome  []map[string]*sharedFolder
	// claudeOff and codexOff report whether the settings of an agent switch a skill off or forbid it.
	claudeOff, codexOff func(name string, folder *sharedFolder) bool
	// links are the places that a link in one of the skills leads to, or nil before somebody asks.
	links   []linkInSkill
	hasRead bool
	isCut   bool
}

// linkInSkill is a link in the folders of the skills, with real paths.
type linkInSkill struct{ path, target string }

// isOff looks at each path of a folder. Codex names the one in .codex/skills when a link leads from there or to there.
func (w *skillsOf) isOff(name string, folders ...*sharedFolder) bool {
	return slices.ContainsFunc(folders, func(one *sharedFolder) bool {
		if w.claudeOff(name, one) || w.codexOff(name, one) {
			return true
		}
		for _, other := range w.inCodex {
			if os.SameFile(one.info, other.info) && w.codexOff(name, other) {
				return true
			}
		}
		return false
	})
}

// isPartOfAnother reports whether a link in another skill leads into this folder, so that it would lead nowhere when the
// folder goes. It is true too when there is too much to look at.
func (w *skillsOf) isPartOfAnother(folder string) bool {
	if !w.hasRead {
		w.hasRead = true
		w.readLinks()
	}
	folder, err := filepath.EvalSymlinks(folder)
	if err != nil || w.isCut {
		return true
	}
	isIn := func(path string) bool {
		rel, err := filepath.Rel(folder, path)
		return err == nil && filepath.IsLocal(rel)
	}
	return slices.ContainsFunc(w.links, func(link linkInSkill) bool { return isIn(link.target) && !isIn(link.path) })
}

func (w *skillsOf) readLinks() {
	entries := 0
	for _, place := range []string{claudeSkills, sharedSkills, codexSkills} {
		folder, err := filepath.EvalSymlinks(filepath.Join(w.project, filepath.FromSlash(place)))
		if err != nil {
			continue
		}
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
			if target, err := filepath.EvalSymlinks(path); err == nil { // Else it leads nowhere already.
				w.links = append(w.links, linkInSkill{path, target})
			}
			return nil
		})
		w.isCut = w.isCut || err != nil
	}
}

func (s *ProjectSkill) settle(with *skillsOf) {
	s.State = SkillStays
	readsShared := slices.Contains(with.agents, agentlog.Codex) || slices.Contains(with.agents, agentlog.Antigravity)
	switch {
	case s.claude != nil && s.shared != nil && os.SameFile(s.claude.info, s.shared.info), s.shared == nil && !readsShared,
		s.isInCodexToo(with) && !slices.Contains(with.agents, agentlog.Antigravity):
		s.State = SkillShared
	case s.claude != nil && s.shared != nil:
		s.settleTwo(with)
	default:
		s.settleOne(with)
	}
}

// isInCodexToo reports whether Claude Code and Codex read the same folder, because a link leads from one to the other.
func (s *ProjectSkill) isInCodexToo(with *skillsOf) bool {
	return s.claude != nil && s.shared == nil && sameIn(with.inCodex, s.claude) != nil
}

// sameIn returns the entry that leads to the same folder, or nil.
func sameIn(folders map[string]*sharedFolder, one *sharedFolder) *sharedFolder {
	for _, other := range folders {
		if os.SameFile(one.info, other.info) {
			return other
		}
	}
	return nil
}

// twinIn returns the skill of a folder with this name, in its files or as a folder, or nil.
func twinIn(folders map[string]*sharedFolder, name string, one *sharedFolder) *sharedFolder {
	if twin := folders[name]; twin != nil {
		return twin
	}
	for _, key := range sortedKeys(folders) {
		if folders[key].head.Name == one.head.Name {
			return folders[key]
		}
	}
	return nil
}

// stayFor is why a skill of Claude Code does not get a link for Codex, which has one with this name already.
func (w *skillsOf) stayFor(name string, one *sharedFolder) SkillStay {
	stay, twin := StayCodex, twinIn(w.inCodex, name, one)
	for _, folders := range w.inHome {
		if twin == nil {
			stay, twin = StayHome, twinIn(folders, name, one)
		}
	}
	switch {
	case twin == nil:
		return ""
	case w.codexOff(name, twin):
		return StayOff
	}
	return stay
}

// settleTwo looks at two folders with the same name.
func (s *ProjectSkill) settleTwo(with *skillsOf) {
	project := with.project
	s.takeClaude, s.takeShared = s.shared.canGo && !with.isPartOfAnother(s.shared.path), s.claude.canGo && !with.isPartOfAnother(s.claude.path)
	onlyUser, claudePolicy := s.claude.head.OnlyUser, onlyUserStarts(s.claude.path)
	s.Stay = cmp.Or(s.claude.stay(), s.shared.stay())
	switch {
	case s.Stay != "":
	case with.isOff(s.Name, s.claude, s.shared):
		s.Stay = StayOff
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
	isCodexOnly := s.claude == nil && !s.InShared
	if isCodexOnly {
		own = with.inCodex
	}
	policy := onlyUserStarts(one.path)
	s.OnlyUser = s.claude != nil && one.head.OnlyUser && !policy
	_, err := os.Lstat(filepath.Join(with.project, filepath.FromSlash(place), s.Name))
	switch {
	case one.stay() != "":
		s.Stay = one.stay()
	case with.isOff(s.Name, one):
		s.Stay = StayOff
	// Codex shows a folder once, also when a link leads to it.
	case s.claude != nil && !s.isInCodexToo(with) && with.stayFor(s.Name, one) != "":
		s.Stay = with.stayFor(s.Name, one)
	case !errors.Is(err, fs.ErrNotExist):
		s.Stay = StayTaken
	case countName(others, one.head.Name) > 0 || countName(own, one.head.Name) > 1, isCodexOnly && countName(with.inShared, one.head.Name) > 0:
		s.Stay = StayName
	case !IsInside(with.project, one.path) || !canHold(with.project, place):
		s.Stay = StayLink
	case s.OnlyUser && !one.canHavePolicy(), s.claude == nil && policy && !one.head.OnlyUser,
		// Antigravity has nothing that says so.
		s.claude != nil && (one.head.OnlyUser || policy) && slices.Contains(with.agents, agentlog.Antigravity):
		s.Stay = StayOnlyUser
	case isCodexOnly && slices.Contains(with.agents, agentlog.Antigravity):
		s.Stay = StayCodexOnly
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

// claudeOffIn reads which skills the settings of Claude Code switch off, hide from the agent, forbid, or ask about first.
func claudeOffIn(places *Places, project string) func(string, *sharedFolder) bool {
	names, allOff := map[string]bool{}, false
	for _, file := range []string{
		places.ClaudeManaged, filepath.Join(places.ClaudeFolder, "settings.json"),
		filepath.Join(project, ".claude", "settings.json"), filepath.Join(project, ".claude", "settings.local.json"),
	} {
		if !filepath.IsAbs(file) {
			continue // This agent has no folder here.
		}
		var settings struct{ Permissions struct{ Deny, Ask []string } }
		text := textAt(file)
		_ = json.Unmarshal(text, &settings) // A file that nobody can read forbids nothing.
		for _, rule := range slices.Concat(settings.Permissions.Deny, settings.Permissions.Ask) {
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
	return foldersAt(filepath.Join(project, filepath.FromSlash(place)))
}

func foldersAt(folder string) map[string]*sharedFolder {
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
			link.Aside = filepath.Join(filepath.Dir(goes.path), asidePrefix+rand.Text())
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

// old is where the folder waits that stood in the place of the link.
func (l *SkillLink) old() string { return filepath.Join(l.Aside, "old") }

// make puts the link there. A folder in its place only moves aside: it goes when all links stand.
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
	for _, file := range l.Files {
		if file.Mode.IsDir() {
			if err := canWrite(filepath.Join(l.Path, filepath.FromSlash(file.Path))); err != nil {
				return err
			}
		}
	}
	if err := os.Mkdir(l.Aside, 0o700); err != nil {
		return err
	}
	if err := os.Rename(l.Path, l.old()); err != nil {
		return errors.Join(err, os.Remove(l.Aside))
	}
	err := os.Symlink(l.Target, l.Path)
	if err == nil {
		if files, isWhole := copyFolder(l.old()); isWhole && slices.Equal(files, l.Files) {
			return nil
		}
		err = errors.Join(ErrChanged, os.Remove(l.Path)) // Somebody wrote into it in this moment.
	}
	return errors.Join(err, os.Rename(l.old(), l.Path), os.Remove(l.Aside))
}

// canWrite tries whether what is in a folder can go. Its rights alone do not say who may do that.
func canWrite(folder string) error {
	file, err := os.CreateTemp(folder, asidePrefix+"*")
	if err != nil {
		return err
	}
	return errors.Join(file.Close(), os.Remove(file.Name()))
}

// clean removes the folder that stood in the place of the link. The store has what was in it.
func (l *SkillLink) clean() {
	if l.Aside != "" && strings.HasPrefix(filepath.Base(l.Aside), asidePrefix) {
		_ = os.RemoveAll(l.Aside)
	}
}

// isUndone reports whether nothing of the link is left. When it stands in the place of a folder, that is only so with a
// folder there: until then, only Continua has the files.
func (l *SkillLink) isUndone() bool {
	if len(l.Files) == 0 {
		return !l.isDone()
	}
	info, err := os.Lstat(l.Path)
	return err == nil && info.IsDir()
}

// undo takes the link away, and brings the folder back that stood there.
func (l *SkillLink) undo(project string) error {
	if !l.isDone() && !isMissing(l.Path) {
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
	folder := l.old()
	if files, isWhole := copyFolder(folder); !isWhole || !slices.Equal(files, l.Files) {
		if err := os.MkdirAll(filepath.Dir(l.Path), 0o755); err != nil { //nolint:gosec // G301: as above.
			return err
		}
		aside, err := os.MkdirTemp(filepath.Dir(l.Path), asidePrefix+"*")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(aside) }() // It has only copies.
		folder = filepath.Join(aside, "new")
		if err := l.write(folder); err != nil {
			return err
		}
	}
	if err := os.Remove(l.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(folder, l.Path); err != nil {
		return errors.Join(err, os.Symlink(l.Target, l.Path))
	}
	l.clean()
	return nil
}

// write makes the folder with its files again.
func (l *SkillLink) write(folder string) error {
	for _, file := range l.Files { // A folder comes before what is in it.
		path := filepath.Join(folder, filepath.FromSlash(file.Path))
		if !filepath.IsLocal(filepath.FromSlash(file.Path)) {
			return ErrOutside
		}
		var err error
		if file.Mode.IsDir() {
			err = os.Mkdir(path, 0o700)
		} else {
			err = os.WriteFile(path, []byte(file.Text), 0o600)
		}
		if err != nil {
			return err
		}
		if err := os.Chmod(path, file.Mode.Perm()); err != nil {
			return err
		}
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
		return errors.Join(err, e.takeBack(nil))
	}
	for i := range e.Links {
		if e.Links[i].isDone() {
			continue
		}
		if err := e.Links[i].make(e.Project); err != nil {
			return errors.Join(err, e.takeBack(e.Links[:i]))
		}
	}
	for i := range e.Links {
		e.Links[i].clean()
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

// unshareSkills takes all links back, or none. A later save of the same skill has to go first, because its folder is a
// newer one.
func (e *Edit) unshareSkills(later []*Edit) error {
	var next *Edit
	for _, other := range later {
		if other.Form != ShareSkills || other.isUnshared() {
			continue
		}
		next = cmp.Or(next, other)
		for i := range other.Links {
			if l := &other.Links[i]; !l.isUndone() && slices.ContainsFunc(e.Links, func(mine SkillLink) bool { return mine.Path == l.Path }) {
				return ErrLater
			}
		}
	}
	if err := e.takeBack(e.Links); err != nil {
		return err
	}
	if next != nil { // Its links are still in these folders.
		for _, folder := range slices.Backward(e.Made) {
			if !isMissing(folder) && !slices.Contains(next.Made, folder) {
				next.Made = slices.Insert(next.Made, 0, folder)
			}
		}
	}
	return nil
}

// takeBack undoes these links, or none, and then what came with them. A place with a folder of the user stays as it is.
func (e *Edit) takeBack(links []SkillLink) error {
	for i := range links {
		if l := &links[i]; !l.isDone() && !l.isUndone() && !isMissing(l.Path) {
			return ErrChanged
		}
	}
	var undone []*SkillLink
	for i := range slices.Backward(links) {
		l := &links[i]
		if l.isUndone() {
			continue
		}
		if err := l.undo(e.Project); err != nil {
			errs := []error{err}
			for _, one := range undone {
				if errs = append(errs, one.make(e.Project)); errs[len(errs)-1] == nil {
					one.clean()
				}
			}
			return errors.Join(errs...)
		}
		undone = append(undone, l)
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

func (e *Edit) isUnshared() bool {
	return !slices.ContainsFunc(e.Links, func(l SkillLink) bool { return !l.isUndone() })
}

// IsHalfDone reports whether something of a failed Apply is left, so that the way back must stay.
func (e *Edit) IsHalfDone() bool { return e.Form == ShareSkills && !e.isUnshared() }

// Ignored returns which of the folders with skills Git leaves out. A link to one of them from another folder leads
// nowhere for others who have the repository.
func (all *ProjectSkills) Ignored(ctx context.Context) (places []string) {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	for _, place := range []string{claudeSkills, sharedSkills, codexSkills} {
		if strings.TrimSpace(git(ctx, all.project, "check-ignore", "--", place+"/x")) != "" {
			places = append(places, place)
		}
	}
	return places
}
