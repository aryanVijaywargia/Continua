package agentsetup

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func skillText(name, more string) string {
	return "---\nname: " + name + "\ndescription: Does " + name + ".\n" + more + "---\n\nDo it.\n"
}

// skillsProject makes a project with these files.
func skillsProject(t *testing.T, files map[string]string) string {
	t.Helper()
	project := t.TempDir()
	for name, text := range files {
		path := filepath.Join(project, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	}
	return project
}

// treeOf has all of a folder: the text and the mode of a file, or where a link leads.
func treeOf(t *testing.T, folder string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	require.NoError(t, filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		require.NoError(t, err)
		name, err := filepath.Rel(folder, path)
		require.NoError(t, err)
		info, err := entry.Info()
		require.NoError(t, err)
		switch {
		case entry.IsDir():
			tree[filepath.ToSlash(name)] = "folder"
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			require.NoError(t, err)
			tree[filepath.ToSlash(name)] = "-> " + filepath.ToSlash(target)
		default:
			tree[filepath.ToSlash(name)] = info.Mode().String() + " " + textOf(t, path)
		}
		return nil
	}))
	return tree
}

func skillNamed(t *testing.T, all *ProjectSkills, name string) *ProjectSkill {
	t.Helper()
	for i := range all.Skills {
		if all.Skills[i].Name == name {
			return &all.Skills[i]
		}
	}
	require.Fail(t, "no skill", name)
	return nil
}

func TestShareSkills(t *testing.T) {
	project := skillsProject(t, map[string]string{
		".claude/skills/check/SKILL.md":        skillText("check", ""),
		".claude/skills/check/scripts/run.sh":  "make\n",
		".claude/skills/deploy/SKILL.md":       skillText("deploy", "disable-model-invocation: true\n"),
		".agents/skills/notes/SKILL.md":        skillText("notes", ""),
		".claude/skills/same/SKILL.md":         skillText("same", ""),
		".agents/skills/same/SKILL.md":         skillText("same", ""),
		".claude/skills/other/SKILL.md":        skillText("other", "") + "One.\n",
		".claude/skills/other/scripts/deep/x":  "x",
		".agents/skills/other/SKILL.md":        skillText("other", "") + "Two.\n",
		".claude/skills/left-alone/SKILL.md":   skillText("left-alone", ""),
		".claude/skills/no-skill/README.md":    "x",
		".claude/skills/picture/SKILL.md":      skillText("picture", ""),
		".claude/skills/picture/a.png":         "\x89PNG\x00",
		".agents/skills/picture/SKILL.md":      skillText("picture", "") + "More.\n",
		".agents/skills/picture/notes/more.md": "more",
	})
	require.NoError(t, os.Chmod(filepath.Join(project, ".claude/skills/other/scripts/deep/x"), 0o700)) //nolint:gosec // G302: a script.
	before := treeOf(t, project)
	all := ReadProjectSkills(&Places{}, project, twoAgents)
	states := map[string]SkillState{}
	for i := range all.Skills {
		states[all.Skills[i].Name] = all.Skills[i].State
	}
	assert.Equal(t, map[string]SkillState{
		"check": SkillAlone, "deploy": SkillAlone, "notes": SkillAlone, "same": SkillCopied, "other": SkillDiffers, "left-alone": SkillAlone, "picture": SkillDiffers,
	}, states)
	assert.False(t, skillNamed(t, all, "picture").CanTake(PickShared), "Continua could not bring the picture back")

	names := []string{"check", "deploy", "notes", "same", "other", "picture"}
	_, err := all.Share(names, nil)
	require.ErrorIs(t, err, ErrCantShare, "nobody picked one")
	_, err = all.Share(names, map[string]Pick{"other": PickShared, "picture": PickShared})
	require.ErrorIs(t, err, ErrCantShare)
	edit, err := all.Share(names, map[string]Pick{"other": PickShared, "picture": PickClaude})
	require.NoError(t, err)
	require.NoError(t, edit.Try())
	assert.Equal(t, before, treeOf(t, project), "a try changes nothing")
	require.NoError(t, edit.Apply())
	require.ErrorIs(t, edit.Try(), ErrAlready)
	assert.False(t, edit.IsUndone())

	after := treeOf(t, project)
	for path, want := range map[string]string{
		".agents/skills/check": "-> ../../.claude/skills/check", ".agents/skills/deploy": "-> ../../.claude/skills/deploy", ".claude/skills/notes": "-> ../../.agents/skills/notes",
		".claude/skills/same": "-> ../../.agents/skills/same", ".claude/skills/other": "-> ../../.agents/skills/other", ".agents/skills/picture": "-> ../../.claude/skills/picture",
		".claude/skills/left-alone": "folder",
	} {
		assert.Equal(t, want, after[path], path)
	}
	assert.Contains(t, after[".claude/skills/deploy/agents/openai.yaml"], "allow_implicit_invocation: false")
	assert.True(t, onlyUserStarts(filepath.Join(project, ".agents/skills/deploy")))
	for path := range after {
		assert.NotContains(t, path, ".continua")
	}
	again := ReadProjectSkills(&Places{}, project, twoAgents)
	for _, name := range names {
		assert.Equal(t, SkillShared, skillNamed(t, again, name).State, name)
	}
	assert.NotEqual(t, all.Token, again.Token)

	text, err := json.Marshal(edit)
	require.NoError(t, err)
	var kept Edit
	require.NoError(t, json.Unmarshal(text, &kept))
	require.NoError(t, kept.Undo())
	assert.Equal(t, before, treeOf(t, project))
	assert.True(t, kept.IsUndone())
}

