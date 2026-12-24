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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding"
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
	_, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change)
	require.ErrorIs(t, err, ErrNoTest)
	require.ErrorContains(t, err, "Continua found only 2")

	commits(t, w, "Add a discount to the cart", "Round the price of the cart", "See https://example.com for the tax", "Show the tax in the cart", "Round the price of the cart")
	w.Write(t, "more.go", "package cart\n")
	w.Write(t, "more_test.go", "package cart\n")
	w.Commit(t, 0, "Test the end of the cart")
	offer, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change)
	require.NoError(t, err)
	assert.Equal(t, []string{"Add part 2 to the cart", "Add part 1 to the cart", "Test the end of the cart", "Round the price of the cart"}, texts(offer.Requests),
		"a request first, then a commit with a test, then the newest, and none twice")
	one := &offer.Requests[2]
	assert.Empty(t, one.Session)
	assert.Equal(t, one.Change[:8], one.ID())
	assert.Equal(t, "Make this change in the project, and check it the way this project is checked:\n\nTest the end of the cart", one.prompt())
	assert.NotEmpty(t, offer.Faults)
	assert.Equal(t, "Too few earlier sessions tell how often the problem comes up, so these runs may not show it. They say if earlier work still succeeds with the line."+
		" If the line helps, only your next sessions can show, and that takes no extra runs.", offer.Unseen)

	offer, err = Look(t.Context(), w.DB, placeOf(t, w), w.Change, strings.ToUpper(one.Change[:7]))
	require.NoError(t, err)
	assert.Equal(t, []string{"Add part 2 to the cart", "Add part 1 to the cart", "Round the price of the cart", "Show the tax in the cart"}, texts(offer.Requests))
	_, err = Look(t.Context(), w.DB, placeOf(t, w), w.Change, "0123456")
	require.ErrorContains(t, err, "--skip 0123456: no request")
	_, err = Look(t.Context(), w.DB, placeOf(t, w), w.Change, one.ID(), offer.Requests[2].ID(), offer.Requests[3].ID())
	require.NoError(t, err)
}

func TestOffer_Unseen(t *testing.T) {
	t.Parallel()
	can := []coding.Fault{{Kind: "unmarked_failures", Key: "go test"}}
	with, without := Request{Session: "a", HadProblem: true}, Request{Change: "b", HadProblem: true}
	for name, tt := range map[string]struct {
		past     coding.Past
		faults   []coding.Fault
		requests []Request
		want     string
	}{
		"in most sessions":          {past: coding.Past{Sessions: 10, Showed: 6}, faults: can},
		"in too few":                {coding.Past{Sessions: 12, Showed: 3}, can, nil, "came up in only 3 of 12 earlier sessions"},
		"just not enough":           {coding.Past{Sessions: 10, Showed: 5}, can, nil, "came up in only 5 of 10 earlier sessions"},
		"nobody knows":              {coding.Past{Sessions: 4, Showed: 4}, can, nil, "Too few earlier sessions"},
		"the requests had it":       {past: coding.Past{Sessions: 12, Showed: 3}, faults: can, requests: []Request{with, with, with}},
		"commits only came with it": {coding.Past{Sessions: 12, Showed: 3}, can, []Request{with, with, without}, "3 of 12"},
		"no run can show it":        {coding.Past{Sessions: 12, Showed: 12}, nil, []Request{with, with, with}, "can't say if the problem"},
	} {
		got := (&Offer{Faults: tt.faults, Requests: tt.requests}).unseen(&tt.past)
		if tt.want == "" {
			assert.Empty(t, got, name)
		} else {
			assert.Contains(t, got, tt.want, name)
		}
	}
}

func TestOffer_AddCommits(t *testing.T) {
	t.Parallel()
	at := func(hour int) time.Time { return time.Date(2026, 12, 1, hour, 0, 0, 0, time.UTC) }
	change := func(id string, hour int, text string, hasTest bool) skilltest.SmallChange {
		return skilltest.SmallChange{ID: id, Parent: "p", At: at(hour), Text: text, HasTest: hasTest}
	}
	changes := []skilltest.SmallChange{
		change("newest", 23, "Show the tax in the cart", false),
		change("tested", 20, "Round the price of the cart", true),
		change("same work", 13, "Add a discount to the cart", true),
		change("later", 15, "Add a coupon to the cart", false),
		change("skipped work", 9, "Sell more than one cart", true),
		change("with it", 5, "Close the cart at night", false),
		change("long after", 7, "Open the cart in the morning", false),
	}
	past := &coding.Past{With: []coding.SessionTime{{From: at(3), To: at(4)}}}
	offer := &Offer{Requests: []Request{{Session: "a", At: at(12)}}, skip: []string{"skipped"}, skipped: []Request{{Session: "skipped", At: at(8)}}}
	offer.addCommits(changes, past, &skilltest.Hard{})
	ids := make([]string, 0, len(offer.Requests))
	for i := range offer.Requests {
		ids = append(ids, offer.Requests[i].Change)
	}
	assert.Equal(t, []string{"", "with it", "tested", "newest"}, ids, "from the time of the problem, with a test, then the newest, and no work twice")
	require.Len(t, offer.spare, 2)
	assert.Equal(t, "later", offer.spare[0].Change)
}

