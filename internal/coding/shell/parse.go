// Package shell says what a command line of an agent ran and what its output shows: which
// program is the main one, whether a check failed although nobody marked it, and what kind
// of error a failed command had.
//
// It looks at the structure of the line, so quoted words, here-documents and searches never
// count as the command that they contain. What it does not know stays unknown.
package shell

import (
	"path"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	// A longer line is data that somebody pasted, and nothing here can say more about it.
	maxLine = 100_000
	// How often `bash -c` can be inside `bash -c`.
	maxDepth = 4
)

// Command is one program that a line runs.
type Command struct {
	// Program is the name without its folder and without wrappers such as `env` or `npx`.
	Program string
	// Subcommand is what the program does: `test` for `go test`, `run lint` for
	// `npm run lint`, or the name of the script for an interpreter. Most programs have none.
	Subcommand string
	// Args are the words after the program, without their quotes.
	Args []string

	// feedsPipe is true when another command reads the output.
	feedsPipe bool
	// readsPipe is true when the command reads the output of another one.
	readsPipe bool
	// decides is true when the shell returns an error if this command fails.
	decides bool
	// background is true when the shell does not wait for the command.
	background bool
	// conditional is true when the command runs only after the success or the failure of
	// another one.
	conditional bool
	// pipeline is the same for the commands of one pipeline.
	pipeline int
	// writesTo is the file that gets the output.
	writesTo string
	// hidesErrors is true when the errors go to a file too.
	hidesErrors bool
	// readsFrom is the file that the shell gives as the input.
	readsFrom string
	// inline is the script of an interpreter that is in the line itself.
	inline string
}

// Line is one command line, as an agent gives it to the shell.
type Line struct {
	// Commands has the programs in the order of the line. It is empty when the shell itself
	// would not understand the line.
	Commands []Command
}

// Parse reads a line.
func Parse(line string) *Line {
	p := parser{printer: syntax.NewPrinter()}
	if len(line) <= maxLine {
		p.script(line, true, false)
	}
	return &Line{Commands: p.commands}
}

type parser struct {
	printer   *syntax.Printer
	commands  []Command
	pipelines int
	depth     int
}

// place is where a statement is in its line.
type place struct {
	decides, background, conditional, feedsPipe, readsPipe bool
	pipeline                                               int
	// writesTo is the file that gets the output of a group.
	writesTo    string
	hidesErrors bool
	// input is the here-document that the statement reads, and readsFrom the file.
	input, readsFrom string
}

// options are the settings of the shell that change which commands decide.
type options struct {
	pipefail, errexit bool
}

func (p *parser) script(text string, decides, pipefail bool) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(text), "")
	if err != nil {
		return
	}
	p.statements(file.Stmts, place{decides: decides}, &options{pipefail: pipefail})
}

// statements reads a list, whose last statement decides the result.
func (p *parser) statements(list []*syntax.Stmt, at place, set *options) {
	for i, stmt := range list {
		next := at
		next.decides = at.decides && (i == len(list)-1 || set.errexit)
		p.statement(stmt, next, set)
	}
}

func (p *parser) statement(stmt *syntax.Stmt, at place, set *options) {
	if stmt.Background {
		at.background, at.decides = true, false
	}
	if stmt.Negated {
		at.decides = false
	}
	if at.pipeline == 0 {
		p.pipelines++
		at.pipeline = p.pipelines
	}
	if file := p.outputFile(stmt.Redirs); file != "" {
		at.writesTo = file
	}
	at.hidesErrors = p.errorsGoToFile(stmt.Redirs, at)
	for _, redirect := range stmt.Redirs {
		if redirect.Hdoc != nil {
			at.input = p.word(redirect.Hdoc)
		} else if redirect.Op == syntax.RdrIn {
			at.readsFrom = p.word(redirect.Word)
		}
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		p.call(cmd, at, set)
	case *syntax.BinaryCmd:
		p.binary(cmd, at, set)
	case *syntax.Subshell:
		inner := *set
		p.statements(cmd.Stmts, at, &inner)
	case *syntax.Block:
		p.statements(cmd.Stmts, at, set)
	case *syntax.TimeClause:
		if cmd.Stmt != nil {
			p.statement(cmd.Stmt, at, set)
		}
	case *syntax.IfClause:
		p.branches(cmd, at, set)
	case *syntax.WhileClause:
		p.statements(cmd.Cond, place{readsPipe: at.readsPipe}, set)
		p.statements(cmd.Do, at, set)
	case *syntax.ForClause:
		p.statements(cmd.Do, at, set)
	case *syntax.CaseClause:
		for _, item := range cmd.Items {
			p.statements(item.Stmts, at, set)
		}
	}
	// The body of a function runs somewhere else, and the other clauses run no program.
}

func (p *parser) binary(cmd *syntax.BinaryCmd, at place, set *options) {
	left, right := at, at
	switch cmd.Op {
	case syntax.Pipe, syntax.PipeAll:
		left.feedsPipe, left.decides = true, at.decides && set.pipefail
		right.readsPipe = true
	case syntax.OrStmt:
		left.decides, right.conditional = false, true
		left.pipeline, right.pipeline = p.splitPipeline(at)
	default:
		right.conditional = true
		left.pipeline, right.pipeline = p.splitPipeline(at)
	}
	p.statement(cmd.X, left, set)
	p.statement(cmd.Y, right, set)
}

// splitPipeline gives the two sides of `&&` and `||` their own pipelines, unless a pipe reads
// the output of both.
func (p *parser) splitPipeline(at place) (left, right int) {
	if at.feedsPipe || at.readsPipe {
		return at.pipeline, at.pipeline
	}
	return 0, 0
}

