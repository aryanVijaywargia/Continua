package agentsetup

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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
	all := ReadProjectSkills(project, twoAgents)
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
	again := ReadProjectSkills(project, twoAgents)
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
	all := ReadProjectSkills(project, twoAgents)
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
	assert.Equal(t, SkillShared, ReadProjectSkills(project, []agentlog.Agent{agentlog.ClaudeCode, agentlog.OpenCode}).Skills[0].State, "OpenCode reads this folder")
	require.NoError(t, os.Mkdir(filepath.Join(project, ".agents"), 0o750))
	require.NoError(t, os.Symlink("../.claude/skills", filepath.Join(project, ".agents/skills")))
	assert.Equal(t, SkillShared, ReadProjectSkills(project, twoAgents).Skills[0].State, "the whole folder is a link")
	require.NoError(t, os.Remove(filepath.Join(project, ".agents/skills")))
	require.NoError(t, os.Symlink(outside, filepath.Join(project, ".agents/skills")))
	assert.Equal(t, StayLink, skillNamed(t, ReadProjectSkills(project, twoAgents), "a").Stay, "nothing is written outside of the project")
}

// Nothing of the user goes, whatever happened since they saw it.
func TestShareSkills_Changed(t *testing.T) {
	files := map[string]string{".claude/skills/a/SKILL.md": skillText("a", "") + "1\n", ".agents/skills/a/SKILL.md": skillText("a", "") + "2\n", ".claude/skills/b/SKILL.md": skillText("b", "disable-model-invocation: true\n")}
	share := func(t *testing.T) (project string, edit *Edit) {
		project = skillsProject(t, files)
		edit, err := ReadProjectSkills(project, twoAgents).Share([]string{"a", "b"}, map[string]Pick{"a": PickClaude})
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
	before = treeOf(t, project)
	require.ErrorIs(t, edit.Undo(), ErrChanged)
	assert.Equal(t, before, treeOf(t, project))
}

func TestShareSkills_Empty(t *testing.T) {
	project := skillsProject(t, map[string]string{".claude/skills/a/SKILL.md": skillText("a", ""), ".gitignore": ".claude/\n"})
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	all := ReadProjectSkills(project, twoAgents)
	assert.True(t, all.IgnoresSkills(t.Context()))
	edit, err := all.Share([]string{"a"}, nil)
	require.NoError(t, err)
	require.NoError(t, edit.Apply())
	assert.Equal(t, skillText("a", ""), textOf(t, filepath.Join(project, ".agents/skills/a/SKILL.md")))
	require.NoError(t, edit.Undo())
	assert.NoDirExists(t, filepath.Join(project, ".agents"))
	assert.Empty(t, ReadProjectSkills(t.TempDir(), twoAgents).Skills)
	assert.True(t, strings.HasPrefix(edit.File, project))
}