func TestShareSkills_Stay(t *testing.T) {
	project := skillsProject(t, map[string]string{
		".claude/skills/commands/SKILL.md":           skillText("commands", "") + "- Diff: !`git diff`\n",
		".claude/skills/block/SKILL.md":              skillText("block", "") + "```!\ngit diff\n```\n",
		".agents/skills/from-codex/SKILL.md":         skillText("from-codex", "") + "!`make`\n",
		".claude/skills/guard/SKILL.md":              skillText("guard", "hooks:\n  PreToolUse:\n    - matcher: Bash\n"),
		".claude/skills/forbids/SKILL.md":            skillText("forbids", "disallowed-tools: Bash\n"),
		".claude/skills/fork/SKILL.md":               skillText("fork", "context: fork\n"),
		".claude/skills/args/SKILL.md":               skillText("args", "") + "Repair $ARGUMENTS.\n",
		".claude/skills/dir/SKILL.md":                skillText("dir", "") + "Run ${CLAUDE_SKILL_DIR}/x.\n",
		".claude/skills/no-name/SKILL.md":            "---\ndescription: x\n---\n",
		".claude/skills/no-head/SKILL.md":            "Do it.\n",
		".claude/skills/bad-head/SKILL.md":           "---\nname: a: b\n---\n",
		".claude/skills/taken/SKILL.md":              skillText("taken", ""),
		".agents/skills/taken/README.md":             "x",
		".claude/skills/folder/SKILL.md":             skillText("two", ""),
		".agents/skills/two/SKILL.md":                skillText("two", ""),
		".claude/skills/policy/SKILL.md":             skillText("policy", "disable-model-invocation: true\n"),
		".claude/skills/policy/agents/openai.yaml":   "interface: {}\n",
		".agents/skills/only-you/SKILL.md":           skillText("only-you", ""),
		".agents/skills/only-you/agents/openai.yaml": onlyUserPolicy,
		".claude/skills/fine/SKILL.md":               skillText("fine", "allowed-tools: Read\n") + "Costs $5 and awk '{print $1}'. Wow!\n",
	})
	outside := skillsProject(t, map[string]string{"far/SKILL.md": skillText("far", "")})
	require.NoError(t, os.Symlink(filepath.Join(outside, "far"), filepath.Join(project, ".claude/skills/far")))
	all := ReadProjectSkills(&Places{}, project, twoAgents)
	stays := map[string]SkillStay{}
	for i := range all.Skills {
		stays[all.Skills[i].Name] = all.Skills[i].Stay
	}
	assert.Equal(t, map[string]SkillStay{
		"commands": StayCommands, "block": StayCommands, "from-codex": StayCommands, "guard": StayGuard, "forbids": StayGuard, "fork": StaySubagent, "args": StayArguments,
		"dir": StayArguments, "no-name": StayHead, "no-head": StayHead, "bad-head": StayHead, "taken": StayTaken, "folder": StayName, "two": StayName, "policy": StayOnlyUser,
		"only-you": StayOnlyUser, "fine": "", "far": StayLink,
	}, stays)
	for name := range stays {
		_, err := all.Share([]string{name}, nil)
		assert.Equal(t, name == "fine", err == nil, name)
	}
	_, err := all.Share([]string{"fine", "none"}, nil)
	require.ErrorIs(t, err, ErrCantShare)

	project = skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".claude/skills/b/SKILL.md": skillText("b", "")})
	assert.Equal(t, SkillShared, ReadProjectSkills(&Places{}, project, []agentlog.Agent{agentlog.ClaudeCode, agentlog.OpenCode}).Skills[0].State, "OpenCode reads this folder")
	require.NoError(t, os.Mkdir(filepath.Join(project, ".agents"), 0o750))
	require.NoError(t, os.Symlink("../.claude/skills", filepath.Join(project, ".agents/skills")))
	assert.Equal(t, SkillShared, ReadProjectSkills(&Places{}, project, twoAgents).Skills[0].State, "the whole folder is a link")
	require.NoError(t, os.Remove(filepath.Join(project, ".agents/skills")))
	require.NoError(t, os.Symlink(outside, filepath.Join(project, ".agents/skills")))
	assert.Equal(t, StayLink, skillNamed(t, ReadProjectSkills(&Places{}, project, twoAgents), "a").Stay, "nothing is written outside of the project")
}