// TestOffer_AddCommits_Last has commits whose check most likely can't pass in a copy.
func TestOffer_AddCommits_Last(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 0, nil)
	w.Write(t, "server/a_test.go", "package server\n\nfunc a() { httptest.NewServer(nil) }\n")
	w.Commit(t, 0, "Work")
	changes := make([]skilltest.SmallChange, 0, 5)
	for i, one := range [][2]string{
		{"Serve the cart to the shop", "server/a.go"}, {"Fix the tests of the cart", "cart/a.go"}, {"test(cart): repair the price", "cart/b.go"},
		{"Fix the price\n\nThe tests stay.", "price/a.go"}, {"Show the tax in the cart", "tax/a.go"},
	} {
		at := time.Date(2026, 12, 20-i, 12, 0, 0, 0, time.UTC)
		changes = append(changes, skilltest.SmallChange{ID: one[1], Parent: "p", At: at, Text: one[0], HasTest: true, Files: []string{one[1]}})
	}
	offer := &Offer{}
	offer.addCommits(changes, &coding.Past{}, skilltest.FindHard(t.Context(), w.Project))
	ids := make([]string, 0, len(changes))
	for _, r := range append(append([]Request{}, offer.Requests...), offer.spare...) {
		ids = append(ids, r.Change)
	}
	assert.Equal(t, []string{"price/a.go", "tax/a.go"}, ids[:2])
	assert.ElementsMatch(t, []string{"server/a.go", "cart/a.go", "cart/b.go"}, ids[2:])
}

// TestOffer_AddCommits_Spread has much work on one day in one part of the project.
func TestOffer_AddCommits_Spread(t *testing.T) {
	t.Parallel()
	offer := &Offer{}
	var changes []skilltest.SmallChange
	add := func(id string, day int, files ...string) {
		at := time.Date(2026, 12, day, 20-len(changes), 0, 0, 0, time.Local)
		changes = append(changes, skilltest.SmallChange{ID: id, Parent: "p", At: at, Text: "Change the shop with " + id, HasTest: true, Files: files})
	}
	add("a1", 9, "internal/cart/deep/a.go", "internal/cart/b.go", "web/src/c.ts")
	add("a2", 9, "internal/cart/a.go")
	add("a3", 9, "internal/cart/b.go")
	add("web", 9, "web/src/pages/a.ts")
	add("older", 8, "internal/cart/a.go")
	add("oldest", 7, "main.go")
	offer.addCommits(changes, &coding.Past{}, &skilltest.Hard{})
	ids := make([]string, 0, len(changes))
	for _, r := range append(append([]Request{}, offer.Requests...), offer.spare...) {
		ids = append(ids, r.Change)
	}
	assert.Equal(t, []string{"a1", "oldest", "web", "older", "a2", "a3"}, ids)
}

// TestPlay_Skipped stops a test without its newest request. The command to go on does not repeat --skip.
func TestPlay_Skipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 5, nil)
	errStop := errors.New("stop")
	runs := 0
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 1 {
			return nil, errStop
		}
		return careful(ctx, job)
	})
	var err error
	first.Offer, err = Look(t.Context(), w.DB, placeOf(t, w), w.Change, "s4")
	require.NoError(t, err)
	first.AtOnce = 1
	_, err = first.Prepare(t.Context(), false)
	require.NoError(t, err)
	_, err = first.Play(t.Context())
	require.ErrorIs(t, err, errStop)
	require.NoError(t, first.Close())
	r := play(t, newTest(t, w, careful))
	assert.Equal(t, 8, r.Runs)
	assert.Equal(t, "s0", r.Requests[3].Session)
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
	skipping, err := Look(t.Context(), w.DB, placeOf(t, w), w.Change, first.Requests[2].ID())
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

// TestPlay_OtherVersion goes on with a test whose copies have other names.
func TestPlay_OtherVersion(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 4, nil)
	errStop := errors.New("stop")
	runs := 0
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 1 {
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
	require.NoError(t, os.Rename(first.base(&first.Requests[0], false), filepath.Join(first.started, "project-1-false")))
	second := newTest(t, w, careful)
	_, err = second.Prepare(t.Context(), false)
	require.ErrorIs(t, err, skilltest.ErrOver)
	require.ErrorContains(t, err, "another version of Continua made them")
	require.NoError(t, second.Close())
	third := newTest(t, w, careful)
	_, err = third.Prepare(t.Context(), true)
	require.NoError(t, err)
	require.NoError(t, third.Close())
}

// TestPlay_CommitGone has a history that somebody wrote anew while the test waited.
func TestPlay_CommitGone(t *testing.T) {
	t.Parallel()
	w := newWorld(t, 2, nil)
	commits(t, w, "Add a discount to the cart", "Round the price of the cart", "Show the tax in the cart")
	errStop := errors.New("stop")
	runs := 0
	first := newTest(t, w, func(ctx context.Context, job *skilltest.Job) (*skilltest.Attempt, error) {
		if runs++; runs > 1 {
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

func TestRequest_Title(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("ä", 90)
	for text, want := range map[string]string{"a": "a", "a\nb": "a ...", long: long, long + "ä": long + " ..."} {
		assert.Equal(t, want, (&Request{text: text}).Title())
	}
}
