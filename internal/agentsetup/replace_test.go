package agentsetup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReplaceAll(t *testing.T) {
	text := func(s string) *string { return &s }
	project := t.TempDir()
	path := func(name string) string { return filepath.Join(project, name) }
	require.NoError(t, os.WriteFile(path("SKILL.md"), []byte("old"), 0o640))
	require.NoError(t, os.WriteFile(path("run.sh"), []byte("echo old"), 0o755)) //nolint:gosec // G306: a program.
	files := []Replacement{
		{File: path("SKILL.md"), Project: project, Before: text("old"), After: text("new")},
		{File: path("run.sh"), Project: project, Before: text("echo old"), After: text("echo new")},
		{File: path("references/more.md"), Project: project, After: text("more")},
	}
	require.NoError(t, ReplaceAll(files))
	assert.Equal(t, "new", textOf(t, path("SKILL.md")))
	assert.Equal(t, "more", textOf(t, path("references/more.md")))
	info, err := os.Stat(path("run.sh"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	require.NoError(t, ReplaceAll(files), "a server that ended before it stored this can go on")

	back := make([]Replacement, 0, len(files))
	for i := range files {
		back = append(back, files[i].Back())
	}
	// Another text in one file keeps all of them as they are.
	require.NoError(t, os.WriteFile(path("run.sh"), []byte("echo mine"), 0o755)) //nolint:gosec // G306: as above.
	require.ErrorIs(t, ReplaceAll(back), ErrChanged)
	assert.Equal(t, "new", textOf(t, path("SKILL.md")))
	require.NoError(t, os.WriteFile(path("run.sh"), []byte("echo new"), 0o755)) //nolint:gosec // G306: as above.
	require.NoError(t, ReplaceAll(back))
	assert.Equal(t, "old", textOf(t, path("SKILL.md")))
	assert.Equal(t, "echo old", textOf(t, path("run.sh")))
	assert.NoFileExists(t, path("references/more.md"))

	left, err := os.ReadDir(project)
	require.NoError(t, err)
	assert.Len(t, left, 3, "no other file stays")
}

func TestReplaceAll_Refuses(t *testing.T) {
	text := func(s string) *string { return &s }
	project, other := t.TempDir(), t.TempDir()
	outside := filepath.Join(other, "SKILL.md")
	require.NoError(t, os.WriteFile(outside, []byte("old"), 0o600))
	require.NoError(t, os.Symlink(other, filepath.Join(project, "linked")))
	require.NoError(t, os.Symlink(outside, filepath.Join(project, "link.md")))
	for name, tt := range map[string]struct {
		file Replacement
		want error
	}{
		"a file in a linked folder":  {Replacement{File: filepath.Join(project, "linked/SKILL.md"), Project: project, Before: text("old"), After: text("new")}, ErrOutside},
		"a new one in such a folder": {Replacement{File: filepath.Join(project, "linked/new.md"), Project: project, After: text("new")}, ErrOutside},
		"a link":                     {Replacement{File: filepath.Join(project, "link.md"), Project: project, Before: text("old"), After: text("new")}, ErrChanged},
		"a file that is gone":        {Replacement{File: filepath.Join(project, "gone.md"), Project: project, Before: text("old"), After: text("new")}, ErrChanged},
		"a file that is there now":   {Replacement{File: outside, After: text("new")}, ErrChanged},
		"no text":                    {Replacement{File: outside, Before: text("old"), After: text("\xff")}, ErrUnknownForm},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, ReplaceAll([]Replacement{tt.file}), tt.want)
			assert.Equal(t, "old", textOf(t, outside))
		})
	}
	assert.NoFileExists(t, filepath.Join(other, "new.md"))
}
