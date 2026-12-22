package answers

import (
	"fmt"
	"math"

	"github.com/continua-ai/continua/internal/coding"
)

var aboutSpending = map[coding.HabitKind]string{
	coding.HabitLongSessions: "sessions went on past 200,000 tokens", coding.HabitLostCache: "paid again as new text",
	coding.HabitLargeSetup: "tokens beside the prompt",
}

// spending says what a habit costs. All of it is an estimate at list prices.
func (c *Claim) spending(h *coding.Habit) {
	s := h.Spending
	share := fmt.Sprintf("%d%% of the estimated cost (%s of %s)", percent(s.Share()), coding.Dollars(s.Nanos), coding.Dollars(s.OfNanos))
	switch h.Kind {
	case coding.HabitLongSessions:
		of := sessions(h.OfSessions)
		if s.Unpriced > 0 {
			of += " with a known price"
		}
		c.Says = fmt.Sprintf("%d of %s went on past 200,000 tokens, where each answer reads the whole conversation again. These answers took %s.",
			h.Sessions, of, share)
		c.Next = "When the user begins a new task in a long conversation, suggest a new session and write a short summary for it."
		c.Change = "When a new task begins in a long conversation, suggest a new session, and write a short summary of what it needs to know."
		c.Where = InstructionFile(h.Agent)
	case coding.HabitLostCache:
		c.Says = fmt.Sprintf("Conversations were paid again as new text %s, which took %s.%s", times(h.Times), share, lostBecause(h))
		c.Next = "Tell the user that the cache can lose a conversation, for example in a long pause or with a change of the model, and that the next answer then costs about as much as reading all of it for the first time."
	case coding.HabitLargeSetup:
		c.Says = fmt.Sprintf("The first answer of a session reads about %d,000 tokens beside the prompt, such as instructions, skills and the lists of tools. They took %s.",
			(s.Tokens+500)/1000, share)
		c.Next = "Ask the user which MCP servers, skills and instructions they still need. coding_extensions says which ones nobody used."
	}
}

func lostBecause(h *coding.Habit) string {
	pause, model := h.Spending.ByPause, h.Spending.ByModel
	switch {
	case pause > 0 && model > 0:
		return fmt.Sprintf(" %d of them came five minutes or more after the answer before, and %d after a change of the model.", pause, model)
	case pause > 0:
		return fmt.Sprintf(" %d of them came five minutes or more after the answer before.", pause)
	case model > 0:
		return fmt.Sprintf(" %d of them came after a change of the model.", model)
	}
	return ""
}

func percent(share float64) int { return int(math.Round(100 * share)) }

// Purpose is what tokens were for, as in the contract.
type Purpose struct {
	Name string
	coding.SpentOn
}

// Purposes returns all parts of what was spent, in the order of the contract.
func Purposes(s *coding.Spending) []Purpose {
	return []Purpose{
		{"history", s.History}, {"setup", s.Setup}, {"lost_cache", s.Lost}, {"new_text", s.Fresh}, {"output", s.Output}, {"subagents", s.Subagents},
	}
}