// Nothing of the user goes, whatever happened since they saw it.
// Codex reads .codex/skills and the folders of the user too, and shows two skills with one name.
func TestShareSkills_OfCodex(t *testing.T) {
	project := skillsProject(t, map[string]string{
		".claude/skills/review/SKILL.md":   skillText("review", ""),
		".codex/skills/review/SKILL.md":    skillText("review", "") + "In Codex.\n",
		".claude/skills/check/SKILL.md":    skillText("check", ""),
		".codex/skills/checks/SKILL.md":    skillText("check", ""),
		".claude/skills/notes/SKILL.md":    skillText("notes", ""),
		".claude/skills/mail/SKILL.md":     skillText("mail", ""),
		".claude/skills/alone/SKILL.md":    skillText("alone", ""),
		".codex/skills/trace/SKILL.md":     skillText("trace", ""),
		".codex/skills/.system/x/SKILL.md": skillText("x", ""),
		".claude/skills/linked/SKILL.md":   skillText("linked", ""),
		".claude/skills/three/SKILL.md":    skillText("three", ""),
		".agents/skills/three/SKILL.md":    skillText("three", "") + "Shared.\n",
		".codex/skills/three/SKILL.md":     skillText("three", "") + "In Codex.\n",
	})
	require.NoError(t, os.Symlink("../../.claude/skills/linked", filepath.Join(project, ".codex/skills/linked")))
	home := skillsProject(t, map[string]string{".codex/skills/notes/SKILL.md": skillText("notes", ""), ".agents/skills/post/SKILL.md": skillText("mail", "")})
	places := &Places{CodexFolder: filepath.Join(home, ".codex"), SharedSkills: filepath.Join(home, ".agents/skills")}

	type is struct {
		state SkillState
		stay  SkillStay
	}
	read := func(agents ...agentlog.Agent) map[string]is {
		found := map[string]is{}
		all := ReadProjectSkills(places, project, agents)
		for i := range all.Skills {
			found[all.Skills[i].Name] = is{all.Skills[i].State, all.Skills[i].Stay}
		}
		return found
	}
	assert.Equal(t, map[string]is{
		"review": {SkillStays, StayCodex}, "check": {SkillStays, StayCodex}, "checks": {SkillStays, StayName}, "notes": {SkillStays, StayHome}, "mail": {SkillStays, StayHome},
		"alone": {SkillAlone, ""}, "trace": {SkillAlone, ""}, "linked": {SkillShared, ""}, "three": {SkillDiffers, ""},
	}, read(twoAgents...))
	three := read(agentlog.ClaudeCode, agentlog.Codex, agentlog.Antigravity)
	assert.Equal(t, []is{{SkillAlone, ""}, {SkillStays, StayCodexOnly}, {SkillStays, StayCodex}}, []is{three["linked"], three["trace"], three["review"]}, "Antigravity misses the first two")
	assert.Equal(t, map[string]is{
		"review": {SkillAlone, ""}, "check": {SkillAlone, ""}, "notes": {SkillAlone, ""}, "mail": {SkillAlone, ""}, "alone": {SkillAlone, ""}, "linked": {SkillAlone, ""}, "three": {SkillDiffers, ""},
	}, read(agentlog.ClaudeCode, agentlog.Antigravity), "only Codex reads its folder")

	// What Codex has under this name is switched off, or comes with it, or two of its folders have it.
	other := skillsProject(t, map[string]string{
		".claude/skills/notes/SKILL.md": skillText("notes", ""), ".claude/skills/maker/SKILL.md": skillText("maker", ""),
		".codex/skills/a/SKILL.md": skillText("twice", ""), ".agents/skills/b/SKILL.md": skillText("twice", ""),
	})
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".codex/skills/.system/maker"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".codex/skills/.system/maker/SKILL.md"), []byte(skillText("maker", "")), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte("[[skills.config]]\npath = '"+filepath.Join(home, ".codex/skills/notes/SKILL.md")+"'\nenabled = false\n"), 0o600))
	of := ReadProjectSkills(places, other, twoAgents)
	assert.Equal(t, []SkillStay{StayOff, StayHome, StayName, ""}, []SkillStay{skillNamed(t, of, "notes").Stay, skillNamed(t, of, "maker").Stay, skillNamed(t, of, "a").Stay, skillNamed(t, of, "b").Stay})

	before := treeOf(t, project)
	threeAgents := []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex, agentlog.Antigravity}
	linked, err := ReadProjectSkills(places, project, threeAgents).Share([]string{"linked"}, nil)
	require.NoError(t, err)
	require.NoError(t, linked.Apply())
	assert.Equal(t, "-> ../../.claude/skills/linked", treeOf(t, project)[".agents/skills/linked"])
	assert.Equal(t, is{SkillShared, ""}, read(threeAgents...)["linked"])
	require.NoError(t, linked.Undo())

	// A link with another name is no skill of its own, and a skill that is off by its path in .codex/skills stays off.
	link := filepath.Join(project, ".codex/skills/other-name")
	require.NoError(t, os.Symlink("../../.claude/skills/alone", link))
	of = ReadProjectSkills(places, project, threeAgents)
	assert.False(t, slices.ContainsFunc(of.Skills, func(s ProjectSkill) bool { return s.Name == "other-name" })) //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
	assert.True(t, skillNamed(t, of, "alone").InCodex)
	require.NoError(t, os.Remove(link))
	config := filepath.Join(home, ".codex/config.toml")
	require.NoError(t, os.WriteFile(config, []byte("[[skills.config]]\npath = '"+filepath.Join(project, ".codex/skills/linked/SKILL.md")+"'\nenabled = false\n"), 0o600))
	assert.Equal(t, is{SkillStays, StayOff}, read(threeAgents...)["linked"])

	// The same when the link leads to .agents/skills.
	turned := skillsProject(t, map[string]string{".agents/skills/notes-2/SKILL.md": skillText("notes-2", ""), ".codex/skills/x/SKILL.md": skillText("x", "")})
	require.NoError(t, os.Symlink("../../.agents/skills/notes-2", filepath.Join(turned, ".codex/skills/notes-2")))
	assert.Equal(t, SkillAlone, skillNamed(t, ReadProjectSkills(places, turned, twoAgents), "notes-2").State)
	require.NoError(t, os.WriteFile(config, []byte("[[skills.config]]\npath = '"+filepath.Join(turned, ".codex/skills/notes-2/SKILL.md")+"'\nenabled = false\n"), 0o600))
	assert.Equal(t, StayOff, skillNamed(t, ReadProjectSkills(places, turned, twoAgents), "notes-2").Stay)
	require.NoError(t, os.Remove(config))

	all := ReadProjectSkills(places, project, twoAgents)
	assert.True(t, skillNamed(t, all, "trace").InCodex)
	_, err = all.Share([]string{"review"}, nil)
	require.ErrorIs(t, err, ErrCantShare)
	edit, err := all.Share([]string{"alone", "trace"}, nil)
	require.NoError(t, err)
	require.NoError(t, edit.Apply())
	tree := treeOf(t, project)
	assert.Equal(t, "-> ../../.claude/skills/alone", tree[".agents/skills/alone"])
	assert.Equal(t, "-> ../../.codex/skills/trace", tree[".claude/skills/trace"])
	again := read(twoAgents...)
	assert.Equal(t, []is{{SkillShared, ""}, {SkillShared, ""}}, []is{again["alone"], again["trace"]})
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
}

