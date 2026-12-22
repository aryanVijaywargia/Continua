package price

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func TestOf(t *testing.T) {
	t.Parallel()
	const million = 1_000_000
	tests := []struct {
		name, model string
		answer      agentlog.Step
		// dollars is -1 for an answer without a price.
		dollars float64
	}{
		{"input", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, 4},
		{"output", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{Output: million}}, 20},
		{"from the cache", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{CacheRead: million}}, 0.2},
		{"to the cache", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{CacheWrite: million}}, 5},
		{"to the cache for an hour", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{CacheWrite: million}, CacheWriteLong: million}, 8},
		{"a part for an hour", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{CacheWrite: million}, CacheWriteLong: million / 2}, 6.5},
		{"more than all for an hour", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{CacheWrite: million}, CacheWriteLong: 2 * million}, 8},
		{"the fast mode", "claude-opus-5-5", agentlog.Step{Tokens: agentlog.Tokens{Input: million, Output: million}, Fast: true}, 48},
		{"a fast mode without a price", "claude-opus-4-6", agentlog.Step{Tokens: agentlog.Tokens{Input: million}, Fast: true}, -1},
		{"with a day", "claude-sonnet-4-5-20250929", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, 3},
		{"with the size of the context", "claude-opus-4-6[1m]", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, 5},
		{"a short prompt", "claude-haiku-5-5", agentlog.Step{Tokens: agentlog.Tokens{Input: 50_000, CacheRead: 50_000, Output: 1000}}, 0.006},
		{"a long prompt", "claude-haiku-5-5", agentlog.Step{Tokens: agentlog.Tokens{Input: 50_001, CacheRead: 50_000, Output: 1000}}, 0.0300005},
		{"Codex", "gpt-6.2-sol", agentlog.Step{Tokens: agentlog.Tokens{Input: 100_000, CacheWrite: 100_000, CacheRead: 72_000, Output: 10_000}}, 0.5572},
		{"Codex with a long prompt", "gpt-6.2-sol", agentlog.Step{Tokens: agentlog.Tokens{Input: 100_000, CacheWrite: 100_000, CacheRead: 100_000, Output: 10_000}}, 1.07},
		{"no price for the cache", "gpt-5.3-codex", agentlog.Step{Tokens: agentlog.Tokens{CacheWrite: million}}, 1.75},
		{"a day with lines", "gpt-5.2-2025-12-11", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, 1.75},
		{"no tokens", "gpt-6-sol", agentlog.Step{}, 0},
		{"another model", "claude-opus-5-7", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, -1},
		{"a part of a name", "my-claude-opus-5", agentlog.Step{Tokens: agentlog.Tokens{Input: million}}, -1},
		{"a damaged count", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{Input: 3_000_000 * million}}, -1},
		{"a count below 0", "claude-opus-5-6", agentlog.Step{Tokens: agentlog.Tokens{Input: -1}}, -1},
		{"no name", "", agentlog.Step{}, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.answer.Name = tt.model
			got := Of(&tt.answer)
			if tt.dollars < 0 {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.InDelta(t, tt.dollars, float64(*got)/1e9, 1e-9)
			parts := PartsOf(&tt.answer)
			assert.Equal(t, *got, parts.Read+parts.Written+parts.Output)
			assert.Equal(t, tt.answer.Tokens.CacheRead > 0, parts.Read > 0)
			assert.Equal(t, tt.answer.Tokens.Output > 0, parts.Output > 0)
		})
	}
}
