package coding

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

const (
	// longContext is from how many tokens a conversation is long. Each answer reads all of it again.
	longContext = 200_000
	// shortCache is how long the providers keep a conversation at least.
	shortCache = 5 * time.Minute
	// Some of a conversation is always read again as new text. It is lost from this many tokens, and
	// from this part of it, in percent.
	leastLost, leastLostPercent = 5_000, 50
	// A conversation that got shorter by more than this part, in percent, is another text. After a
	// pause and for another model it can be the same one: an agent takes old results out then, and
	// each model counts its own tokens.
	mostShorter, mostShorterLater = 10, 50
	// promptBytes is about how many bytes of a prompt are one token.
	promptBytes = 4
)

// SpentOn is what one purpose took.
type SpentOn struct{ Tokens, Nanos int64 }

// Add returns the sum of both.
func (s SpentOn) Add(other SpentOn) SpentOn {
	return SpentOn{Tokens: s.Tokens + other.Tokens, Nanos: s.Nanos + other.Nanos}
}

// Spending says what the tokens were for. The first six add up to all tokens and to their cost.
type Spending struct {
	// Setup is what the main agent reads before it begins, beside the prompt: instructions, tools and
	// skills. It is not known for a session that goes on from another one, and then it is a part of
	// the others. History is the conversation so far, and Lost is what it had read before and what was paid again as new
	// text, because the cache did not have it any more. Fresh is new text, and Output what it wrote.
	Setup, History, Lost, Fresh, Output SpentOn
	// Subagents is all of the subagents.
	Subagents SpentOn
	// Long is what the answers of the main agent took that read a long conversation. It is a part of
	// the others.
	Long SpentOn
}

// Add returns the sum of both.
func (s *Spending) Add(other *Spending) Spending {
	return Spending{
		Setup: s.Setup.Add(other.Setup), History: s.History.Add(other.History), Lost: s.Lost.Add(other.Lost), Fresh: s.Fresh.Add(other.Fresh),
		Output: s.Output.Add(other.Output), Subagents: s.Subagents.Add(other.Subagents), Long: s.Long.Add(other.Long),
	}
}

// All is the sum of the parts.
func (s *Spending) All() SpentOn {
	return s.Setup.Add(s.History).Add(s.Lost).Add(s.Fresh).Add(s.Output).Add(s.Subagents)
}

// answerParts is one answer of an agent, with what its tokens were for.
type answerParts struct {
	row                  *codingsqlite.ListAnswersOfSessionRow
	setup, history, lost SpentOn
	output               int64
	byPause, byModel     bool
}

// conversation is what is known about an agent before its next answer.
type conversation struct {
	// setup is the size of what was there before the work, and mostSetup the most that it can be: the
	// two are only different for a session that goes on from another one.
	setup, mostSetup int64
	// prompt is about how many tokens the prompts before the first answer had.
	prompt int64
	// before is the last answer, nil before the first one.
	before *codingsqlite.ListAnswersOfSessionRow
	// isNew is true when a summary took the place of the conversation since then.
	isNew bool
}

// begin takes the size of the setup from the first answer. What the cache had already can only be
// the setup, unless the session goes on from another one.
func (c *conversation) begin(row *codingsqlite.ListAnswersOfSessionRow, prompt int64) {
	c.prompt = prompt / promptBytes
	if row.GoesOn == 1 {
		c.mostSetup = contextOf(row) / 4
		return
	}
	c.setup = max(row.CacheReadTokens, contextOf(row)-c.prompt)
	c.mostSetup = c.setup
}

