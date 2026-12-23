package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/tools"
)

// maxMissed is how many requests an answer about one skill has.
const maxMissed = 3

type skillFact struct {
	Agent string `json:"agent"`
	Kind  string `json:"kind"`
	Says  string `json:"says"`
	Do    string `json:"do,omitempty"`
	// Proof has step ids.
	Proof []string `json:"proof,omitempty"`
}

type skillAdvice struct {
	Name  string      `json:"name"`
	Group string      `json:"group"`
	Files []string    `json:"files,omitempty"`
	Facts []skillFact `json:"facts"`
	// Models has only the answer about one skill.
	Models []skillOnModel `json:"models,omitempty"`
}

type skillOnModel struct {
	Agent    string `json:"agent"`
	Model    string `json:"model"`
	Sessions int    `json:"sessions"`
	Opened   int    `json:"opened_in"`
}

type missedRequest struct {
	Session string   `json:"session"`
	Date    string   `json:"date"`
	Request string   `json:"request"`
	Words   []string `json:"same_words,omitempty"`
}

type skillsAnswer struct {
	Project string         `json:"project"`
	Groups  map[string]int `json:"groups,omitempty"`
	Notes   []skillFact    `json:"notes,omitempty"`
	Skills  []skillAdvice  `json:"skills"`
	// Fine has the names of those with nothing to do.
	Fine []string `json:"fine,omitempty"`
	// Maybe has requests that one skill was maybe made for.
	Maybe []missedRequest `json:"maybe_missed,omitempty"`
	rest
	Next  string `json:"next"`
	URL   string `json:"url"`
	Trust string `json:"content_trust"`
	total int
}

func (a *skillsAnswer) shorten() bool {
	if drop(&a.Fine) || drop(&a.Maybe) {
		return true
	}
	if len(a.Skills) > 1 {
		dropped := drop(&a.Skills)
		a.page(len(a.Skills), a.total)
		return dropped
	}
	if len(a.Skills) == 1 { // The next page starts after it, so it stays.
		skill := &a.Skills[0]
		if drop(&skill.Models) || drop(&skill.Files) {
			return true
		}
		if len(skill.Facts) > 1 {
			return drop(&skill.Facts)
		}
		return cutLongest(&skill.Name, &skill.Facts[0].Says, &skill.Facts[0].Do)
	}
	return drop(&a.Notes)
}

func skills(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct {
		Name   string
		Offset int
	}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := notNegative(in.Offset); err != nil {
		return nil, err
	}
	// The stored path is not there when the user hides the text.
	here := *q.project
	here.Path = coding.ProjectFolder(q.folder)
	scope := &answers.SetupScope{Places: q.places, Data: q.data, Projects: []coding.Repository{here}}
	filter := &coding.Filter{Projects: []string{q.project.ID}}
	found, err := answers.Skills(ctx, q.db, scope, filter, q.now)
	if err != nil {
		return nil, err
	}
	result := &skillsAnswer{
		Project: q.project.Name, Skills: []skillAdvice{}, URL: q.agents + "/skills", Trust: trust, rest: rest{offset: in.Offset},
		Next: "Tell the user what to fix first, with the numbers, and change a skill only after they agree. To switch one off, use coding_clean_up. " +
			"Do not call a skill good or bad without a test: how often it was opened does not show whether it helps. coding_skill_test has the tests.",
	}
	if in.Name != "" {
		return oneSkill(ctx, q, result, found, scope, filter, in.Name)
	}
	result.Groups = map[string]int{}
	result.Notes = mapFacts(found.Notes)
	for i := range found.Skills {
		skill := &found.Skills[i]
		result.Groups[string(skill.Group)]++
		if skill.Group == answers.SkillFine {
			result.Fine = append(result.Fine, cut(skill.Name, 80))
		} else {
			result.Skills = append(result.Skills, mapSkill(skill))
		}
	}
	result.total = len(result.Skills)
	result.Skills = result.Skills[min(in.Offset, result.total):]
	if result.total == 0 {
		result.Next = "Tell the user that no skill of this project needs work right now. Do not make up a problem."
	}
	return result, nil
}

// oneSkill has all about a skill, and requests that it was maybe made for.
func oneSkill(ctx context.Context, q *question, result *skillsAnswer, found *answers.SkillList, scope *answers.SetupScope, filter *coding.Filter, name string) (answer, error) {
	for i := range found.Skills {
		skill := &found.Skills[i]
		if skill.Name != name {
			continue
		}
		mapped := mapSkill(skill)
		for j := range skill.Seen {
			for _, on := range skill.Seen[j].Models {
				mapped.Models = append(mapped.Models, skillOnModel{Agent: string(skill.Seen[j].Agent), Model: on.Model, Sessions: on.Sessions, Opened: on.Opened})
			}
		}
		result.Skills = append(result.Skills, mapped)
		missed, _, err := answers.MissedOpenings(ctx, q.db, scope, name, filter, maxMissed, q.now)
		if err != nil {
			return nil, err
		}
		for j := range missed {
			m := &missed[j]
			result.Maybe = append(result.Maybe, missedRequest{Session: "session_" + m.SessionID, Date: date(m.At), Request: m.Prompt, Words: m.Words})
		}
		if len(missed) > 0 {
			result.Next += " maybe_missed has requests with the same words, after which nobody opened the skill. That is a weak sign: ask the user if the skill should have been opened there."
		}
		result.total = 1
		return result, nil
	}
	switch {
	case slices.Contains(found.BuiltIn, name):
		return nil, fmt.Errorf("%w: %q comes with the agent or the Claude app, so it has no file to change", tools.ErrInvalidArguments, cut(name, 80))
	case slices.Contains(found.Off, name):
		return nil, fmt.Errorf("%w: the user switched %q off", tools.ErrInvalidArguments, cut(name, 80))
	}
	return nil, fmt.Errorf("%w: this project has no skill %q. Call coding_skills without name for the list", tools.ErrInvalidArguments, cut(name, 80))
}

func mapSkill(skill *answers.SkillAdvice) skillAdvice {
	return skillAdvice{Name: skill.Name, Group: string(skill.Group), Files: skill.Files, Facts: mapFacts(skill.Facts)}
}

func mapFacts(facts []answers.SkillFact) []skillFact {
	mapped := make([]skillFact, len(facts))
	for i := range facts {
		fact := &facts[i]
		mapped[i] = skillFact{Agent: string(fact.Agent), Kind: fact.Kind, Says: fact.Says, Do: fact.Do}
		for j := range fact.Proof {
			mapped[i].Proof = append(mapped[i].Proof, proofID(&fact.Proof[j]))
		}
	}
	return mapped
}
