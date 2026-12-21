package policy

import (
	"errors"
	"fmt"
	"strings"
)

// patterns are the alternatives of a match: a name matches when one of them matches all of it.
type patterns []string

// parsePatterns parses patterns that "|" separates, in which "*" is any text, also none. It
// refuses the other characters that a glob can have, because they would look as if they worked.
func parsePatterns(text string) (patterns, error) {
	list := strings.Split(text, "|")
	for _, pattern := range list {
		switch {
		case pattern == "":
			return nil, errors.New("has an empty pattern")
		case strings.TrimSpace(pattern) != pattern:
			return nil, fmt.Errorf("the pattern %q starts or ends with a space", pattern)
		case strings.ContainsAny(pattern, `?[]\`):
			return nil, fmt.Errorf("the pattern %q has a character that patterns do not support: "+
				`only * and | are special, and ?, [, ] and \ are not allowed; use * in their place`, pattern)
		}
	}
	return list, nil
}

func (p patterns) matches(name string) bool {
	for _, pattern := range p {
		if matchPattern(pattern, name) {
			return true
		}
	}
	return false
}

func matchPattern(pattern, name string) bool {
	prefix, rest, hasStar := strings.Cut(pattern, "*")
	if !hasStar {
		return name == pattern
	}
	name, ok := strings.CutPrefix(name, prefix)
	for ok {
		var literal string
		if literal, rest, hasStar = strings.Cut(rest, "*"); !hasStar {
			return strings.HasSuffix(name, literal)
		}
		_, name, ok = strings.Cut(name, literal)
	}
	return false
}
