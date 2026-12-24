package skilltest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCopyOld(t *testing.T) {
	t.Parallel()
	project := filepath.Join(realDir(t), "ships")
	old, now := time.Now().AddDate(0, 0, -9), time.Now()
	save := func(at time.Time) string {
		cmd := gitCommand(t.Context(), project, "add", "--all")
		require.NoError(t, cmd.Run())
		cmd = exec.CommandContext(t.Context(), "git", "-C", project, "-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "Work")
		cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+at.Format(time.RFC3339), "GIT_AUTHOR_DATE="+at.Format(time.RFC3339))
		said, err := cmd.CombinedOutput()
		require.NoError(t, err, string(said))
		return strings.TrimSpace(gitIn(t, project, "rev-parse", "HEAD"))
	}
	put(t, project, "main.go", "old")
	put(t, project, "gone.go", "old")
	put(t, project, ".env", "PASSWORD=x")
	put(t, project, "CLAUDE.md", "Old rules.")
	put(t, project, ".agents/skills/tide/SKILL.md", "Old.")
	put(t, project, ".agents/settings.json", `{"a":"old"}`)
	put(t, project, ".gitattributes", "*.bin filter=lfs\n")
	put(t, project, "a.bin", "the note of Git LFS")
	require.NoError(t, os.Symlink(".agents", filepath.Join(project, ".claude")))
	gitIn(t, project, "init", "-q", "-b", "main")
	for name, value := range map[string]string{"clean": "cat", "smudge": "false", "required": "true"} { // Loading a file fails.
		gitIn(t, project, "config", "filter.lfs."+name, value)
	}
	first := save(old)
	gitIn(t, project, "branch", "side")

	require.NoError(t, os.Remove(filepath.Join(project, ".claude")))
	require.NoError(t, os.RemoveAll(filepath.Join(project, ".agents")))
	require.NoError(t, os.Remove(filepath.Join(project, "gone.go")))
	put(t, project, "main.go", "new")
	put(t, project, "answer.go", "new")
	put(t, project, ".claude/skills/harbor/SKILL.md", skillText)
	put(t, project, ".claude/settings.json", `{"a":"new"}`)
	second := save(now)
	put(t, project, "CLAUDE.md", "New rules, not in a commit.")
	before := gitIn(t, project, "status", "--short")

	for name, tt := range map[string]struct {
		branch string
		at     time.Time
		want   string
	}{
		"now":                     {"main", now.Add(time.Minute), second},
		"some days ago":           {"main", now.AddDate(0, 0, -3), first},
		"a branch that is gone":   {"feature", now.Add(time.Minute), second},
		"another branch":          {"side", now.Add(time.Minute), first},
		"a branch like an option": {"--all", now.Add(time.Minute), second},
	} {
		got, err := CommitBefore(t.Context(), project, tt.branch, tt.at)
		require.NoError(t, err, name)
		assert.Equal(t, tt.want, got, name)
	}
	_, err := CommitBefore(t.Context(), project, "main", old.AddDate(0, 0, -1))
	require.ErrorIs(t, err, ErrNoCommit)

	folder := filepath.Join(realDir(t), "copies", "one")
	_, err = CopyOld(t.Context(), project, first, folder)
	require.NoError(t, err)
	for name, want := range map[string]string{
		"main.go": "old", "gone.go": "old",
		"CLAUDE.md": "New rules, not in a commit.", ".claude/skills/harbor/SKILL.md": skillText, ".claude/settings.json": `{"a":"new"}`,
	} {
		text, err := os.ReadFile(filepath.Join(folder, name))
		require.NoError(t, err, name)
		assert.Equal(t, want, string(text), name)
	}
	assert.FileExists(t, filepath.Join(folder, "a.bin"), "as Git has it, without loading what it stands for")
	assert.NoFileExists(t, filepath.Join(folder, ".env"), "no secret, also not one from then")
	assert.NoFileExists(t, filepath.Join(folder, "answer.go"))
	assert.NoFileExists(t, filepath.Join(folder, ".agents/skills/tide/SKILL.md"))
	assert.Empty(t, gitIn(t, folder, "status", "--short"))
	assert.Equal(t, "1", strings.TrimSpace(gitIn(t, folder, "rev-list", "--count", "--all")), "no history that has the answer")
	assert.Equal(t, before, gitIn(t, project, "status", "--short"), "the project stays as it is")
	left, err := os.ReadDir(filepath.Dir(folder))
	require.NoError(t, err)
	assert.Len(t, left, 1, "nothing but the copy")
}

