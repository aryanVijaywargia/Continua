package coding

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

const (
	// maxPause is how much a pause in a request counts at most, as the time in which the model
	// thinks. In a longer one the agent waited for a person or for the computer to wake up.
	maxPause = 5 * time.Minute
	// maxCall is how much one step counts at most, with the pause after it. The histories do not
	// say how much of a long call was the wait for a yes. No command of Claude Code runs longer,
	// unless its user changed that.
	maxCall = 10 * time.Minute
	// longestStep is where a step ends at the latest, for the queries.
	longestStep = maxCall - maxPause
	// The queries put the steps of one minute together.
	stepRow = time.Minute
)

// workIn returns the times in which an agent worked, from the requests and the times of the
// steps, both of one session and in their order. Requests can overlap; the result does not.
func workIn(requests, steps []span) (work []span) {
	add := func(from, to int64) {
		if from < to {
			work = append(work, span{from, to})
		}
	}
	for len(requests) > 0 {
		request := requests[0]
		requests = requests[1:]
		for len(requests) > 0 && requests[0].from < request.to {
			request.to = max(request.to, requests[0].to)
			requests = requests[1:]
		}
		// A step from before the request can still run in it.
		first, _ := slices.BinarySearchFunc(steps, request.from-(longestStep+stepRow).Microseconds(),
			func(s span, at int64) int { return cmp.Compare(s.from, at) })
		from, last := request.from, request.from
		for _, step := range steps[first:] {
			if step.from >= request.to {
				break
			}
			if pause := last + maxPause.Microseconds(); step.from > pause {
				add(from, pause)
				from = step.from
			}
			last = max(last, step.to)
		}
		add(from, min(last+maxPause.Microseconds(), request.to))
	}
	return work
}

// lengthOf adds up times.
func lengthOf(work []span) (us int64) {
	for _, s := range work {
		us += s.to - s.from
	}
	return us
}

// sessionTimes has the requests of the main agent of a session, and when it or a subagent did
// something.
type sessionTimes struct {
	requests []codingsqlite.ListSessionRequestTimesRow
	steps    []codingsqlite.ListSessionStepTimesRow
}

func readTimes(ctx context.Context, q *codingsqlite.Queries, session int64) (*sessionTimes, error) {
	requests, err := q.ListSessionRequestTimes(ctx, session)
	if err != nil {
		return nil, err
	}
	steps, err := q.ListSessionStepTimes(ctx, codingsqlite.ListSessionStepTimesParams{Session: session, LongestUs: longestStep.Microseconds()})
	return &sessionTimes{requests, steps}, err
}

// length is how long the main agent worked on what counts in the session.
func (t *sessionTimes) length() int64 {
	var requests, steps []span
	for _, r := range t.requests {
		if !r.Inherited {
			requests = append(requests, span{r.StartedAt, r.EndedAt})
		}
	}
	for _, s := range t.steps {
		if !s.Inherited {
			steps = append(steps, span{s.StartedAt, s.EndedAt})
		}
	}
	return lengthOf(workIn(requests, steps))
}

// ofRequest is how long the main agent worked on one request, which can be an inherited one.
func (t *sessionTimes) ofRequest(number int64) int64 {
	i := slices.IndexFunc(t.requests, func(r codingsqlite.ListSessionRequestTimesRow) bool { return r.Number == number })
	if i < 0 {
		return 0
	}
	steps := make([]span, 0, len(t.steps))
	for _, s := range t.steps {
		steps = append(steps, span{s.StartedAt, s.EndedAt})
	}
	return lengthOf(workIn([]span{{t.requests[i].StartedAt, t.requests[i].EndedAt}}, steps))
}
