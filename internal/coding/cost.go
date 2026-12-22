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

// updatePrices gives every stored answer its cost from the current price list, when the costs
// are from another one. It needs no history file, because the agent may have deleted it.
func (db *DB) updatePrices(ctx context.Context) error {
	settings, err := db.q.GetSettings(ctx)
	if err != nil {
		return fmt.Errorf("read the settings: %w", err)
	}
	if settings.PriceVersion == price.Version {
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
		return q.SetPriceVersion(ctx, price.Version)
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