func TestShareSkills_Changed(t *testing.T) {
	files := map[string]string{".claude/skills/a/SKILL.md": skillText("a", "") + "1\n", ".agents/skills/a/SKILL.md": skillText("a", "") + "2\n", ".claude/skills/b/SKILL.md": skillText("b", "disable-model-invocation: true\n")}
	share := func(t *testing.T) (project string, edit *Edit) {
		project = skillsProject(t, files)
		edit, err := ReadProjectSkills(&Places{}, project, twoAgents).Share([]string{"a", "b"}, map[string]Pick{"a": PickClaude})
		require.NoError(t, err)
		return project, edit
	}
	project, edit := share(t)
	require.NoError(t, os.WriteFile(filepath.Join(project, ".agents/skills/a/new.md"), []byte("new"), 0o600))
	before := treeOf(t, project)
	require.ErrorIs(t, edit.Apply(), ErrChanged)
	assert.Equal(t, before, treeOf(t, project))

	project, edit = share(t)
	require.NoError(t, os.WriteFile(filepath.Join(project, ".agents/skills/b"), []byte("x"), 0o600))
	before = treeOf(t, project)
	require.ErrorIs(t, edit.Apply(), ErrChanged)
	assert.Equal(t, before, treeOf(t, project), "none or all")

	project, edit = share(t)
	require.NoError(t, edit.Apply())
	require.NoError(t, os.WriteFile(filepath.Join(project, ".agents/skills/a/SKILL.md"), []byte(skillText("a", "")+"3\n"), 0o600)) // Through the link.
	require.NoError(t, edit.Undo())
	assert.Contains(t, textOf(t, filepath.Join(project, ".claude/skills/a/SKILL.md")), "3\n", "a later change of the skill stays")
	assert.Contains(t, textOf(t, filepath.Join(project, ".agents/skills/a/SKILL.md")), "2\n")
	assert.NoFileExists(t, filepath.Join(project, ".claude/skills/b/agents"))

	project, edit = share(t)
	require.NoError(t, edit.Apply())
	require.NoError(t, os.Remove(filepath.Join(project, ".agents/skills/b")))
	require.NoError(t, os.Mkdir(filepath.Join(project, ".agents/skills/b"), 0o750))
	require.NoError(t, edit.Undo())
	assert.DirExists(t, filepath.Join(project, ".agents/skills/b"), "the user has another folder there now")
	assert.Contains(t, textOf(t, filepath.Join(project, ".agents/skills/a/SKILL.md")), "2\n", "and the others come back")

	project, edit = share(t)
	require.NoError(t, edit.Apply())
	require.NoError(t, os.Remove(filepath.Join(project, ".agents/skills/a")))
	require.NoError(t, os.Symlink("x", filepath.Join(project, ".agents/skills/a")))
	before = treeOf(t, project)
	require.ErrorIs(t, edit.Undo(), ErrChanged)
	assert.Equal(t, before, treeOf(t, project))
	assert.False(t, edit.IsUndone(), "only Continua has the files")
}