// lost is how much of an answer was read before and paid again.
func (c *conversation) lost(row *codingsqlite.ListAnswersOfSessionRow, later bool) int64 {
	written, all := row.InputTokens+row.CacheWriteTokens, contextOf(row)
	if c.before == nil {
		// The earlier session read all but the prompt.
		if again := written - c.prompt; row.GoesOn == 1 && again >= max(leastLost, all*leastLostPercent/100) {
			return again
		}
		return 0
	}
	had, shorter := contextOf(c.before), int64(mostShorter)
	if later {
		shorter = mostShorterLater
	}
	// When the cache still had a part of the conversation, the rest was changed: the user went back, or
	// an old result was taken out. The same is so when it got shorter.
	if c.isNew || row.CacheReadTokens > c.mostSetup || all < had-had*shorter/100 {
		return 0
	}
	again := written - max(0, all-had)
	if again < max(leastLost, (had-c.setup)*leastLostPercent/100) {
		return 0
	}
	return again
}

// contextOf is how much the answer read.
func contextOf(row *codingsqlite.ListAnswersOfSessionRow) int64 {
	return row.InputTokens + row.CacheWriteTokens + row.CacheReadTokens
}

// spentOn says what an answer was for.
func (c *conversation) spentOn(row *codingsqlite.ListAnswersOfSessionRow) answerParts {
	p := answerParts{row: row}
	written := row.InputTokens + row.CacheWriteTokens
	setupRead := min(c.setup, row.CacheReadTokens)
	var setupWritten int64
	var isPause, isModel bool
	if before := c.before; before == nil {
		setupWritten = min(c.setup-setupRead, written)
	} else {
		isModel = row.Name != before.Name
		isPause = !isModel && row.StartedAt-before.EndedAt >= shortCache.Microseconds()
	}
	if p.lost.Tokens = c.lost(row, isPause || isModel); p.lost.Tokens > 0 {
		p.byPause, p.byModel = isPause, isModel
	}
	p.setup.Tokens, p.history.Tokens = setupRead+setupWritten, row.CacheReadTokens-setupRead
	parts := price.PartsOf(&agentlog.Step{
		Name:           row.Name,
		Tokens:         agentlog.Tokens{Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens},
		CacheWriteLong: row.CacheWriteLongTokens, Fast: row.Fast == 1,
	})
	if parts == nil {
		return p
	}
	readSetup := shareOf(parts.Read, setupRead, row.CacheReadTokens)
	p.setup.Nanos = readSetup + shareOf(parts.Written, setupWritten, written)
	p.history.Nanos = parts.Read - readSetup
	p.lost.Nanos = shareOf(parts.Written, p.lost.Tokens, written)
	p.output = parts.Output
	return p
}

// shareOf returns the part of an amount that belongs to some of its tokens.
func shareOf(nanos, tokens, of int64) int64 {
	switch {
	case of <= 0 || tokens <= 0:
		return 0
	case tokens >= of:
		return nanos
	}
	return int64(float64(nanos) * (float64(tokens) / float64(of)))
}

// setSpending says for each answer of a session what its tokens were for, and sums it up for the
// main agent.
func (u *Update) setSpending(session int64, row *codingsqlite.SetTotalsParams) error {
	rows, err := u.q.ListAnswersOfSession(u.ctx, session)
	if err != nil {
		return fmt.Errorf("read the answers of a session: %w", err)
	}
	var c conversation
	var mostLost int64
	for i := range rows {
		answer := &rows[i]
		if i > 0 && answer.Source != rows[i-1].Source {
			c = conversation{}
		}
		if answer.IsCompaction == 1 {
			c.isNew = true
			continue
		}
		counts := contextOf(answer) > 0 // Without that it says nothing about the next one.
		if counts && c.before == nil {
			prompt := int64(0)
			if answer.IsMain == 1 {
				if prompt, err = u.q.PromptBytes(u.ctx, codingsqlite.PromptBytesParams{Source: answer.Source, Request: answer.Request}); err != nil {
					return fmt.Errorf("read the size of a prompt: %w", err)
				}
			}
			c.begin(answer, prompt)
			if answer.IsMain == 1 {
				row.SetupTokens = c.setup
			}
		}
		p := c.spentOn(answer)
		if counts {
			c.before, c.isNew = answer, false
		}
		if p.changed() {
			if err := u.q.SetSpentOn(u.ctx, codingsqlite.SetSpentOnParams{
				Source: answer.Source, Seq: answer.Seq, SetupTokens: p.setup.Tokens, HistoryTokens: p.history.Tokens, LostTokens: p.lost.Tokens,
				SetupNanos: p.setup.Nanos, HistoryNanos: p.history.Nanos, LostNanos: p.lost.Nanos, OutputNanos: p.output,
			}); err != nil {
				return fmt.Errorf("store what an answer was for: %w", err)
			}
		}
		if answer.IsMain == 0 || answer.IsInherited == 1 {
			continue
		}
		row.MainNanos += deref(answer.CostNanos)
		row.SetupNanos += p.setup.Nanos
		row.LostNanos += p.lost.Nanos
		if contextOf(answer) > longContext {
			row.LongNanos += deref(answer.CostNanos)
			if row.LongSeq == nil {
				row.LongSource, row.LongSeq = &answer.Source, &answer.Seq
			}
		}
		if p.lost.Tokens > 0 {
			row.LostTimes++
			row.LostByPause += flag(p.byPause)
			row.LostByModel += flag(p.byModel)
			if p.lost.Tokens > mostLost {
				mostLost, row.LostSource, row.LostSeq = p.lost.Tokens, &answer.Source, &answer.Seq
			}
		}
	}
	return nil
}

