package coding

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func TestWorkIn(t *testing.T) {
	minutes := func(pairs ...int64) (spans []span) {
		for i := 0; i < len(pairs); i += 2 {
			spans = append(spans, span{pairs[i] * time.Minute.Microseconds(), pairs[i+1] * time.Minute.Microseconds()})
		}
		return spans
	}
	for name, tc := range map[string]struct{ requests, steps, want []span }{
		"short pauses count":                {minutes(0, 9), minutes(1, 2, 5, 9), minutes(0, 9)},
		"a long pause counts 5 minutes":     {minutes(0, 120), minutes(1, 2, 119, 120), minutes(0, 7, 119, 120)},
		"a wait at the end":                 {minutes(0, 600), minutes(1, 2), minutes(0, 7)},
		"no step at all":                    {minutes(0, 600), nil, minutes(0, 5)},
		"between requests nothing counts":   {minutes(0, 2, 4, 6), minutes(0, 2, 4, 6), minutes(0, 2, 4, 6)},
		"requests that overlap":             {minutes(0, 4, 2, 6), minutes(0, 4, 2, 6), minutes(0, 6)},
		"a step from before the request":    {minutes(10, 20), minutes(6, 11, 19, 20), minutes(10, 16, 19, 20)},
		"steps at the same time count once": {minutes(0, 5), minutes(0, 5, 1, 3, 2, 4), minutes(0, 5)},
	} {
		assert.Equal(t, tc.want, workIn(tc.requests, tc.steps), name)
	}
}

// The agent asks something in the evening, and the user answers in the morning. A command waits
// for a yes too, and a subagent goes on while the main agent waits.
func TestLength_WithoutTheWaits(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	start := time.Now().UTC().Truncate(time.Hour).AddDate(0, 0, -3)
	h := newHistory("/home/dev/shop", start).prompt("x").answer(1)
	asked := h.at
	h.tool("AskUserQuestion", "", "").at = asked.Add(9 * time.Hour)
	h.Steps[len(h.Steps)-1].End = h.at
	h.command(sh("make deploy", "", agentlog.OK), agentlog.OK, 2*time.Hour).answer(1)
	store(t, db, mainFile("s1"), &h.Batch)

	page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
	require.NoError(t, err)
	length := page.Sessions[0].Length
	// 5 minutes for the question, 10 for the command, and seconds for the rest.
	assert.InDelta(t, (asked.Sub(start) + 15*time.Minute).Minutes(), length.Minutes(), 1)

	activity, err := db.Activity(ctx, &Filter{})
	require.NoError(t, err)
	var active time.Duration
	for _, s := range activity.Spans {
		active += s.To.Sub(s.From)
	}
	assert.Equal(t, length, active)
	detail, err := db.Session(ctx, page.Sessions[0].ID)
	require.NoError(t, err)
	assert.Equal(t, length, detail.Requests[0].Length)
}