func TestShareSkills_Empty(t *testing.T) {
	project := skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".gitignore": ".claude/\n"})
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	all := ReadProjectSkills(&Places{}, project, twoAgents)
	assert.Equal(t, []string{claudeSkills}, all.Ignored(t.Context()))
	edit, err := all.Share([]string{"a"}, nil)
	require.NoError(t, err)
	require.NoError(t, edit.Apply())
	assert.Equal(t, skillText("a", ""), textOf(t, filepath.Join(project, ".agents/skills/a/SKILL.md")))
	require.NoError(t, edit.Undo())
	assert.NoDirExists(t, filepath.Join(project, ".agents"))
	assert.Empty(t, ReadProjectSkills(&Places{}, t.TempDir(), twoAgents).Skills)
	assert.True(t, strings.HasPrefix(edit.File, project))
}

// skillsApart is one skill with other files on each side.
var skillsApart = map[string]string{".claude/skills/a/SKILL.md": skillText("a", "") + "1\n", ".agents/skills/a/SKILL.md": skillText("a", "") + "2\n"}

// shareAll shares all that can be, and of two the one of Claude Code stays.
func shareAll(t *testing.T, project string) *Edit {
	t.Helper()
	all := ReadProjectSkills(&Places{}, project, twoAgents)
	var names []string
	picks := map[string]Pick{}
	for i := range all.Skills {
		if all.Skills[i].CanShare() {
			names = append(names, all.Skills[i].Name)
			picks[all.Skills[i].Name] = PickClaude
		}
	}
	edit, err := all.Share(names, picks)
	require.NoError(t, err)
	return edit
}

