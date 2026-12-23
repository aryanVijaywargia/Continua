package coding

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

const (
	// pricedAtOnce is how many answers updateTotals has in memory.
	pricedAtOnce = 5000
	// countedAtOnce is how many sessions updateTotals writes in one transaction.
	countedAtOnce = 50
	// totalsVersion goes up when Update.totals finds something else in the same steps. 2 leaves long
	// waits out of the length of a session, 3 finds what the agent said about tests, 4 says what
	// the tokens were for, and 5 counts a failed line only for the command that failed.
	totalsVersion = 5
)

// updateTotals gives every stored answer its cost from the current price list and computes the
// totals of all sessions, when they are from another price list or from older code. It needs no
// history file, because the agent may have deleted it. A long history takes a while, so it
// writes in parts, and nobody waits for it. One that was interrupted begins again.
func (db *DB) updateTotals(ctx context.Context) error {
	settings, err := db.q.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if settings.PriceVersion == price.Version && settings.TotalsVersion == totalsVersion {
		return nil
	}
	if settings.PriceVersion != price.Version {
		if err := db.priceAnswers(ctx); err != nil {
			return fmt.Errorf("price the answers again: %w", err)
		}
	}
	sessions, err := db.q.ListSessionIDs(ctx)
	if err != nil {
		return fmt.Errorf("read the sessions: %w", err)
	}
	for part := range slices.Chunk(sessions, countedAtOnce) {
		err := db.add(ctx, func(q *codingsqlite.Queries) error {
			update := &Update{ctx: ctx, q: q}
			for _, session := range part {
				if err := update.totals(session); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("update the totals: %w", err)
		}
	}
	return db.add(ctx, func(q *codingsqlite.Queries) error {
		return errors.Join(q.SetPriceVersion(ctx, price.Version), q.SetTotalsVersion(ctx, totalsVersion))
	})
}

func (db *DB) priceAnswers(ctx context.Context) error {
	after := codingsqlite.AnswersToPriceParams{MaxRows: pricedAtOnce}
	for {
		answers, err := db.q.AnswersToPrice(ctx, after)
		if err != nil {
			return err
		}
		err = db.add(ctx, func(q *codingsqlite.Queries) error {
			for i := range answers {
				answer := &answers[i]
				cost := price.Of(&agentlog.Step{
					Name: answer.Name,
					Tokens: agentlog.Tokens{
						Input: answer.InputTokens, CacheWrite: answer.CacheWriteTokens,
						CacheRead: answer.CacheReadTokens, Output: answer.OutputTokens,
					},
					CacheWriteLong: answer.CacheWriteLongTokens, Fast: answer.Fast == 1,
				})
				if err := q.SetCost(ctx, codingsqlite.SetCostParams{CostNanos: cost, Source: answer.Source, Seq: answer.Seq}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil || len(answers) < pricedAtOnce {
			return err
		}
		last := &answers[len(answers)-1]
		after.Source, after.Seq = last.Source, last.Seq
	}
}