// changed is false when the file has the same already, so that an answer is written only one time.
func (p *answerParts) changed() bool {
	r := p.row
	return SpentOn{r.SetupTokens, r.SetupNanos} != p.setup || SpentOn{r.HistoryTokens, r.HistoryNanos} != p.history ||
		SpentOn{r.LostTokens, r.LostNanos} != p.lost || r.OutputNanos != p.output
}

// spendingOf reads a sum of steps. What no part of the main agent has is new text.
func spendingOf(row *codingsqlite.SumActivityRow) Spending {
	s := Spending{
		Setup: SpentOn{row.SetupTokens, row.SetupNanos}, History: SpentOn{row.HistoryTokens, row.HistoryNanos}, Lost: SpentOn{row.LostTokens, row.LostNanos},
		Output: SpentOn{row.OutputTokens - row.SubagentOutputTokens, row.OutputNanos}, Subagents: SpentOn{row.SubagentTokens, row.SubagentNanos},
		Long: SpentOn{row.LongTokens, row.LongNanos},
	}
	known := s.All()
	all := row.InputTokens + row.CacheWriteTokens + row.CacheReadTokens + row.OutputTokens
	s.Fresh = SpentOn{all - known.Tokens, row.CostNanos - known.Nanos}
	return s
}

const (
	// A project has a habit of long sessions when they took at least one in longShare of what it cost,
	// and so on. A session is a case of a lost cache when it has the same share of its own cost, and of
	// the others when it was long or began large.
	longShare, lostShare, setupShare = 4, 10, 7
	// largeSetup is from how many tokens the start of a session is large.
	largeSetup = 40_000
)

// SpendingOf is what a habit of the setup costs.
type SpendingOf struct {
	// Nanos is what it took, of so much that the sessions of the project cost.
	Nanos, OfNanos int64
	// Tokens is the size of the start of a session, in the middle of all, for HabitLargeSetup.
	Tokens int64
	// Unpriced is how many other sessions have no known price, so that nothing is said about them.
	Unpriced int
	// ByPause and ByModel count the times of HabitLostCache that came after a pause and after a
	// change of the model.
	ByPause, ByModel int
}

// Share is how much of the cost it took, from 0 to 1.
func (s *SpendingOf) Share() float64 { return float64(s.Nanos) / float64(max(1, s.OfNanos)) }

