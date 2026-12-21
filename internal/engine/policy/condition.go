package policy

import (
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
)

// truth is the value of a condition. The order makes all the least and any the greatest of
// their comparisons.
type truth int

const (
	no truth = iota
	// unknown is for a comparison that cannot be evaluated: see the package documentation.
	unknown
	yes
)

func (t truth) not() truth { return yes - t }

func truthOf(b bool) truth {
	if b {
		return yes
	}
	return no
}

// condition is the when of a rule. It has at least one comparison.
type condition struct {
	// any is true when one comparison is enough.
	any         bool
	comparisons []comparison
}

func (c *condition) holds(args any) truth {
	result := c.comparisons[0].holds(args)
	for i := range c.comparisons[1:] {
		next := c.comparisons[i+1].holds(args)
		if c.any {
			result = max(result, next)
		} else {
			result = min(result, next)
		}
	}
	return result
}

// operator is the op of a comparison.
type operator string

const (
	opEqual          operator = "=="
	opNotEqual       operator = "!="
	opGreater        operator = ">"
	opGreaterOrEqual operator = ">="
	opLess           operator = "<"
	opLessOrEqual    operator = "<="
	opIn             operator = "in"
	opNotIn          operator = "not_in"
	opMatches        operator = "matches"
	opExists         operator = "exists"
)

var operators = []operator{
	opEqual, opNotEqual, opGreater, opGreaterOrEqual, opLess, opLessOrEqual, opIn, opNotIn, opMatches, opExists,
}

// comparison compares one argument of a call with the values of the rule.
type comparison struct {
	path Path
	op   operator
	// operands are the values of the rule, all of one type: string, bool or *big.Rat. Only in
	// and not_in have more than one, and matches has none.
	operands []any
	patterns patterns
}

func (c *comparison) holds(args any) truth {
	value, found := c.path.lookup(args)
	if c.op == opExists {
		return truthOf(found == c.operands[0].(bool))
	}
	if !found {
		return unknown
	}
	switch c.op {
	case opEqual, opIn:
		return c.equalsOne(value)
	case opNotEqual, opNotIn:
		return c.equalsOne(value).not()
	case opMatches:
		text, ok := value.(string)
		if !ok {
			return unknown
		}
		return truthOf(c.patterns.matches(text))
	}
	number, ok := rational(value)
	if !ok {
		return unknown
	}
	order := number.Cmp(c.operands[0].(*big.Rat))
	switch c.op {
	case opGreater:
		return truthOf(order > 0)
	case opGreaterOrEqual:
		return truthOf(order >= 0)
	case opLess:
		return truthOf(order < 0)
	default:
		return truthOf(order <= 0)
	}
}

// equalsOne reports whether the value equals one of the operands. It is unknown for a value of
// another type than theirs: many tools read "5" as 5.
func (c *comparison) equalsOne(value any) truth {
	result := no
	number, isNumber := rational(value)
	for _, operand := range c.operands {
		equal := unknown
		switch operand := operand.(type) {
		case *big.Rat:
			if isNumber {
				equal = truthOf(number.Cmp(operand) == 0)
			}
		case string:
			if text, ok := value.(string); ok {
				equal = truthOf(text == operand)
			}
		case bool:
			if b, ok := value.(bool); ok {
				equal = truthOf(b == operand)
			}
		}
		result = max(result, equal)
	}
	return result
}

// The bounds of a number that a comparison reads. The arguments come from an agent, and an
// exact 1e999999999 would take all the memory.
const (
	maxNumberLength   = 1000
	maxNumberExponent = 1000
)

// rational returns the exact value of v when it is a number within the bounds: a double would
// round a large id to its neighbour.
func rational(v any) (*big.Rat, bool) {
	number, ok := v.(json.Number)
	if !ok || len(number) > maxNumberLength {
		return nil, false
	}
	if _, text, found := strings.Cut(strings.ToLower(string(number)), "e"); found {
		exponent, err := strconv.Atoi(text)
		if err != nil || exponent > maxNumberExponent || exponent < -maxNumberExponent {
			return nil, false
		}
	}
	return new(big.Rat).SetString(string(number))
}
