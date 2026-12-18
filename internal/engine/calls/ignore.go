package calls

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// ErrInvalidPolicy reports a policy document that the journal cannot apply to a call.
var ErrInvalidPolicy = errors.New("invalid policy")

// sdkServer is the server of the policy document under which the rules of SDK tools and steps
// are (design 4.1).
const sdkServer = "sdk"

// argPath is a path in the arguments of a call: object keys (string) and array indexes (int).
type argPath []any

// parseArgPath parses the small JSONPath subset of the policy: "$" and then ".key" or "[n]",
// at least once, such as "$.meta.request_id" or "$.items[0].nonce".
func parseArgPath(text string) (argPath, error) {
	rest, ok := strings.CutPrefix(text, "$")
	var p argPath
	for ok && rest != "" {
		switch rest[0] {
		case '.':
			end := strings.IndexAny(rest[1:], ".[") + 1
			if end == 0 {
				end = len(rest)
			}
			p, ok = append(p, rest[1:end]), end > 1
			rest = rest[end:]
		case '[':
			end := strings.IndexByte(rest, ']')
			index, err := strconv.Atoi(rest[1:max(end, 1)])
			p, ok = append(p, index), end > 1 && err == nil && index >= 0
			rest = rest[end+1:]
		default:
			ok = false
		}
	}
	if !ok || len(p) == 0 {
		return nil, fmt.Errorf("%w: %q is not an argument path such as $.key or $.list[0]", ErrInvalidPolicy, text)
	}
	return p, nil
}

// remove removes the path from v, a value that a json.Decoder decoded, and returns v. A key
// goes from its object. An array element becomes null, so the other elements keep their
// indexes. A path that v does not have changes nothing.
func (p argPath) remove(v any) any {
	switch step := p[0].(type) {
	case string:
		object, ok := v.(map[string]any)
		switch {
		case !ok:
		case len(p) == 1:
			delete(object, step)
		default:
			if child, ok := object[step]; ok {
				object[step] = p[1:].remove(child)
			}
		}
	case int:
		array, ok := v.([]any)
		switch {
		case !ok || step >= len(array):
		case len(p) == 1:
			array[step] = nil
		default:
			array[step] = p[1:].remove(array[step])
		}
	}
	return v
}

// policyRules is the part of the policy document that the journal reads for a call key: the
// rules of each server, in order. The verdicts and the rest of the document are for the
// policy (#594).
type policyRules struct {
	Servers map[string]struct {
		Tools []struct {
			Match      string   `json:"match"`
			IgnoreArgs []string `json:"ignore_args"`
		} `json:"tools"`
	} `json:"servers"`
}

// ignoredArgs returns the paths of the arguments that the run's policy leaves out of the
// argument hash of the call, so that volatile values such as request ids or times do not keep
// a call from matching its recorded one (design 2.4). The run keeps the policy version that was
// active when it was made: a later policy never makes a recorded call look new. A replay run
// keeps the version of its source run (#592), so its calls hash as the recorded ones; with
// another version a call misses the replay set, and a write waits on a gate.
//
// The paths are the ignore_args of the first rule under the server sdk whose match names the
// tool or step name. That rule's when is not checked: the key of a call cannot depend on the
// values that it leaves out. Only SDK tools and steps have them: a caller counts its calls by
// their key before it begins one, and the shim cannot know the policy of the run (#590), so an
// MCP call hashes all its arguments. So no MCP server, also one named sdk, gets these rules.
func ignoredArgs(ctx context.Context, tx *journal.Tx, run *journal.Run, c *Call) ([]argPath, error) {
	tool := c.Tool
	if c.Kind == journal.StepKindStep {
		tool = c.StepName
	}
	if run.PolicyVersion == nil || c.Kind != journal.StepKindTool && c.Kind != journal.StepKindStep || tool == nil {
		return nil, nil
	}
	policy, err := tx.Policy(ctx, *run.PolicyVersion)
	if err != nil {
		return nil, err
	}
	var doc policyRules
	if err := json.Unmarshal(policy.Doc, &doc); err != nil {
		return nil, fmt.Errorf("%w: version %d: %w", ErrInvalidPolicy, policy.Version, err)
	}
	for i, rule := range doc.Servers[sdkServer].Tools {
		matched, err := matchTool(rule.Match, *tool)
		if err != nil {
			return nil, fmt.Errorf("version %d, rule %d of server %q: %w", policy.Version, i, sdkServer, err)
		}
		if !matched {
			continue
		}
		paths := make([]argPath, 0, len(rule.IgnoreArgs))
		for _, text := range rule.IgnoreArgs {
			p, err := parseArgPath(text)
			if err != nil {
				return nil, fmt.Errorf("version %d, rule %d of server %q: %w", policy.Version, i, sdkServer, err)
			}
			paths = append(paths, p)
		}
		return paths, nil
	}
	return nil, nil
}

// matchTool reports whether a rule's match names the tool: one of its patterns, which "|"
// separates, matches the whole name, with "*" for any text.
func matchTool(match, tool string) (bool, error) {
	for pattern := range strings.SplitSeq(match, "|") {
		matched, err := path.Match(pattern, tool)
		if err != nil {
			return false, fmt.Errorf("%w: match %q: %w", ErrInvalidPolicy, match, err)
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}
