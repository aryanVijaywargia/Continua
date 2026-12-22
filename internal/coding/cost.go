package coding

import (
	"context"
	"fmt"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

// pricedAtOnce is how many answers updatePrices has in memory.
const pricedAtOnce = 5000

// totalsVersion goes up when Update.totals computes something in another way: 2 leaves long waits out
// of the length of a session.
const totalsVersion = 2

// computedWith is what the stored costs and totals were computed with. It is the price_version of
// the settings, which had only the version of the price list when the totals had version 1.
const computedWith = price.Version + (totalsVersion-1)<<16

// updatePrices gives every stored answer its cost from the current price list, and every session its
// totals, when they were computed in another way. It needs no history file, because the agent may have deleted it.
func (db *DB) updatePrices(ctx context.Context) error {
	settings, err := db.q.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if settings.PriceVersion == computedWith {
		return nil
	}
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		if err := priceAnswers(ctx, q); err != nil {
			return err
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
		return q.SetPriceVersion(ctx, computedWith)
	})
	if err != nil {
		return fmt.Errorf("update the prices: %w", err)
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
