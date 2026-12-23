package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// shownChanges is how many changes one answer has.
const shownChanges = 6

type setupEffect struct {
	Title string `json:"title"`
	// Parts are what several changes were.
	Parts []string `json:"parts,omitempty"`
	// PartsLeftOut is how many more there were.
	PartsLeftOut int    `json:"parts_left_out,omitempty"`
	On           string `json:"on"`
	// Undone is the day on which the user took it back.
	Undone string `json:"undone,omitempty"`
	Agent  string `json:"agent"`
	// Scope is project, or setup when sessions of other projects can count too.
	Scope   string   `json:"scope"`
	Verdict string   `json:"verdict"`
	Says    string   `json:"says"`
	Numbers []string `json:"numbers,omitempty"`
	Beside  string   `json:"beside,omitempty"`
}

type changesAnswer struct {
	Project string        `json:"project"`
	Changes []setupEffect `json:"changes"`
	Total   int           `json:"changes_total"`
	// Advice is why no change has an answer.
	Advice string `json:"advice,omitempty"`
	rest
	Next  string `json:"next"`
	URL   string `json:"url"`
	Trust string `json:"content_trust"`
}

func (a *changesAnswer) shorten() bool {
	if len(a.Changes) == 1 { // The next page starts after it, so it stays.
		c := &a.Changes[0]
		if drop(&c.Numbers) {
			return true
		}
		if drop(&c.Parts) {
			c.PartsLeftOut++
			return true
		}
		return cutLongest(&c.Title, &c.Beside)
	}
	dropped := drop(&a.Changes)
	a.page(len(a.Changes), a.Total)
	return dropped
}

// changes says for each change of the setup if it helped.
func changes(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct{ Offset int }
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := notNegative(in.Offset); err != nil {
		return nil, err
	}
	effects, err := answers.Effects(ctx, q.db, &coding.Filter{Projects: []string{q.project.ID}})
	if err != nil {
		return nil, err
	}
	result := &changesAnswer{
		Project: q.project.Name, Changes: []setupEffect{}, Total: len(effects), URL: q.agents + "/changes", Trust: trust, rest: rest{offset: in.Offset},
		Next: "Tell the user the numbers with the verdict. They show what came after a change and do not prove that it is the reason. For one that is worse, ask the user if they want it back.",
	}
	for i := in.Offset; i < min(in.Offset+shownChanges, len(effects)); i++ {
		e := &effects[i]
		effect := setupEffect{Title: e.Title, Parts: e.Parts, On: date(e.At), Agent: string(e.Agent), Scope: "project", Verdict: string(e.Verdict), Says: e.Says, Beside: e.Beside}
		if e.Scope != coding.ScopeProject {
			effect.Scope = "setup"
		}
		if !e.Until.IsZero() {
			effect.Undone = date(e.Until)
		}
		for i := range e.Numbers {
			effect.Numbers = append(effect.Numbers, e.Numbers[i].Says)
		}
		result.Changes = append(result.Changes, effect)
	}
	result.page(len(result.Changes), result.Total)
	if result.Advice = answers.Advice(effects); result.Advice != "" {
		result.Next = "Tell the user the advice first. No change has an answer, so do not guess from the numbers which one helped."
	}
	if result.Total == 0 {
		result.Next = "Continua knows of no change in the setup of this project, so it cannot say if one helped. Say so."
	}
	return result, nil
}
