package coding

import (
	"context"
	"errors"
	"fmt"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

const (
	// pricedAtOnce is how many answers updateTotals has in memory.
	pricedAtOnce = 5000
	// totalsVersion goes up when Update.totals finds something else in the same steps.
	totalsVersion = 1
)

// updateTotals gives every stored answer its cost from the current price list and computes the
// totals of all sessions, when they are from another price list or from older code. It needs no
// history file, because the agent may have deleted it.
func (db *DB) updateTotals(ctx context.Context) error {
	settings, err := db.q.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if settings.PriceVersion == price.Version && settings.TotalsVersion == totalsVersion {
		return nil
	}
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		if settings.PriceVersion != price.Version {
			if err := priceAnswers(ctx, q); err != nil {
				return err
			}
		}
		sessions, err := q.ListSessionIDs(ctx)
		if err != nil {
			return err
		}
		update := &Update{ctx: ctx, q: q}
		for _, session := range sessions {
			if err := update.totals(session); err != nil {
				return err
			}
		}
		return errors.Join(q.SetPriceVersion(ctx, price.Version), q.SetTotalsVersion(ctx, totalsVersion))
	})
	if err != nil {
		return fmt.Errorf("update the totals: %w", err)
	}
	return nil
}

func priceAnswers(ctx context.Context, q *codingsqlite.Queries) error {
	after := codingsqlite.AnswersToPriceParams{MaxRows: pricedAtOnce}
	for {
		answers, err := q.AnswersToPrice(ctx, after)
		if err != nil {
			return err
		}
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
			after.Source, after.Seq = answer.Source, answer.Seq
		}
		if len(answers) < pricedAtOnce {
			return nil
		}
	}
}
