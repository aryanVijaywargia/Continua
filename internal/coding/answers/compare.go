package answers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// longestCompared is how much text of rules an agent gets to compare, in bytes.
const longestCompared = 100 << 10

// RulesTarget are the rules of two files of a project that an agent compares.
type RulesTarget struct {
	// Project is the id of the project.
	Project        string
	Claude, Shared []agentsetup.SharedRule
	// Known are the pairs of the answer before. The user can have picked one of the two rules already.
	Known []FoundPair
}

// Subject is what stands for the work in the store.
func (t *RulesTarget) Subject() string { return coding.CompareSubject(t.Project) }

// ComparedRules is what an agent found, as it is in the store.
type ComparedRules struct {
	// Of stands for the rules that it compared.
	Of    string      `json:"of"`
	Pairs []FoundPair `json:"pairs"`
	// Left is how many more it found, for which a list that a person looks through has no place.
	Left int `json:"left,omitempty"`
}

// FoundPair is an agentsetup.RulePair in the store.
type FoundPair struct {
	Claude string              `json:"claude"`
	Shared string              `json:"shared"`
	Kind   agentsetup.PairKind `json:"kind"`
	More   agentsetup.Pick     `json:"more,omitempty"`
	Why    string              `json:"why,omitempty"`
}

// Stands is another text when one of the rules is another one.
func (t *RulesTarget) Stands() string {
	sum := sha256.New()
	for _, rules := range [][]agentsetup.SharedRule{t.Claude, t.Shared} {
		for i := range rules {
			sum.Write([]byte(rules[i].ID + "\n"))
		}
		sum.Write([]byte("\n"))
	}
	return hex.EncodeToString(sum.Sum(nil)[:6])
}

// Text is how the store has it.
func (c *ComparedRules) Text() (string, error) {
	data, err := json.Marshal(c)
	return string(data), err
}

// comparedIn reads what Text wrote, or returns nil.
func comparedIn(text string) *ComparedRules {
	var c ComparedRules
	if text == "" || json.Unmarshal([]byte(text), &c) != nil {
		return nil
	}
	return &c
}

func (c *ComparedRules) pairs() (pairs []agentsetup.RulePair) {
	if c == nil {
		return nil
	}
	for _, pair := range c.Pairs {
		pairs = append(pairs, agentsetup.RulePair(pair))
	}
	return pairs
}

// ToCompare returns the rules of which an agent can say if they fit together, or nil when there are none.
func (s *SharedSetup) ToCompare() *RulesTarget {
	target := &RulesTarget{Project: s.Project.ID}
	target.Claude, target.Shared = s.Rules.ToCompare()
	long := 0
	for _, rules := range [][]agentsetup.SharedRule{target.Claude, target.Shared} {
		for i := range rules {
			long += len(rules[i].Text)
		}
	}
	if long == 0 || long > longestCompared {
		return nil
	}
	for _, pair := range s.Rules.Found {
		target.Known = append(target.Known, FoundPair(pair))
	}
	return target
}

// LeftOut is how many pairs of the last answer have no place in the list.
func (s *SharedSetup) LeftOut() int {
	if s.compared == nil {
		return 0
	}
	return s.compared.Left
}

// Compared reports whether an agent compared the rules, and whether they are other ones since then. Without rules to
// compare, an answer of before says nothing.
func (s *SharedSetup) Compared() (isDone, isOld bool) {
	target := s.ToCompare()
	if s.compared == nil || target == nil {
		return false, false
	}
	return true, target.Stands() != s.compared.Of
}
