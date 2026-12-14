package journal

import (
	"encoding/json"
	"strings"
	"time"
)

// Verdicts and effects (design 4.1, 3.5).
const (
	VerdictAllow    = "allow"
	VerdictApproval = "require_approval"
	VerdictDeny     = "deny"

	EffectRead  = "read"
	EffectWrite = "write"
)

// Policy is the prototype's policy document: a verdict and effect per server and tool,
// with exact tool names. The default is allow-and-record, and every tool is a write
// unless a rule marks it read.
type Policy struct {
	Servers map[string]ServerPolicy `json:"servers,omitempty"`
	// GateTimeoutS is how long a gate stays open; 24 h when 0.
	GateTimeoutS int64 `json:"gate_timeout_s,omitempty"`
}

// ServerPolicy is the policy of one MCP server.
type ServerPolicy struct {
	Default string              `json:"default,omitempty"`
	Tools   map[string]ToolRule `json:"tools,omitempty"`
}

// ToolRule is the policy of one tool.
type ToolRule struct {
	Verdict string    `json:"verdict,omitempty"`
	Effect  string    `json:"effect,omitempty"`
	Undo    *UndoRule `json:"undo,omitempty"`
}

// UndoRule names the compensator of a tool. A string value "{{args.k}}" or
// "{{result.k}}" in Args takes the original call's argument or result field k.
type UndoRule struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// Rule is the policy that applies to one call.
type Rule struct {
	Verdict     string
	Effect      string
	Undo        *UndoRule
	GateTimeout time.Duration
}

// Rule returns the rule for server and tool.
func (p *Policy) Rule(server, tool string) Rule {
	r := Rule{Verdict: VerdictAllow, Effect: EffectWrite, GateTimeout: 24 * time.Hour}
	if p.GateTimeoutS > 0 {
		r.GateTimeout = time.Duration(p.GateTimeoutS) * time.Second
	}
	sp, ok := p.Servers[server]
	if !ok {
		return r
	}
	if sp.Default != "" {
		r.Verdict = sp.Default
	}
	if tr, ok := sp.Tools[tool]; ok {
		if tr.Verdict != "" {
			r.Verdict = tr.Verdict
		}
		if tr.Effect != "" {
			r.Effect = tr.Effect
		}
		r.Undo = tr.Undo
	}
	return r
}

// undoCall is a resolved compensator call, stored on the original step at completion.
type undoCall struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
}

// resolveUndo fills the rule's templates from the call's arguments and result. ok is
// false when a template names a field that is not there.
func resolveUndo(rule *UndoRule, args, result json.RawMessage) (undoCall, bool) {
	var argMap map[string]any
	_ = json.Unmarshal(args, &argMap)
	resultMap := structuredResult(result)
	call := undoCall{Tool: rule.Tool, Args: map[string]any{}}
	for k, v := range rule.Args {
		s, isString := v.(string)
		if !isString || !strings.HasPrefix(s, "{{") || !strings.HasSuffix(s, "}}") {
			call.Args[k] = v
			continue
		}
		source, field, _ := strings.Cut(strings.TrimSpace(s[2:len(s)-2]), ".")
		var value any
		var found bool
		switch source {
		case "args":
			value, found = argMap[field]
		case "result":
			value, found = resultMap[field]
		}
		if !found {
			return undoCall{}, false
		}
		call.Args[k] = value
	}
	return call, true
}

// structuredResult reads a CallToolResult's structuredContent, or else its first text
// block parsed as a JSON object.
func structuredResult(result json.RawMessage) map[string]any {
	var r struct {
		StructuredContent map[string]any `json:"structuredContent"`
		Content           []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(result, &r) != nil {
		return nil
	}
	if r.StructuredContent != nil {
		return r.StructuredContent
	}
	for _, c := range r.Content {
		if c.Type == "text" {
			var m map[string]any
			if json.Unmarshal([]byte(c.Text), &m) == nil {
				return m
			}
			return nil
		}
	}
	return nil
}
