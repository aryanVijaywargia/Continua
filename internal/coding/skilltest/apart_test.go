package skilltest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApart(t *testing.T) {
	t.Parallel()
	const ignored = ".gitignore"
	for name, one := range map[string]struct {
		rules, folder string
		// change comes after a first commit with the rules.
		change func(t *testing.T, project string)
		want   bool
	}{
		"ignored":                    {rules: "data/", folder: "data", want: true},
		"in one that is ignored":     {rules: ".claude/continua", folder: ".claude/continua/a/data", want: true},
		"beside the skills":          {rules: ".claude", folder: ".claude/data", want: true},
		"not ignored":                {rules: "other", folder: "data"},
		"only its files are ignored": {rules: "*.db", folder: "data"},
		"the project":                {rules: "*", folder: "."},
		"in the skills":              {rules: ".claude", folder: ".claude/skills/data"},
		"above the skills":           {rules: ".claude", folder: ".claude"},
		"in packages":                {rules: "node_modules", folder: "web/node_modules/.cache/data"},
		"in the folder of Git":       {rules: "x", folder: ".git/data"},
		"has a file in Git": {rules: "data/", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			gitIn(t, project, "add", "--force", "data/coding.db")
		}},
		"had one": {rules: "data/", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			gitIn(t, project, "add", "--force", "data/coding.db")
			gitIn(t, project, "commit", "-q", "-m", "Oh")
			gitIn(t, project, "rm", "-q", "--cached", "data/coding.db")
			gitIn(t, project, "commit", "-q", "-m", "Out")
		}},
		"had one on another branch": {rules: "data/", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			gitIn(t, project, "checkout", "-q", "-b", "old")
			gitIn(t, project, "add", "--force", "data/coding.db")
			gitIn(t, project, "commit", "-q", "-m", "Oh")
			gitIn(t, project, "checkout", "-q", "-")
			require.NoError(t, os.MkdirAll(filepath.Join(project, "data"), 0o700))
		}},
		"had one on a branch that was merged": {rules: "data/", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			gitIn(t, project, "checkout", "-q", "-b", "old")
			gitIn(t, project, "add", "--force", "data/coding.db")
			gitIn(t, project, "commit", "-q", "-m", "Oh")
			gitIn(t, project, "rm", "-q", "--cached", "data/coding.db")
			gitIn(t, project, "commit", "-q", "-m", "Out")
			gitIn(t, project, "checkout", "-q", "-")
			gitIn(t, project, "merge", "-q", "--no-ff", "-m", "Merge", "old")
			gitIn(t, project, "branch", "-q", "-D", "old")
		}},
		"had one with other letters": {rules: "[dD]ata/", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(project, "Data"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(project, "Data/a.txt"), nil, 0o600))
			gitIn(t, project, "add", "--force", "Data/a.txt")
		}},
		"the skills are a link to it": {rules: ".claude\ndata", folder: "data", change: func(t *testing.T, project string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(project, "data/skills"), 0o700))
			require.NoError(t, os.MkdirAll(filepath.Join(project, ".claude"), 0o700))
			require.NoError(t, os.Symlink("../data/skills", filepath.Join(project, ".claude/skills")))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project := filepath.Join(t.TempDir(), "shop")
			require.NoError(t, os.MkdirAll(project, 0o700))
			gitIn(t, project, "init", "-q")
			gitIn(t, project, "config", "user.name", "Tester")
			gitIn(t, project, "config", "user.email", "tester@example.com")
			require.NoError(t, os.WriteFile(filepath.Join(project, ignored), []byte(one.rules+"\n"), 0o600))
			gitIn(t, project, "add", "--force", ignored)
			gitIn(t, project, "commit", "-q", "-m", "Work")
			folder := filepath.Join(project, one.folder)
			require.NoError(t, os.MkdirAll(folder, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(folder, "coding.db"), nil, 0o600))
			if one.change != nil {
				one.change(t, project)
			}
			assert.Equal(t, one.want, Apart(t.Context(), project, folder) == nil)
			linked := project + "-link" // The names are not the same, and the places are.
			require.NoError(t, os.Symlink(project, linked))
			assert.True(t, IsWithin(linked, folder))
			assert.Equal(t, one.want, Apart(t.Context(), linked, folder) == nil)
		})
	}
	folder := t.TempDir()
	require.NoError(t, Apart(t.Context(), folder, filepath.Dir(folder)), "a folder with the project in it")
	assert.False(t, IsWithin(folder, filepath.Dir(folder)))
	assert.False(t, IsWithin(folder, folder+"-2/not/there"))
	assert.True(t, IsWithin(folder, filepath.Join(folder, "not/there")))
	assert.False(t, IsWithin(filepath.Join(folder, "gone"), folder))
}
