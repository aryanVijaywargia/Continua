package shell

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// maxBareCheck is how long a command can be that a person is to read and use again.
const maxBareCheck = 200

// BareCheck returns the part of the line that runs a check, to be used again in another line:
// with the `cd` before it, and without the filters after it. It is "" when the line does
// anything else, when it only works in one place, and when it has a value that can be private.
func BareCheck(line string) string {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(line), "")
	if err != nil {
		return ""
	}
	var parts []string
	for i, stmt := range file.Stmts {
		command := Parse(sourceOf(line, stmt)).Commands
		if i < len(file.Stmts)-1 && len(command) == 1 && command[0].Program == "set" {
			continue
		}
		part, isCheck := bareCheck(line, stmt)
		if part == "" || isCheck != (i == len(file.Stmts)-1) {
			return ""
		}
		parts = append(parts, part)
	}
	bare := strings.Join(parts, " && ")
	if len(bare) > maxBareCheck || strings.Contains(bare, "\n") {
		return ""
	}
	return bare
}

// bareCheck returns a statement without its filters, and whether it runs a check. The others
// that it returns are a `cd`.
func bareCheck(line string, stmt *syntax.Stmt) (bare string, isCheck bool) {
	if stmt.Background || stmt.Negated || slices.ContainsFunc(stmt.Redirs, func(r *syntax.Redirect) bool { return r.Op != syntax.DplOut }) {
		return "", false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		text := sourceOf(line, cmd)
		commands := Parse(text).Commands
		if len(commands) != 1 {
			return "", false
		}
		c := &commands[0]
		if isPrivate(cmd) {
			return "", false
		}
		if c.Program == "cd" && len(c.Args) == 1 {
			return text, false
		}
		if directTool(c) != nil || checkScript.MatchString(c.script()) {
			return text, true
		}
	case *syntax.BinaryCmd:
		left, isCheck := bareCheck(line, cmd.X)
		switch cmd.Op {
		case syntax.Pipe, syntax.PipeAll:
			filter := Parse(": | " + sourceOf(line, cmd.Y)).Commands
			if isCheck && len(filter) == 2 && filter[1].isFilter() {
				return left, true
			}
		case syntax.AndStmt:
			if right, isCheck2 := bareCheck(line, cmd.Y); left != "" && !isCheck && right != "" {
				return left + " && " + right, isCheck2
			}
		}
	}
	return "", false
}

var (
	// privateWord is a variable, an address, or a path from the root or the home folder. A word
	// can be a script of its own, as in `bash -c`.
	privateWord = regexp.MustCompile("[$][\\w({]|`|" + `(^|[\s;&|("'])\w+\+?=|(^(-\w)?|[=:,;@("'\s])[/~]|(^|[=\s"'])[A-Za-z]:\\`)
	// secretOption is an option whose value can be a secret that no pattern knows.
	secretOption = regexp.MustCompile(`(?i)(^|\s)--?[\w-]*(token|passw|secret|key|auth|cred)`)
)

// isPrivate is true for a command with values that belong to one computer or one moment, or that
// can be a secret. Only a relative path and the options of the tool are for everybody.
func isPrivate(call *syntax.CallExpr) bool {
	if len(call.Assigns) > 0 {
		return true
	}
	p := parser{printer: syntax.NewPrinter()}
	return slices.ContainsFunc(call.Args, func(word *syntax.Word) bool {
		expands := false
		syntax.Walk(word, func(node syntax.Node) bool {
			switch node.(type) {
			case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp, *syntax.ProcSubst:
				expands = true
			}
			return !expands
		})
		text := p.word(word)
		return expands || privateWord.MatchString(text) || secretOption.MatchString(text)
	})
}

func sourceOf(line string, node syntax.Node) string {
	return line[node.Pos().Offset():node.End().Offset()]
}
