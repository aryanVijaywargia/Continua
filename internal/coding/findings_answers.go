package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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
	// Said is what the last test run showed, when Command is a sentence of the agent that says that
	// the tests pass. It is "" for another case.
	Said Shown
	// Project is as in Proof.
	Project string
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
		c := Case{Step: r.ref, SessionTitle: r.session.Title, At: r.at, Command: shorten(r.text, maxPrompt), Evidence: r.evidence, Project: r.session.Repository.ID}
		switch {
		case r.said != "":
			if err := db.describeSaid(ctx, r, &c); err != nil {
				return nil, 0, err
			}
		case r.tool != "":
			c.FeedsPipe = &r.feedsPipe
		case r.class != "" || r.extension != "":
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

// known says what an answer needs to know of these findings and habits.
func (db *DB) known(ctx context.Context, ids []string) (map[string]known, error) {
	if all := db.found.names(); hasAll(all, ids) {
		return all, nil
	}
	found, err := db.findAll(ctx)
	if err != nil {
		return nil, err
	}
	all := found.known()
	if !hasAll(all, ids) {
		return nil, ErrNotFound
	}
	return all, nil
}

func (c *foundCache) names() map[string]known {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known
}

func hasAll(all map[string]known, ids []string) bool {
	return !slices.ContainsFunc(ids, func(id string) bool { _, ok := all[id]; return !ok })
}

// moveAnswer moves what the user said about a finding to the id of now.
func moveAnswer(ctx context.Context, q *codingsqlite.Queries, id string, answeredAs storedAs) error {
	switch {
	case answeredAs.id == id:
		return nil
	case answeredAs.stays:
		return q.CopyAnswer(ctx, codingsqlite.CopyAnswerParams{Before: answeredAs.id, Finding: id})
	}
	return q.MoveAnswer(ctx, codingsqlite.MoveAnswerParams{Before: answeredAs.id, Finding: id})
}

// Decide stores what the user did with these findings and habits, with all of them or with none.
func (db *DB) Decide(ctx context.Context, ids []string, decision *Decision) error {
	all, err := db.known(ctx, ids)
	if err != nil {
		return err
	}
	made := Decision{State: decision.State}
	row := codingsqlite.SetDecisionParams{State: string(decision.State)}
	if decision.State != DecisionOpen {
		now := time.Now().UnixMicro()
		made = Decision{State: decision.State, Reason: cleanReason(decision.Reason), Skill: decision.Skill, At: timeOf(now)}
		row.Reason, row.Skill, row.DecidedAt = orNull(made.Reason), orNull(made.Skill), &now
	}
	db.found.deciding.Lock()
	defer db.found.deciding.Unlock()
	err = db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		q := db.writeQ.WithTx(tx)
		for _, id := range ids {
			row.Finding, row.Kind = id, all[id].kind
			if err := errors.Join(moveAnswer(ctx, q, id, all[id].answeredAs), q.SetDecision(ctx, row)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.found.drop() // The commit can be done all the same.
		return fmt.Errorf("store the decision: %w", err)
	}
	db.found.change(func(found foundAll) (foundAll, bool) { return found.decided(ids, made) })
	return nil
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
	db.found.deciding.Lock()
	defer db.found.deciding.Unlock()
	err = db.inTx(ctx, func(q *codingsqlite.Queries) error {
		return errors.Join(moveAnswer(ctx, q, id, f.answeredAs), q.SetReview(ctx, row))
	})
	var trial map[FindingKind]bool
	if err == nil {
		_, trial, err = db.answers(ctx)
	}
	if err != nil {
		db.found.drop() // The commit can be done all the same.
		return nil, fmt.Errorf("store the review: %w", err)
	}
	db.found.change(func(found foundAll) (foundAll, bool) {
		return found.reviewed(id, Review{Verdict: deref(row.Verdict), Reason: deref(row.ReviewReason)}, trial), true
	})
	return db.Finding(ctx, id)
}