func TestShareSkills_ExactlyBack(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, at func(string) string){
		"modes and an empty folder": func(t *testing.T, at func(string) string) {
			require.NoError(t, os.MkdirAll(at(".agents/skills/a/out/deep"), 0o700))
			require.NoError(t, os.Chmod(at(".agents/skills/a"), 0o710)) //nolint:gosec // G302: that is the test.
		},
		"the folder with the skills is a link": func(t *testing.T, at func(string) string) {
			require.NoError(t, os.RemoveAll(at(".agents/skills/a")))
			require.NoError(t, os.Rename(at(".agents/skills"), at("team")))
			require.NoError(t, os.Symlink("../team", at(".agents/skills")))
		},
		"the folder above it is a link": func(t *testing.T, at func(string) string) {
			require.NoError(t, os.RemoveAll(at(".agents")))
			require.NoError(t, os.Mkdir(at("team"), 0o700))
			require.NoError(t, os.Symlink("team", at(".agents")))
		},
		"an empty folder for the skills": func(t *testing.T, at func(string) string) {
			require.NoError(t, os.RemoveAll(at(".agents/skills/a")))
		},
		"an empty folder for the policy": func(t *testing.T, at func(string) string) {
			require.NoError(t, os.WriteFile(at(".claude/skills/a/SKILL.md"), []byte(skillText("a", "disable-model-invocation: true\n")), 0o600))
			require.NoError(t, os.RemoveAll(at(".agents")))
			require.NoError(t, os.Mkdir(at(".claude/skills/a/agents"), 0o700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := skillsProject(t, skillsApart)
			prepare(t, func(path string) string { return filepath.Join(project, filepath.FromSlash(path)) })
			modes := func() map[string]fs.FileMode {
				found := map[string]fs.FileMode{}
				require.NoError(t, filepath.WalkDir(project, func(path string, entry fs.DirEntry, _ error) error {
					info, err := entry.Info()
					found[path] = info.Mode()
					return err
				}))
				return found
			}
			before, modesBefore := treeOf(t, project), modes()
			edit := shareAll(t, project)
			require.NoError(t, edit.Apply())
			assert.Equal(t, SkillShared, ReadProjectSkills(&Places{}, project, twoAgents).Skills[0].State)
			require.NoError(t, edit.Undo())
			assert.Equal(t, before, treeOf(t, project))
			assert.Equal(t, modesBefore, modes())
			require.NoError(t, edit.Undo(), "a second time changes nothing")
			assert.Equal(t, before, treeOf(t, project))
		})
	}
}

// An undo that had to end in the middle goes on later.
func TestShareSkills_UndoAgain(t *testing.T) {
	project := skillsProject(t, map[string]string{
		".claude/skills/a/SKILL.md": skillText("a", "") + "1\n", ".agents/skills/a/SKILL.md": skillText("a", "") + "2\n",
		".claude/skills/b/SKILL.md": skillText("b", "") + "1\n", ".agents/skills/b/SKILL.md": skillText("b", "") + "2\n",
	})
	before := treeOf(t, project)
	edit := shareAll(t, project)
	require.NoError(t, edit.Apply())
	require.NoError(t, edit.Links[1].undo(project))
	assert.False(t, edit.IsUndone())
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
	assert.True(t, edit.IsUndone())

	// The user took the link away. Only Continua has the files that stood there.
	require.NoError(t, edit.Apply())
	require.NoError(t, os.Remove(edit.Links[0].Path))
	require.NoError(t, os.Remove(edit.Links[1].Path))
	assert.False(t, edit.IsUndone())
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
}