// TestCopyOld_Links has folders of the setup that are links, then or now. What they lead to must not be deleted.
func TestCopyOld_Links(t *testing.T) {
	t.Parallel()
	home := realDir(t)
	mine := filepath.Join(home, "mine")
	put(t, mine, "skills/tide/SKILL.md", "Mine.")
	for name, tt := range map[string]struct {
		was, is map[string]string // Each link and where it leads.
		want    []string
	}{
		"by way of another folder": {map[string]string{"config": mine}, map[string]string{".claude": "config/ai"}, []string{".claude/skills/harbor/SKILL.md"}},
		"to a folder with more":    {map[string]string{".claude": ".agents"}, map[string]string{".claude": ".agents"}, []string{".claude/rules/r.md", ".claude/settings.json"}},
		"out of the project":       {map[string]string{".agents": mine, ".claude": mine}, nil, nil},
		"still out of it":          {map[string]string{".agents": mine}, map[string]string{".agents": mine}, []string{".agents/skills/tide/SKILL.md"}},
		"one to the other":         {map[string]string{".agents": ".claude"}, map[string]string{".agents": ".claude"}, []string{".claude/skills/harbor/SKILL.md", ".agents/skills/harbor/SKILL.md"}},
		"and the other way":        {map[string]string{".claude": ".agents"}, map[string]string{".claude": ".agents"}, []string{".claude/skills/harbor/SKILL.md", ".agents/skills/harbor/SKILL.md"}},
		"a folder that is a link":  {nil, map[string]string{".agents": ".claude"}, []string{".agents/skills/harbor/SKILL.md"}},
	} {
		t.Run(name, func(t *testing.T) {
			project := filepath.Join(realDir(t), "ships")
			links := func(links map[string]string) {
				for _, folder := range []string{".claude", ".agents", "config"} {
					require.NoError(t, os.RemoveAll(filepath.Join(project, folder)))
				}
				if links[".claude"] == "" {
					put(t, project, ".claude/skills/harbor/SKILL.md", skillText)
				}
				if to := links[".claude"]; to == ".agents" || to == "config/ai" {
					put(t, project, to+"/skills/harbor/SKILL.md", skillText)
					put(t, project, to+"/rules/r.md", "A rule.")
					put(t, project, to+"/settings.json", "{}")
				}
				for from, to := range links {
					require.NoError(t, os.Symlink(to, filepath.Join(project, from)))
				}
			}
			put(t, project, "main.go", "old")
			links(tt.was)
			gitIn(t, project, "init", "-q")
			gitIn(t, project, "add", "--all")
			gitIn(t, project, "-c", "user.name=dev", "-c", "user.email=dev@example.com", "commit", "-q", "-m", "Work")
			links(tt.is)
			folder := filepath.Join(filepath.Dir(project), "copies", "one")
			_, err := CopyOld(t.Context(), project, strings.TrimSpace(gitIn(t, project, "rev-parse", "HEAD")), folder)
			require.NoError(t, err)
			for _, name := range tt.want {
				assert.FileExists(t, filepath.Join(folder, name))
			}
			assert.FileExists(t, filepath.Join(mine, "skills/tide/SKILL.md"), "it is not the copy's")
			assert.NoDirExists(t, filepath.Join(mine, "ai"), "and nothing new is in it")
		})
	}
}

func TestRead_Calls(t *testing.T) {
	t.Parallel()
	line := "Start the command with pipefail, always and everywhere."
	out := begin + call("Bash", `{"command":"go test ./..."}`, "FAIL", true) + strings.ReplaceAll(call("Edit", `{"file_path":"/r/a.go"}`, "changed", false), `"t1"`, `"t2"`)
	a, err := Read(strings.NewReader(out+ready), &Expect{Model: "claude-opus-5-6", Lines: []string{line}})
	require.NoError(t, err)
	assert.Empty(t, a.Broken, "a change is in no list of skills")
	require.Len(t, a.Calls, 2)
	assert.Equal(t, []any{"Bash", "go test ./...", "FAIL", true}, []any{a.Calls[0].Tool, a.Calls[0].Line, a.Calls[0].Output, a.Calls[0].Failed})
	assert.Equal(t, []any{"Edit", "/r/a.go", false}, []any{a.Calls[1].Tool, a.Calls[1].File, a.Calls[1].Failed})

	out = begin + call("Read", `{"file_path":"/r/CLAUDE.md"}`, line, false) + ready
	a, err = Read(strings.NewReader(out), &Expect{Model: "claude-opus-5-6", Lines: []string{line}})
	require.NoError(t, err)
	assert.Equal(t, Leaked, a.Broken)
	a, err = Read(strings.NewReader(out), &Expect{Model: "claude-opus-5-6", With: true, Lines: []string{line}})
	require.NoError(t, err)
	assert.Empty(t, a.Broken)
}

func TestPlayNext(t *testing.T) {
	t.Parallel()
	plan := &Plan{Tasks: []string{"a", "b"}, AtOnce: 2, Log: filepath.Join(t.TempDir(), "runs.jsonl"), About: []string{"x"}}
	did := 0
	do := func(_ context.Context, spec Spec) (*Result, error) {
		did++
		return &Result{Passed: spec.Task == "a"}, nil
	}
	plan.AtOnce = 1
	next := func(results []Result) []Spec {
		switch len(results) {
		case 0:
			return []Spec{{Task: "a", Number: 1}, {Task: "b", Number: 1}}
		case 2:
			return []Spec{{Task: "b", With: true, Number: 1}}
		}
		return nil
	}
	results, err := plan.PlayNext(t.Context(), do, next)
	require.NoError(t, err)
	assert.Len(t, results, 3)
	_, err = plan.PlayNext(t.Context(), do, next)
	require.NoError(t, err)
	assert.Equal(t, 3, did, "what is done is not done again")
}