func (p *parser) branches(cmd *syntax.IfClause, at place, set *options) {
	for clause := cmd; clause != nil; clause = clause.Else {
		p.statements(clause.Cond, place{}, set)
		then := at
		then.conditional = true
		p.statements(clause.Then, then, set)
	}
}

func (p *parser) call(call *syntax.CallExpr, at place, set *options) {
	words := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		words = append(words, p.word(word))
	}
	words = unwrap(words)
	if len(words) == 0 {
		return
	}
	program := path.Base(words[0])
	if program == "set" {
		set.apply(words[1:])
	}
	if script, pipefail, ok := shellScript(program, words[1:]); ok && p.depth < maxDepth {
		p.depth++
		p.nested(script, pipefail, at)
		p.depth--
		return
	}
	program, args := pythonModule(program, words[1:])
	p.commands = append(p.commands, Command{
		Program:     program,
		Subcommand:  subcommandOf(program, args),
		Args:        args,
		feedsPipe:   at.feedsPipe && !set.pipefail,
		readsPipe:   at.readsPipe,
		decides:     at.decides,
		background:  at.background,
		conditional: at.conditional,
		pipeline:    at.pipeline,
		writesTo:    at.writesTo,
		hidesErrors: at.hidesErrors,
		readsFrom:   at.readsFrom,
		inline:      inlineScript(program, args, at.input),
	})
}

// nested reads the script of `bash -c`, whose commands stand where the shell stood.
func (p *parser) nested(script string, pipefail bool, at place) {
	first := len(p.commands)
	p.script(script, at.decides, pipefail)
	for i := first; i < len(p.commands); i++ {
		command := &p.commands[i]
		command.background = command.background || at.background
		command.conditional = command.conditional || at.conditional
		if command.writesTo == "" {
			command.writesTo = at.writesTo
		}
		command.hidesErrors = command.hidesErrors || at.hidesErrors
		if at.feedsPipe || at.readsPipe {
			command.pipeline = at.pipeline
			command.feedsPipe = command.feedsPipe || at.feedsPipe
			command.readsPipe = command.readsPipe || at.readsPipe
		}
	}
}

func (o *options) apply(args []string) {
	for i, arg := range args {
		on := strings.HasPrefix(arg, "-")
		if !on && !strings.HasPrefix(arg, "+") {
			continue
		}
		if strings.Contains(arg, "e") {
			o.errexit = on
		}
		if strings.HasSuffix(arg, "o") && i+1 < len(args) {
			switch args[i+1] {
			case "pipefail":
				o.pipefail = on
			case "errexit":
				o.errexit = on
			}
		}
	}
}

// word returns a word as the program gets it. A part that only the shell can fill in stays
// as it is written.
func (p *parser) word(word *syntax.Word) string {
	var text strings.Builder
	p.parts(&text, word.Parts, false)
	return text.String()
}

func (p *parser) parts(text *strings.Builder, parts []syntax.WordPart, quoted bool) {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit:
			text.WriteString(unescape(part.Value, quoted))
		case *syntax.SglQuoted:
			text.WriteString(part.Value)
		case *syntax.DblQuoted:
			p.parts(text, part.Parts, true)
		default:
			// Print fails only when the writer does, and this one never does.
			_ = p.printer.Print(text, part)
		}
	}
}

// unescape removes the backslashes that the shell removes. Inside double quotes a backslash
// stays before most characters.
func unescape(text string, quoted bool) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && (!quoted || strings.IndexByte("$`\"\\\n", text[i+1]) >= 0) {
			i++
			if text[i] == '\n' {
				continue
			}
		}
		out.WriteByte(text[i])
	}
	return out.String()
}

// outputFile returns the file that gets the normal output.
func (p *parser) outputFile(redirects []*syntax.Redirect) string {
	for _, redirect := range redirects {
		normal := redirect.N == nil || redirect.N.Value == "1"
		switch redirect.Op {
		case syntax.RdrOut, syntax.AppOut, syntax.ClbOut, syntax.RdrAll, syntax.AppAll:
			if normal {
				return p.word(redirect.Word)
			}
		}
	}
	return ""
}

// errorsGoToFile follows the redirects from the left: `2>&1` means the place that the output
// has at that point.
func (p *parser) errorsGoToFile(redirects []*syntax.Redirect, at place) bool {
	output, errors := false, at.hidesErrors
	for _, redirect := range redirects {
		if redirect.Word == nil {
			continue
		}
		number, target := "", p.word(redirect.Word)
		if redirect.N != nil {
			number = redirect.N.Value
		}
		switch redirect.Op {
		case syntax.RdrAll, syntax.AppAll:
			output, errors = isFile(target), isFile(target)
		case syntax.RdrOut, syntax.AppOut, syntax.ClbOut:
			if number == "2" {
				errors = isFile(target)
			} else {
				output = isFile(target)
			}
		case syntax.DplOut:
			if number == "2" && target == "1" {
				errors = output
			}
		}
	}
	return errors
}

// Main is the command that the line is there for: the first one that does more than prepare
// or read, or else the first one that reads. It is nil when the line runs no program.
func (l *Line) Main() *Command {
	for _, does := range []func(*Command) bool{
		func(c *Command) bool { return !c.prepares() && !c.readsOnly() && !c.shortens() },
		func(c *Command) bool { return !c.prepares() },
	} {
		if i := slices.IndexFunc(l.Commands, func(c Command) bool { return does(&c) }); i >= 0 {
			return &l.Commands[i]
		}
	}
	if len(l.Commands) > 0 {
		return &l.Commands[0]
	}
	return nil
}

// ReadsOnly is true when no command of the line changes anything.
func (l *Line) ReadsOnly() bool {
	return !slices.ContainsFunc(l.Commands, func(c Command) bool {
		return !c.prepares() && !c.readsOnly()
	})
}