// What Continua could not bring back, or what is a part of the other folder, never goes.
func TestShareSkills_CantGo(t *testing.T) {
	for name, tt := range map[string]struct {
		file, text string
		link       bool
	}{
		"a key in an option":      {file: "x.sh", text: "curl -u admin:hunter2 https://x\n"},
		"a file with logins":      {file: "x.txt", text: "machine x login y password zz1122\n"},
		"a short password":        {file: "x.sh", text: "export PASS=abc\n"},
		"a file for settings":     {file: ".env.local", text: "A=1\n"},
		"a file with a key":       {file: "server.key", text: "x\n"},
		"a name that is no UTF-8": {file: "b\xff.md", text: "x\n"},
		"a link":                  {file: "x", text: "SKILL.md", link: true},
		"a password in a call":    {file: "x.sh", text: "docker login -u me -p hunter2\n"},
		"one without a space":     {file: "x.sh", text: "mysql -phunter2 -u root\n"},
		"a token by its name":     {file: "x.sh", text: "GITHUB_PAT=abcd1234efgh5678\n"},
		"a login over some lines": {file: "x.txt", text: "machine x\nlogin y\npassword zz1122\n"},
		"a file with secrets":     {file: "secrets.yaml", text: "a: b\n"},
		"another one":             {file: ".git-credentials", text: "x\n"},
	} {
		t.Run(name, func(t *testing.T) {
			project := skillsProject(t, skillsApart)
			path := filepath.Join(project, ".agents/skills/a", tt.file)
			if tt.link {
				require.NoError(t, os.Symlink(tt.text, path))
			} else if err := os.WriteFile(path, []byte(tt.text), 0o600); err != nil {
				t.Skip("this file system has no such name")
			}
			skill := ReadProjectSkills(&Places{}, project, twoAgents).Skills[0]
			assert.Equal(t, []bool{false, true}, []bool{skill.CanTake(PickClaude), skill.CanTake(PickShared)})
		})
	}
	project := skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".agents/skills/a/more.md": "x"})
	require.NoError(t, os.Symlink("../../../.claude/skills/a/SKILL.md", filepath.Join(project, ".agents/skills/a/SKILL.md")))
	assert.Equal(t, StayByHand, ReadProjectSkills(&Places{}, project, twoAgents).Skills[0].Stay, "one is a part of the other")
	project = skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", "") + "1", ".agents/skills/a/SKILL.md": skillText("a", ""), ".agents/skills/a/ro/x": "x"})
	readOnly := filepath.Join(project, ".agents/skills/a/ro")
	require.NoError(t, os.Chmod(readOnly, 0o500)) //nolint:gosec // G302: a folder.
	skill := ReadProjectSkills(&Places{}, project, twoAgents).Skills[0]
	assert.False(t, skill.CanTake(PickClaude), "nobody may delete what is in this folder")
	require.NoError(t, os.Chmod(readOnly, 0o700)) //nolint:gosec // G302: as above.
	project = skillsProject(t, skillsApart)
	require.NoError(t, os.MkdirAll(filepath.Join(project, ".claude/skills/c"), 0o700))
	require.NoError(t, os.Symlink("../../../.agents/skills/a/SKILL.md", filepath.Join(project, ".claude/skills/c/more.md")))
	skill = ReadProjectSkills(&Places{}, project, twoAgents).Skills[0]
	assert.Equal(t, []bool{false, true}, []bool{skill.CanTake(PickClaude), skill.CanTake(PickShared)}, "another skill has a part of it")
	for target, want := range map[string]SkillStay{"nowhere": StayLink, "skills": StayTaken} {
		project = skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".agents/x": ""})
		require.NoError(t, os.Symlink(target, filepath.Join(project, ".agents/skills")))
		assert.Equal(t, want, ReadProjectSkills(&Places{}, project, twoAgents).Skills[0].Stay, target)
	}
}

// No agent gets a skill without what holds it back for another one.
func TestShareSkills_Protected(t *testing.T) {
	onlyUser := skillText("a", "disable-model-invocation: true\n")
	both := map[string]string{".claude/skills/a/SKILL.md": onlyUser + "1\n", ".agents/skills/a/SKILL.md": onlyUser + "2\n", ".agents/skills/a/agents/openai.yaml": onlyUserPolicy}
	project := skillsProject(t, both)
	before := treeOf(t, project)
	edit := shareAll(t, project)
	require.NoError(t, edit.Apply())
	assert.True(t, onlyUserStarts(filepath.Join(project, ".agents/skills/a")))
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
	delete(both, ".agents/skills/a/agents/openai.yaml")
	assert.Equal(t, StayOnlyUser, ReadProjectSkills(&Places{}, skillsProject(t, both), twoAgents).Skills[0].Stay)

	alone := map[string]string{".claude/skills/a/SKILL.md": onlyUser}
	withAntigravity := []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex, agentlog.Antigravity}
	assert.Equal(t, StayOnlyUser, ReadProjectSkills(&Places{}, skillsProject(t, alone), withAntigravity).Skills[0].Stay)

	home := t.TempDir()
	places := &Places{ClaudeFolder: filepath.Join(home, ".claude"), CodexFolder: filepath.Join(home, ".codex")}
	for text, want := range map[string]SkillStay{
		`{"skillOverrides":{"a":"off"}}`:                  StayOff,
		`{"skillOverrides":{"a":"user-invocable-only"}}`:  StayOff,
		`{"skillOverrides":{"b":"off","a":"on"}}`:         "",
		`{"permissions":{"deny":["Skill(a)"]}}`:           StayOff,
		`{"permissions":{"deny":["Skill(a:*)"]}}`:         StayOff,
		`{"permissions":{"deny":["Skill(a *)"]}}`:         StayOff,
		`{"permissions":{"deny":["Skill"]}}`:              StayOff,
		`{"permissions":{"ask":["Skill(a)"]}}`:            StayOff,
		`{"permissions":{"deny":["Skill(b)","Bash(a)"]}}`: "",
	} {
		project = skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".claude/settings.json": text})
		assert.Equal(t, want, ReadProjectSkills(places, project, twoAgents).Skills[0].Stay, text)
		require.NoError(t, os.MkdirAll(filepath.Join(project, ".agents/skills/a"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(project, ".agents/skills/a/SKILL.md"), []byte(skillText("a", "")+"2\n"), 0o600))
		assert.Equal(t, want, ReadProjectSkills(places, project, twoAgents).Skills[0].Stay, text)
	}
	project = skillsProject(t, map[string]string{".agents/skills/a/SKILL.md": skillText("a", "")})
	require.NoError(t, os.Mkdir(places.CodexFolder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(places.CodexFolder, "config.toml"), []byte("[[skills.config]]\nname = \"a\"\nenabled = false\n"), 0o600))
	assert.Equal(t, StayOff, ReadProjectSkills(places, project, twoAgents).Skills[0].Stay)

	project = skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("same", ""), ".claude/skills/b/SKILL.md": skillText("same", "")})
	assert.Equal(t, StayName, ReadProjectSkills(&Places{}, project, twoAgents).Skills[0].Stay, "Codex would get two with one name")
}

