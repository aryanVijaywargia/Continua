package changetest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/coding/skilltest"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

// commits are small ones of the last days, the newest last.
func commits(t *testing.T, w *madeup.World, messages ...string) {
	t.Helper()
	for _, message := range messages {
		w.Write(t, "more.go", "package cart\n\n"+strings.Repeat("// "+message+"\n", 3))
		w.Commit(t, 0, message)
	}
}

func texts(requests []Request) (texts []string) {
	for i := range requests {
		texts = append(texts, requests[i].Text())
	}
	return texts
}

func TestLook_Commits(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	_, err := Look(t.Context(), w.DB, w.Change)
	require.ErrorIs(t, err, ErrNoTest)
	require.ErrorContains(t, err, "Continua found only 2")

	commits(t, w, "Add a discount to the cart", "Round the price of the cart", "See https://example.com for the tax", "Show the tax in the cart", "Round the price of the cart")
	w.Write(t, "more.go", "package cart\n")
	w.Write(t, "more_test.go", "package cart\n")
	w.Commit(t, 0, "Test the end of the cart")
	offer, err := Look(t.Context(), w.DB, w.Change)
	require.NoError(t, err)
	assert.Equal(t, []string{"Add part 2 to the cart", "Add part 1 to the cart", "Test the end of the cart", "Round the price of the cart"}, texts(offer.Requests),
		"a request first, then a commit with a test, then the newest, and none twice")
	one := &offer.Requests[2]
	assert.Empty(t, one.Session)
	assert.Equal(t, one.Change[:8], one.ID())
	assert.Equal(t, "Make this change in the project, and check it the way this project is checked:\n\nTest the end of the cart", one.prompt())
	assert.NotEmpty(t, offer.Faults)
	assert.Equal(t, "The problem came up in 2 of 2 earlier sessions, so these few runs will most likely not show it. They say if earlier work still succeeds with the line."+
		" If the line helps, only your next sessions can show, and that takes no extra runs.", offer.Unseen)

	offer, err = Look(t.Context(), w.DB, w.Change, one.ID(), "s0")
	require.NoError(t, err)
	assert.Equal(t, []string{"Add part 2 to the cart", "Round the price of the cart", "Show the tax in the cart", "Add a discount to the cart"}, texts(offer.Requests))
}

func TestOffer_Unseen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	offer, err := Look(t.Context(), w.DB, w.Change)
	require.NoError(t, err)
	assert.Empty(t, offer.Unseen, "it came up in all five sessions")
}

func TestPlay_Commits(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	commits(t, w, "Add a discount to the cart", "Round the price of the cart")
	errStop := errors.New("stop")
	runs := 0
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 3 {
			return nil, errStop
		}
		return careful(ctx, job)
	})
	first.AtOnce = 1
	_, err := first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.ErrorIs(t, err, errStop)
	require.NoError(t, first.Close())
	plan, err := os.ReadFile(filepath.Join(w.Data, FolderName, w.Change.ID(), "1", planName))
	require.NoError(t, err)
	assert.NotContains(t, string(plan), "the cart")

	commits(t, w, "Sell more than one cart", "Give the cart another color", "Close the cart at night", "Open the cart in the morning")
	skipping, err := Look(t.Context(), w.DB, w.Change, first.Requests[2].ID())
	require.NoError(t, err)
	second := newTest(t, w, careful)
	second.Offer = skipping
	_, err = second.Prepare(t.Context(), false)
	require.ErrorContains(t, err, "--again starts a new one without it")
	require.NoError(t, second.Close())

	var lock sync.Mutex
	second = newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		lock.Lock()
		defer lock.Unlock()
		runs++
		text, err := os.ReadFile(filepath.Join(job.Lock.Run, "more.go"))
		if strings.Contains(job.Prompt, "Round the price") {
			assert.NoError(t, err)
			assert.Contains(t, string(text), "Add a discount", "the project as it was before the commit")
			assert.NotContains(t, string(text), "Round the price")
		}
		return careful(ctx, job)
	})
	r := play(t, second)
	assert.Equal(t, 8, r.Runs)
	assert.Equal(t, 9, runs, "newer commits don't change a test that goes on")
	assert.Equal(t, verdict.Gone, r.Verdict.Problem)
	assert.Contains(t, r.Text(), "commit "+first.Requests[2].ID())

	third := newTest(t, w, careful)
	third.Offer = skipping
	last, err := third.Prepare(t.Context(), true)
	require.NoError(t, err)
	require.Nil(t, last)
	assert.NotContains(t, texts(third.Requests), first.Requests[2].Text())
	require.NoError(t, third.Close())
}

// TestPlay_CommitGone has a history that somebody wrote anew while the test waited.
func TestPlay_CommitGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	commits(t, w, "Add a discount to the cart", "Round the price of the cart", "Show the tax in the cart")
	errStop := errors.New("stop")
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if job.Expect.With {
			return nil, errStop
		}
		return careful(ctx, job)
	})
	first.AtOnce = 1
	_, err := first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.ErrorIs(t, err, errStop)
	require.NoError(t, first.Close())
	for _, args := range [][]string{{"reset", "-q", "--hard", "HEAD~3"}, {"reflog", "expire", "--expire=now", "--all"}, {"gc", "-q", "--prune=now"}} {
		said, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", w.Project}, args...)...).CombinedOutput() //nolint:gosec // G204: a made-up project.
		require.NoError(t, err, string(said))
	}
	w.Write(t, "CLAUDE.md", "Rules of today.\n\n- "+madeup.Line+"\n")
	commits(t, w, "Sell more than one cart", "Give the cart another color")
	second := newTest(t, w, careful)
	_, err = second.Prepare(t.Context(), false)
	require.ErrorIs(t, err, skilltest.ErrOver)
	require.ErrorContains(t, err, "not in the project any more")
	require.NoError(t, second.Close())
}
