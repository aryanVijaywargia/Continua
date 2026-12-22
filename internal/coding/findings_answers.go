package coding

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// Case is one time that a finding came back.
type Case struct {
	Step         StepRef
	SessionTitle string
	At           time.Time
	// Command and Evidence are "" when the text is hidden or deleted.
	Command, Evidence string
	// FeedsPipe is nil for a case that is no check.
	FeedsPipe   *bool
	AfterChange bool
}

// Cases reads one page of the cases of a finding, the newest first, and counts all.
func (db *DB) Cases(ctx context.Context, f *Finding, limit, offset int) (cases []Case, total int, err error) {
	if cases, total, err = db.casesOf(ctx, f.cases, limit, offset); err != nil {
		return nil, 0, err
	}
	for i := range cases {
		cases[i].AfterChange = !f.counts(cases[i].At)
	}
	return cases, total, nil
}

func (db *DB) casesOf(ctx context.Context, all []*run, limit, offset int) (cases []Case, total int, err error) {
	first := min(offset, len(all))
	for _, r := range all[first:min(first+limit, len(all))] {
		c := Case{Step: r.ref, SessionTitle: r.session.Title, At: r.at, Command: shorten(r.text, maxPrompt), Evidence: r.evidence}
		if r.tool != "" {
			c.FeedsPipe = &r.feedsPipe
		} else if r.class != "" || r.extension != "" {
			output, err := db.text(ctx, r.source, agentlog.Output, r.ref.Seq)
			if err != nil {
				return nil, 0, err
			}
			c.Evidence = shorten(shell.ErrorLine(output.Text), titleLimit)
		}
		cases = append(cases, c)
	}
	return cases, len(all), nil
}

// cleanReason masks the secrets of a text that the user wrote here: people paste commands.
func cleanReason(reason string) string { return clean(agentlog.Input, reason).text }

// answer changes what the user said about a finding, after it moved that to the id of now.
func (db *DB) answer(ctx context.Context, f *Finding, set func(*codingsqlite.Queries) error) error {
	return db.write(ctx, func(q *codingsqlite.Queries) error {
		if f.answeredAs != f.ID {
			if err := q.MoveAnswer(ctx, codingsqlite.MoveAnswerParams{Before: f.answeredAs, Finding: f.ID}); err != nil {
				return err
			}
		}
		return set(q)
	})
}

// Decide stores what the user did with a finding, and returns the finding after it.
func (db *DB) Decide(ctx context.Context, id string, decision *Decision) (*Finding, error) {
	f, err := db.Finding(ctx, id)
	if err != nil {
		return nil, err
	}
	row := codingsqlite.SetDecisionParams{Finding: id, Kind: string(f.Kind), State: string(decision.State)}
	if decision.State != DecisionOpen {
		now := time.Now().UnixMicro()
		row.Reason, row.Skill, row.DecidedAt = orNull(cleanReason(decision.Reason)), orNull(decision.Skill), &now
	}
	if err := db.answer(ctx, f, func(q *codingsqlite.Queries) error { return q.SetDecision(ctx, row) }); err != nil {
		return nil, fmt.Errorf("store the decision: %w", err)
	}
	after, err := db.Finding(ctx, id)
	if errors.Is(err, ErrNotFound) {
		// The numbers count on without the decision, and what came since can end the finding.
		f.Decision, f.Comparison, f.Since = Decision{State: decision.State}, nil, nil
		return f, nil
	}
	return after, err
}

// Review stores whether a finding is right, and returns the finding after it. An empty
// verdict takes the last review back.
func (db *DB) Review(ctx context.Context, id string, review Review) (*Finding, error) {
	f, err := db.Finding(ctx, id)
	if err != nil {
		return nil, err
	}
	row := codingsqlite.SetReviewParams{
		Finding: id, Kind: string(f.Kind), Verdict: orNull(review.Verdict), ReviewReason: orNull(cleanReason(review.Reason)),
	}
	if err := db.answer(ctx, f, func(q *codingsqlite.Queries) error { return q.SetReview(ctx, row) }); err != nil {
		return nil, fmt.Errorf("store the review: %w", err)
	}
	return db.Finding(ctx, id)
}
