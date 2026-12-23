package agentsetup

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdvice(t *testing.T) {
	const part = AdviceHeading + "\n\n"
	for name, tt := range map[string]struct{ before, want string }{
		"an empty file":           {"", part + "- Run `make test`.\n"},
		"a file":                  {"# Never do\n\n- push\n", "# Never do\n\n- push\n\n" + part + "- Run `make test`.\n"},
		"a file with no end":      {"# A\ntext", "# A\ntext\n\n" + part + "- Run `make test`.\n"},
		"a Windows file":          {"# A\r\ntext\r\n", "# A\r\ntext\r\n\r\n" + strings.ReplaceAll(part, "\n", "\r\n") + "- Run `make test`.\r\n"},
		"our part":                {part + "- a\n\n## Next\n\n- b\n", part + "- a\n- Run `make test`.\n\n## Next\n\n- b\n"},
		"our part with no end":    {part + "- a", part + "- a\n- Run `make test`.\n"},
		"the heading in a block":  {"```\n" + part + "```\n", "```\n" + part + "```\n\n" + part + "- Run `make test`.\n"},
		"a comment with headings": {part + "- a\n\n```\n# comment\n```\n", part + "- a\n\n```\n# comment\n```\n- Run `make test`.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			edit := Advice("", fileWith(t, "CLAUDE.md", tt.before), "Run\n`make test`.")
			require.NoError(t, edit.Try())
			assert.Equal(t, tt.before, textOf(t, edit.File))
			require.NoError(t, edit.Apply())
			assert.Equal(t, tt.want, textOf(t, edit.File))
			require.ErrorIs(t, Advice("", edit.File, "Run `make test`.").Apply(), ErrAlready)
			assert.False(t, edit.IsUndone())
			back := kept(t, edit)
			require.NoError(t, back.Undo())
			// A line that had no end keeps the one that it got.
			assert.Equal(t, strings.TrimRight(tt.before, "\n"), strings.TrimRight(textOf(t, edit.File), "\n"))
			assert.True(t, back.IsUndone())
			require.NoError(t, back.Undo(), "nothing is there to undo")
		})
	}
}

func TestAdvice_NewFile(t *testing.T) {
	project := t.TempDir()
	file := filepath.Join(project, "CLAUDE.md")
	first := Advice(project, file, "One.")
	require.NoError(t, first.Apply())
	second := Advice(project, file, "Two.")
	require.NoError(t, second.Apply())
	assert.Equal(t, AdviceHeading+"\n\n- One.\n- Two.\n", textOf(t, file))
	require.NoError(t, first.Undo(second))
	assert.Equal(t, AdviceHeading+"\n\n- Two.\n", textOf(t, file))
	require.NoError(t, kept(t, second).Undo())
	assert.NoFileExists(t, file)

	// Nothing goes to a place outside the project.
	outside := filepath.Join(t.TempDir(), "other.md")
	require.NoError(t, os.WriteFile(outside, []byte("mine\n"), 0o600))
	require.NoError(t, os.Symlink(outside, file))
	require.ErrorIs(t, first.Apply(), ErrOutside)
	assert.Equal(t, "mine\n", textOf(t, outside))
}

// The words of the user stay, also when they changed ours.
func TestAdvice_ChangedByUser(t *testing.T) {
	file := fileWith(t, "CLAUDE.md", "# A\n")
	edit := Advice("", file, "One.")
	require.NoError(t, edit.Apply())
	require.NoError(t, os.WriteFile(file, []byte(textOf(t, file)+"- Mine.\n"), 0o600))
	require.NoError(t, edit.Undo())
	assert.Equal(t, "# A\n\n"+AdviceHeading+"\n\n- Mine.\n", textOf(t, file))
	changed := "# A\n\n" + AdviceHeading + "\n\n- One, but only on Mondays.\n"
	require.NoError(t, os.WriteFile(file, []byte(changed), 0o600))
	require.NoError(t, edit.Undo())
	assert.Equal(t, changed, textOf(t, file))
}

// Rules that go and advice that comes can be undone in any order.
func TestAdvice_AnyOrder(t *testing.T) {
	before := "# Rules\n\n- a\n- b\n- c\n"
	for seed := range uint64(500) {
		rnd := rand.New(rand.NewPCG(seed, 2))
		file := fileWith(t, "CLAUDE.md", before)
		var edits []*Edit
		texts := []string{"One.", "Two.", "Three."}
		for range 2 + rnd.IntN(4) {
			var edit *Edit
			if rnd.IntN(2) == 0 && len(texts) > 0 {
				edit, texts = Advice("", file, texts[0]), texts[1:]
			} else {
				var off []Edit
				for _, point := range pointsOf(file, "") {
					if len(point.off.Lines) == len("- a\n") { // Not our own.
						off = append(off, point.off)
					}
				}
				if len(off) == 0 {
					continue
				}
				edit = &off[rnd.IntN(len(off))]
			}
			require.NoError(t, edit.Apply())
			edits = append(edits, kept(t, edit))
		}
		for len(edits) > 0 {
			i := rnd.IntN(len(edits))
			require.NoError(t, edits[i].Undo(edits[i+1:]...), "seed %d", seed)
			edits = slices.Delete(edits, i, i+1)
		}
		require.Equal(t, before, textOf(t, file), "seed %d", seed)
	}
}