// spendingHabits finds what makes the sessions of one project and agent cost more than they have to.
// Without prices nobody knows what weighs how much, and then it finds nothing.
func (g *group) spendingHabits() (habits []Habit) {
	var priced []*run
	var all, long, lost, setup int64
	var starts []int64
	for _, s := range g.sessions {
		if s.row.MainNanos == 0 {
			continue
		}
		priced = append(priced, &run{session: s, at: s.StartedAt, ref: StepRef{SessionID: s.ID}})
		all += s.row.CostNanos
		long += s.row.LongNanos
		lost += s.row.LostNanos
		setup += s.row.SetupNanos
		if s.row.SetupTokens > 0 {
			starts = append(starts, s.row.SetupTokens)
		}
	}
	if len(priced) == 0 {
		return nil
	}
	slices.Sort(starts)
	middle := int64(0)
	if len(starts) > 0 {
		middle = starts[len(starts)/2]
	}
	// caseOf says why a session is a case, or "" when it is none, and which answer shows it.
	add := func(kind HabitKind, share, took int64, caseOf func(row *codingsqlite.Session) (evidence string, source, seq *int64)) *Habit {
		var cases []*run
		for _, r := range priced {
			evidence, source, seq := caseOf(r.session.row)
			if evidence == "" {
				continue
			}
			c := &run{session: r.session, at: r.at, ref: r.ref, evidence: evidence}
			if source != nil && seq != nil {
				c.source, c.ref = *source, StepRef{ID: publicID(*source, *seq), SessionID: r.session.ID, Seq: *seq}
			}
			cases = append(cases, c)
		}
		if len(cases) == 0 {
			return nil
		}
		h := g.habit(kind, "", cases)
		if !h.keep(took*share >= all && len(cases) >= findingSessions) {
			return nil
		}
		h.OfTimes, h.OfSessions, h.StillTrue = len(priced), len(priced), g.lately(cases)
		could := sessionsOf(priced)
		if kind == HabitLargeSetup { // That of a session that goes on from another one is not known.
			maps.DeleteFunc(could, func(s *Session, _ bool) bool { return s.row.SetupTokens == 0 })
		}
		h.measured = h.Decision.measure(cases, could)
		h.Spending = &SpendingOf{Nanos: took, OfNanos: all, Unpriced: len(g.sessions) - len(priced)}
		habits = append(habits, h)
		return &habits[len(habits)-1]
	}
	add(HabitLongSessions, longShare, long, func(row *codingsqlite.Session) (evidence string, source, seq *int64) {
		if row.LongSeq == nil {
			return "", nil, nil
		}
		evidence = fmt.Sprintf("From here on, answers read more than %d,000 tokens.", longContext/1000)
		if row.LongNanos > 0 {
			evidence += fmt.Sprintf(" That took %s of the %s of this session.", Dollars(row.LongNanos), Dollars(row.CostNanos))
		}
		return evidence, row.LongSource, row.LongSeq
	})
	if h := add(HabitLostCache, lostShare, lost, func(row *codingsqlite.Session) (evidence string, source, seq *int64) {
		if row.LostNanos == 0 || row.LostNanos*lostShare < row.CostNanos {
			return "", nil, nil
		}
		return fmt.Sprintf("Here the agent paid again for what it had read. In this session that took %s of %s.",
			Dollars(row.LostNanos), Dollars(row.CostNanos)), row.LostSource, row.LostSeq
	}); h != nil {
		h.Times = 0
		for _, r := range priced {
			h.Times += int(r.session.row.LostTimes)
			h.Spending.ByPause += int(r.session.row.LostByPause)
			h.Spending.ByModel += int(r.session.row.LostByModel)
		}
		h.OfTimes = h.Times
	}
	if middle < largeSetup {
		setup = 0
	}
	if h := add(HabitLargeSetup, setupShare, setup, func(row *codingsqlite.Session) (evidence string, source, seq *int64) {
		if row.SetupTokens < largeSetup {
			return "", nil, nil
		}
		return fmt.Sprintf("It began with about %d,000 tokens beside the prompt, which took %s of the %s of this session.",
			(row.SetupTokens+500)/1000, Dollars(row.SetupNanos), Dollars(row.CostNanos)), nil, nil
	}); h != nil {
		h.Spending.Tokens = middle
	}
	return habits
}

// Dollars writes an estimate for a person.
func Dollars(nanos int64) string { return fmt.Sprintf("$%.2f", float64(nanos)/1e9) }
