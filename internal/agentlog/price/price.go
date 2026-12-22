// Package price estimates what the answers of a model cost, at the list prices of the
// providers' APIs. A subscription does not charge per token, and then the estimate says what
// the same work would cost without it.
package price

import (
	"regexp"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Version is that of the list. A change of a price needs a new one, and a new Date, and then
// every stored answer gets its new price.
const Version = 1

// Date is the day of the prices. The estimate for an older answer uses them too.
var Date = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

// rates are the prices of a million tokens in thousandths of a dollar, so a token costs as
// many billionths of a dollar.
type rates struct {
	input, cacheWrite, cacheWriteLong, cacheRead, output int64
	// fast is true when there is a price for the fast mode, which is twice as much.
	fast bool
	// over is the size of the input above which all tokens of the answer cost more, or 0.
	// longInput and longOutput say how much more, in percent.
	over, longInput, longOutput int64
}

// claude makes the rates of a model of Anthropic: writing to the cache costs a quarter more
// than input, or twice as much to keep it for an hour.
func claude(input, cacheRead, output int64) rates {
	return rates{input: input, cacheWrite: input * 5 / 4, cacheWriteLong: input * 2, cacheRead: cacheRead, output: output}
}

func (r rates) withFast() rates {
	r.fast = true
	return r
}

func (r rates) longer(over, input, output int64) rates {
	r.over, r.longInput, r.longOutput = over, input, output
	return r
}

// gpt makes the rates of a model of OpenAI. Newer ones charge a quarter more for the input
// that they put into the cache.
func gpt(input, cacheRead, output int64) rates {
	return rates{input: input, cacheWrite: input, cacheWriteLong: input, cacheRead: cacheRead, output: output}
}

func gptWithWrites(input, cacheRead, output int64) rates {
	return claude(input, cacheRead, output).longer(272_000, 200, 150)
}

// list has the prices from https://platform.claude.com/docs/en/about-claude/pricing and
// https://developers.openai.com/api/docs/pricing. A model that is not here has no estimate.
var list = map[string]rates{
	"claude-fable-5-2":  claude(8000, 200, 40000).withFast(),
	"claude-mythos-5-2": claude(8000, 200, 40000).withFast(),
	"claude-fable-5-1":  claude(10000, 250, 50000),
	"claude-mythos-5-1": claude(10000, 250, 50000),
	"claude-fable-5":    claude(10000, 1000, 50000),
	"claude-mythos-5":   claude(10000, 1000, 50000),
	"claude-opus-5-6":   claude(4000, 200, 20000).withFast(),
	"claude-opus-5-5":   claude(4000, 200, 20000).withFast(),
	"claude-opus-5":     claude(5000, 500, 25000).withFast(),
	"claude-opus-4-8":   claude(5000, 500, 25000),
	"claude-opus-4-7":   claude(5000, 500, 25000),
	"claude-opus-4-6":   claude(5000, 500, 25000),
	"claude-opus-4-5":   claude(5000, 500, 25000),
	"claude-opus-4-1":   claude(15000, 1500, 75000),
	"claude-opus-4":     claude(15000, 1500, 75000),
	"claude-sonnet-5-6": claude(2000, 100, 10000),
	"claude-sonnet-5-5": claude(2000, 100, 10000),
	"claude-sonnet-5":   claude(2000, 200, 10000),
	"claude-sonnet-4-6": claude(3000, 300, 15000),
	"claude-sonnet-4-5": claude(3000, 300, 15000),
	"claude-sonnet-4":   claude(3000, 300, 15000),
	"claude-haiku-5-5":  claude(100, 10, 500).longer(100_000, 500, 500),
	"claude-haiku-4-5":  claude(1000, 100, 5000),

	"gpt-6.3-astra": gptWithWrites(8000, 400, 40000),
	"gpt-6.2-astra": gptWithWrites(8000, 400, 40000),
	"gpt-6-astra":   gptWithWrites(10000, 1000, 50000),
	"gpt-6.2-sol":   gptWithWrites(2000, 100, 10000),
	"gpt-6.1-sol":   gptWithWrites(2000, 100, 10000),
	"gpt-6-sol":     gptWithWrites(2000, 200, 10000),
	"gpt-6.1-terra": gptWithWrites(1000, 50, 5000),
	"gpt-6-luna":    gptWithWrites(100, 10, 500),
	"gpt-5.6-sol":   gptWithWrites(5000, 500, 30000),
	"gpt-5.6-terra": gptWithWrites(2000, 200, 12000),
	"gpt-5.6-luna":  gptWithWrites(200, 20, 1200),
	"gpt-5.5":       gpt(5000, 500, 30000).longer(272_000, 200, 150),
	"gpt-5.4":       gpt(2500, 250, 15000).longer(272_000, 200, 150),
	"gpt-5.4-mini":  gpt(750, 75, 4500),
	"gpt-5.4-nano":  gpt(200, 20, 1250),
	"gpt-5.3-codex": gpt(1750, 175, 14000),
	"gpt-5.2-codex": gpt(1750, 175, 14000),
	"gpt-5.2":       gpt(1750, 175, 14000),
	"gpt-5.1":       gpt(1250, 125, 10000),
}

// variant is what an agent adds to the name of a model: the day of the version, or the size of
// the context.
var variant = regexp.MustCompile(`(?:-20\d{6}|-20\d\d-\d\d-\d\d)?(?:\[1m\])?$`)

// maxTokens is more than any answer has. A damaged file can say anything, and the sum of a
// session has to fit.
const maxTokens = 1_000_000_000

// Parts is the estimate for one answer in billionths of a dollar, by what it was for: the input from
// the cache, all other input, and the output.
type Parts struct{ Read, Written, Output int64 }

// Of returns the estimate for one answer in billionths of a dollar, or nil when the list has
// no price for it.
func Of(answer *agentlog.Step) *int64 {
	parts := PartsOf(answer)
	if parts == nil {
		return nil
	}
	cost := parts.Read + parts.Written + parts.Output
	return &cost
}

// PartsOf returns the parts of the estimate for one answer, or nil when the list has no price for it.
func PartsOf(answer *agentlog.Step) *Parts {
	u := &answer.Tokens
	for _, tokens := range []int64{u.Input, u.CacheWrite, u.CacheRead, u.Output, answer.CacheWriteLong} {
		if tokens < 0 || tokens > maxTokens {
			return nil
		}
	}
	model := answer.Name
	r, ok := list[model[:variant.FindStringIndex(model)[0]]]
	if !ok || answer.Fast && !r.fast {
		return nil
	}
	long := min(answer.CacheWriteLong, u.CacheWrite)
	parts := Parts{
		Read:    u.CacheRead * r.cacheRead,
		Written: u.Input*r.input + (u.CacheWrite-long)*r.cacheWrite + long*r.cacheWriteLong,
		Output:  u.Output * r.output,
	}
	if r.over > 0 && u.Input+u.CacheWrite+u.CacheRead > r.over {
		parts.Read, parts.Written, parts.Output = parts.Read*r.longInput/100, parts.Written*r.longInput/100, parts.Output*r.longOutput/100
	}
	if answer.Fast {
		parts.Read, parts.Written, parts.Output = 2*parts.Read, 2*parts.Written, 2*parts.Output
	}
	return &parts
}