// The folder of a later save is a newer one, so it comes back first.
func TestShareSkills_TwoSaves(t *testing.T) {
	project := skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", "") + "1\n", ".claude/skills/b/SKILL.md": skillText("b", "")})
	before := treeOf(t, project)
	share := func(name string) *Edit {
		edit, err := ReadProjectSkills(&Places{}, project, twoAgents).Share([]string{name}, map[string]Pick{name: PickClaude})
		require.NoError(t, err)
		require.NoError(t, edit.Apply())
		return edit
	}
	first, second := share("a"), share("b")
	require.NoError(t, first.Undo(second))
	assert.Equal(t, SkillShared, skillNamed(t, ReadProjectSkills(&Places{}, project, twoAgents), "b").State)
	require.NoError(t, second.Undo())
	assert.Equal(t, before, treeOf(t, project), "the folders go with the last link")

	link := filepath.Join(project, ".agents/skills/a")
	first = share("a")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Mkdir(link, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(link, "SKILL.md"), []byte(skillText("a", "")+"new\n"), 0o600))
	second = share("a")
	require.ErrorIs(t, first.Undo(second), ErrLater)
	require.NoError(t, second.Undo())
	assert.Contains(t, textOf(t, filepath.Join(link, "SKILL.md")), "new\n")
	require.NoError(t, first.Undo(second))
	assert.Contains(t, textOf(t, filepath.Join(link, "SKILL.md")), "new\n", "that folder is one of the user")
}

// A crash between two steps leaves the folder aside, and Undo finds it.
func TestShareSkills_Crash(t *testing.T) {
	project := skillsProject(t, skillsApart)
	before := treeOf(t, project)
	edit := shareAll(t, project)
	link := &edit.Links[0]
	require.NoError(t, os.Mkdir(link.Aside, 0o700))
	require.NoError(t, os.Rename(link.Path, link.old()))
	assert.True(t, edit.IsHalfDone())
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
	assert.False(t, edit.IsHalfDone())

	require.NoError(t, link.make(project)) // A crash after the link.
	assert.False(t, edit.IsUndone())
	require.NoError(t, edit.Undo())
	assert.Equal(t, before, treeOf(t, project))
}

func TestWithoutSecrets_Logins(t *testing.T) {
	for text, want := range map[string]string{
		"See https://docs.docker.com and run docker run --user 1000:1000 image": "",
		"curl --user 1000:1000 x":               "",
		"curl -u a:b https://abc.example/b":     "curl -u a:" + SecretText + " https://abc.example/b",
		"curl -u a:b1 x; curl -u 'c:d2' y":      "curl -u a:" + SecretText + " x; curl -u 'c:" + SecretText + "' y",
		"curl -u $NAME:$KEY x":                  "",
		"- machine x login y password zz1122\n": "- machine x login y password " + SecretText + "\n",
	} {
		if want == "" {
			want = text
		}
		assert.Equal(t, want, WithoutSecrets(text))
		assert.Equal(t, want != text, countSecrets(text) > 0, text)
	}
}
