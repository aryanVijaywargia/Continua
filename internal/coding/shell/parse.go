// Package shell says what a command line of an agent ran and what its output shows: which
// program is the main one, whether a check failed although nobody marked it, and what kind
// of error a failed command had.
//
// It looks at the structure of the line, so quoted words, here-documents and searches never
// count as the command that they contain. What it does not know stays unknown.
package shell

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	// A longer line is data that somebody pasted, and nothing here can say more about it.
	maxLine = 100_000
	// How often `bash -c` can be inside `bash -c`.
	maxDepth = 4
	// The longest value of a variable that is looked at. Each use has a copy of it.
	maxValue = 1000
	// How many commands of a line are read for what is inside them. An `eval` in another one is read
	// again for each level.
	maxInners = 200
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
	// hasToFail is true when the shell returns an error if this command does not fail.
	hasToFail bool
	// background is true when the shell does not wait for the command.
	background bool
	// after is the last condition under which the command runs, or nil.
	after *condition
	// repeats is true when the command can run more than once.
	repeats bool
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
	// open is true when another command adds arguments to it, as `xargs` does.
	open bool
}

// condition is that the commands from first up to last, without last itself, have failed, or
// have not.
type condition struct {
	first, last int
	failed      bool
	before      *condition
}

// Line is one command line, as an agent gives it to the shell.
type Line struct {
	// Commands has the programs in the order of the line. It is empty when the shell itself
	// would not understand the line.
	Commands []Command
	// inner has the programs that run inside another command of the line, as in `$(...)` or after
	// `xargs`. They say nothing about the result of the line, so only SharesWork looks at them.
	inner []Command
	// silent is true when something that is no command decides the result too, such as `[[ ]]`.
	silent bool
	// works is what SharesWork compares, or nil before the first time.
	works *works
	text  string
}

// Parse reads a line.
func Parse(line string) *Line {
	p := parser{printer: syntax.NewPrinter(), variables: map[string]variable{}, inners: new(int)}
	if len(line) <= maxLine {
		p.script(line, place{decides: true}, options{})
	}
	return &Line{Commands: p.commands, inner: p.inner, silent: p.silent, text: line}
}

type parser struct {
	printer   *syntax.Printer
	commands  []Command
	inner     []Command
	silent    bool
	pipelines int
	depth     int
	// last is the pipeline whose result $? has.
	last      pipeline
	variables map[string]variable
	// inners counts how often the line had something inside another command.
	inners *int
}

// variable is what the line itself gives a variable of the shell.
type variable struct {
	// result has the commands whose exit code it is.
	result []span
	// value is "" when the line does not say it, or says two of them.
	value string
}

// span is the commands from first up to end, without end itself.
type span struct{ first, end int }

// pipeline has the commands of each part of a pipeline. It is empty for something that is no
// program, such as `(( ))`.
type pipeline struct {
	parts []span
	// any is true when a failure of any part is that of the pipeline.
	any bool
	// others are the commands that can have the result instead, as in the other branches of an
	// `if`.
	others []span
}

// result returns the commands that $? can be from.
func (l pipeline) result() []span {
	if l.any || len(l.parts) == 0 {
		return slices.Concat(l.parts, l.others)
	}
	return slices.Concat(l.parts[len(l.parts)-1:], l.others)
}

// or returns the result of a line that runs one of the two.
func (l pipeline) or(other pipeline) pipeline {
	l.others = slices.Concat(l.others, other.parts, other.others)
	return l
}

// place is where a statement is in its line.
type place struct {
	decides, hasToFail, background, feedsPipe, readsPipe, repeats, hidesErrors bool
	// guards is true on the left of `&&` and `||`.
	guards   bool
	pipeline int
	after    *condition
	// writesTo is the file that gets the output of a group.
	writesTo string
	// input is the here-document that the statement reads, and readsFrom the file.
	input, readsFrom string
}

// options are the settings of the shell that change which commands decide.
type options struct {
	pipefail, errexit bool
}

func (p *parser) script(text string, at place, set options) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(text), "")
	if err != nil {
		return
	}
	p.forgetHidden(file)
	p.statements(file.Stmts, at, &set)
	syntax.Walk(file, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.CmdSubst:
			p.inside(func(p *parser) { p.statements(node.Stmts, place{}, &options{}) })
		case *syntax.ProcSubst:
			p.inside(func(p *parser) { p.statements(node.Stmts, place{}, &options{}) })
		}
		return true
	})
}

// inside reads commands that run inside another one.
func (p *parser) inside(read func(p *parser)) {
	*p.inners++
	if *p.inners > maxInners {
		return
	}
	inner := parser{printer: p.printer, depth: p.depth, variables: map[string]variable{}, inners: p.inners}
	read(&inner)
	p.inner = slices.Concat(p.inner, inner.commands, inner.inner)
}

// started reads the command that this program gets as its arguments and runs.
func (p *parser) started(program string, args []string) {
	if p.depth >= maxDepth {
		return
	}
	p.depth++
	defer func() { p.depth-- }()
	switch program {
	case "eval":
		p.inside(func(p *parser) { p.script(strings.Join(args, " "), place{}, options{}) })
	case "xargs":
		end := optionsEnd(args, []string{"-a", "-d", "-E", "-I", "-L", "-n", "-P", "-s"})
		p.runOpen(args[end:], replacedBy(args[:end]))
	case "find":
		for i, arg := range args {
			if !strings.HasPrefix(arg, "-exec") && !strings.HasPrefix(arg, "-ok") {
				continue
			}
			words := args[i+1:]
			if end := slices.IndexFunc(words, func(word string) bool { return word == ";" || word == "+" }); end >= 0 {
				words = words[:end]
			}
			p.runOpen(words, "{}")
		}
	}
}

// replacedBy returns the word that xargs puts its input in the place of.
func replacedBy(options []string) string {
	for i, option := range options {
		if word, ok := strings.CutPrefix(option, "-I"); ok && word != "" {
			return word
		} else if ok && i+1 < len(options) {
			return options[i+1]
		}
	}
	return "{}"
}

// runOpen reads the command that `xargs` or `find` starts, without the places for its arguments.
func (p *parser) runOpen(words []string, input string) {
	isPlace := func(word string) bool { return word == input }
	words = slices.DeleteFunc(slices.Clone(words), isPlace)
	p.inside(func(p *parser) {
		p.run(words, place{}, &options{})
		for i := range p.commands {
			c := &p.commands[i] // The place can also be in the script of a shell.
			c.Args, c.open = slices.DeleteFunc(slices.Clone(c.Args), isPlace), true
		}
	})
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
	if at.decides && !stmt.Negated && !at.guards {
		p.expectFailure(stmt.Cmd)
	}
	p.silent = p.silent || at.decides && isSilent(stmt.Cmd)
	if stmt.Negated {
		at.hasToFail, at.decides = at.decides, false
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
		first := len(p.commands)
		p.call(cmd, at, set)
		p.last = pipeline{}
		if len(p.commands) > first {
			p.last.parts = []span{{first, len(p.commands)}}
		}
	case *syntax.DeclClause:
		p.assign(cmd.Args)
		p.last = pipeline{}
	case *syntax.TestClause, *syntax.ArithmCmd, *syntax.LetClause:
		p.last = pipeline{}
	case *syntax.BinaryCmd:
		p.binary(cmd, at, set)
	case *syntax.Subshell:
		inner, variables, first := *set, maps.Clone(p.variables), len(p.commands)
		p.statements(cmd.Stmts, at, &inner)
		p.variables = variables
		if inner.errexit || slices.ContainsFunc(p.commands[first:], func(c Command) bool { return c.Program == "exit" }) {
			p.last = pipeline{parts: []span{{first, len(p.commands)}}} // Any command can end it.
		}
	case *syntax.Block:
		p.statements(cmd.Stmts, at, set)
	case *syntax.TimeClause:
		if cmd.Stmt != nil {
			p.statement(cmd.Stmt, at, set)
		}
	case *syntax.IfClause:
		p.branches(cmd, at, set)
	case *syntax.WhileClause:
		at.repeats = true
		p.statements(cmd.Cond, place{readsPipe: at.readsPipe, repeats: true}, set)
		p.statements(cmd.Do, at, set)
	case *syntax.ForClause:
		at.repeats = true
		if loop, ok := cmd.Loop.(*syntax.WordIter); ok {
			p.forget(loop.Name.Value)
		}
		p.statements(cmd.Do, at, set)
	case *syntax.CaseClause:
		before, last := p.last, pipeline{}
		for _, item := range cmd.Items {
			p.last = before
			p.statements(item.Stmts, at, set)
			if len(item.Stmts) > 0 {
				last = p.last.or(last)
			}
		}
		p.last = last
	}
	// The body of a function runs somewhere else, and the other clauses run no program.
}

// isSilent is true for what fails without a word and is no command: a condition, and a variable that
// gets the output of a command.
func isSilent(cmd syntax.Command) (silent bool) {
	switch cmd := cmd.(type) {
	case *syntax.TestClause, *syntax.ArithmCmd, *syntax.LetClause:
		return true
	case *syntax.CallExpr:
		if len(cmd.Args) > 0 {
			return false
		}
		syntax.Walk(cmd, func(node syntax.Node) bool {
			_, runs := node.(*syntax.CmdSubst)
			silent = silent || runs
			return !silent
		})
	}
	return silent
}

func (p *parser) binary(cmd *syntax.BinaryCmd, at place, set *options) {
	left, right := at, at
	isPipe := cmd.Op == syntax.Pipe || cmd.Op == syntax.PipeAll
	if isPipe {
		left.feedsPipe, left.decides = true, at.decides && set.pipefail
		left.hasToFail = at.hasToFail && set.pipefail
		right.readsPipe = true
	} else {
		left.decides = at.decides && cmd.Op != syntax.OrStmt
		left.pipeline, right.pipeline = p.splitPipeline(at)
		left.guards = true
	}
	first := len(p.commands)
	if isPipe { // Each part has its own shell.
		variables := maps.Clone(p.variables)
		p.statement(cmd.X, left, set)
		parts, middle := []span{{first, len(p.commands)}}, len(p.commands)
		if x, ok := cmd.X.Cmd.(*syntax.BinaryCmd); ok && (x.Op == syntax.Pipe || x.Op == syntax.PipeAll) {
			parts = p.last.parts
		}
		p.statement(cmd.Y, right, set)
		p.last = pipeline{parts: append(parts, span{middle, len(p.commands)}), any: set.pipefail}
		p.variables = variables
		return
	}
	p.statement(cmd.X, left, set)
	x := p.last
	right.after = p.when(at, first, (cmd.Op == syntax.OrStmt) != cmd.X.Negated)
	p.statement(cmd.Y, right, set)
	if cmd.Op == syntax.AndStmt { // After a failure of the left side, the right one does not run.
		p.last = p.last.or(x)
	}
}

// when adds to the conditions of a place that the commands since first have failed, or not.
func (p *parser) when(at place, first int, failed bool) *condition {
	return &condition{first, len(p.commands), failed, at.after}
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
	last := pipeline{}
	defer func() { p.last = last }()
	for clause := cmd; clause != nil; clause = clause.Else {
		if len(clause.Cond) == 0 { // The last else.
			p.statements(clause.Then, at, set)
			last = p.last.or(last)
			return
		}
		first, negated := len(p.commands), clause.Cond[len(clause.Cond)-1].Negated
		p.statements(clause.Cond, place{repeats: at.repeats}, set)
		then := at
		then.after = p.when(at, first, negated)
		at.after = p.when(at, first, !negated)
		condition := p.last
		p.statements(clause.Then, then, set)
		last, p.last = p.last.or(last), condition
	}
}

// codeOf is an exit code: that of the last command, or a variable. A failureTest is true only
// when that code says that something failed.
var (
	codeOf      = regexp.MustCompile(`^"?\$\{?(\?|\w+)(?:\[([\w@*]+)\])?\}?"?$`)
	failureTest = regexp.MustCompile(`^(?:test|\[|\[\[|\(\() ?("?\$?\{?(?:\?|\w+)(?:\[[\w@*]+\])?\}?"?) (?:(?:-ne|-gt|!=|>) 0+|(?:-eq|-ge|=|==|>=) 0*[1-9]\d*) ?(?:\]|\]\]|\)\))?$|^\(\((\$?\{?(?:\?|\w+)(?:\[\w+\])?\}?)\)\)$`)
)

// resultOf returns the commands that an exit code is from.
func (p *parser) resultOf(code string) []span {
	name := codeOf.FindStringSubmatch(code)
	if name == nil {
		return nil
	}
	parts := p.last.parts
	index, err := strconv.Atoi(name[2])
	switch {
	case !strings.EqualFold(name[1], "PIPESTATUS"):
		if name[1] != "?" {
			return p.variables[name[1]].result
		}
		return p.last.result()
	case name[1] == "pipestatus": // That of zsh, which counts from 1.
		index--
	}
	if name[2] != "" && err != nil || name[2] == "" && index < 0 {
		return slices.Concat(parts, p.last.others) // All of them, or one that only the shell knows.
	}
	if index < 0 || index >= len(parts) {
		return p.last.others
	}
	return slices.Concat(parts[index:index+1], p.last.others)
}

func (p *parser) assign(assigns []*syntax.Assign) {
	for _, set := range assigns {
		if set.Name != nil && set.Value == nil && !set.Naked {
			p.forget(set.Name.Value) // An array, or nothing.
		}
		if set.Name != nil && set.Value != nil {
			name := set.Name.Value
			next := variable{result: p.resultOf(p.word(set.Value)), value: p.valueOf(set)}
			if before, ok := p.variables[name]; ok && before.value != next.value {
				next.value = "" // Which one it is can depend on a condition.
			}
			p.variables[name] = next
		}
	}
}

var (
	variableWord = regexp.MustCompile(`^\$(?:(\w+)|\{(\w+)\})$`)
	// whichProgram looks for the folder of a program.
	whichProgram = regexp.MustCompile(`^\$\((?:which|command -v|type -[pP]) ([\w./+-]+)( 2> ?/dev/null)?\)$`)
	substitution = regexp.MustCompile(`\$\([^()]*\)`)
	// onlyShell is a part of a value that only the shell can fill in, and that can have spaces.
	onlyShell = regexp.MustCompile(`\$\([^)]|\$\{\w*[^\w}]`)
)

// valueOf returns the value that a variable gets, or "" when the line does not say it.
func (p *parser) valueOf(set *syntax.Assign) string {
	text := p.word(set.Value)
	if set.Append || len(text) > maxValue {
		return ""
	}
	if name := variableWord.FindStringSubmatch(text); name != nil {
		return p.variables[name[1]+name[2]].value
	}
	if which := whichProgram.FindStringSubmatch(text); which != nil {
		return which[1]
	}
	// In `$(git rev-parse --show-toplevel)/bin/lint` the program is known, and its folder is not.
	text = substitution.ReplaceAllString(text, "$$()")
	words := strings.Fields(text)
	if len(words) == 0 || isAssignment(words[0]) || onlyShell.MatchString(text) || strings.Contains(programName(words[0]), "$") {
		return ""
	}
	return text
}

// filledIn returns the words of a command, whose program can be in a variable of the line.
func (p *parser) filledIn(words []string, args []*syntax.Word) []string {
	words = unwrap(words)
	if len(words) == 0 {
		return words
	}
	name := variableWord.FindStringSubmatch(words[0])
	if name == nil {
		return words
	}
	value := p.variables[name[1]+name[2]].value
	if value == "" {
		return words
	}
	// unwrap only removes words at the start.
	parts := args[len(args)-len(words)].Parts
	if len(parts) != 1 {
		return words
	}
	switch part := parts[0].(type) {
	case *syntax.ParamExp:
		return append(strings.Fields(value), words[1:]...)
	case *syntax.DblQuoted: // The shell does not split it, so a value with spaces is a path or no program.
		if len(part.Parts) == 1 && isExpansion(part.Parts[0]) && (value[0] == '/' || !strings.ContainsAny(value, " \t\n")) {
			return append([]string{value}, words[1:]...)
		}
	}
	return words
}

func isExpansion(part syntax.WordPart) bool {
	_, ok := part.(*syntax.ParamExp)
	return ok
}

// forget is for a variable that gets a value which the line does not say.
func (p *parser) forget(names ...string) {
	for _, name := range names {
		name = strings.TrimPrefix(name, "-v") // As in `printf -vX`.
		p.variables[name] = variable{result: p.variables[name].result}
	}
}

// forgetHidden is for the variables that get a value where only a running shell sees when: in a
// function, in a calculation, and with `${X:=value}`.
func (p *parser) forgetHidden(script *syntax.File) {
	syntax.Walk(script, func(node syntax.Node) bool {
		switch node := node.(type) {
		case *syntax.FuncDecl:
			syntax.Walk(node.Body, func(node syntax.Node) bool {
				if set, ok := node.(*syntax.Assign); ok && set.Name != nil {
					p.forget(set.Name.Value)
				}
				return true
			})
		case *syntax.BinaryArithm:
			if word, ok := node.X.(*syntax.Word); ok && strings.HasSuffix(node.Op.String(), "=") {
				p.forget(word.Lit())
			}
		case *syntax.ParamExp:
			if node.Param != nil && node.Exp != nil && (node.Exp.Op == syntax.AssignUnset || node.Exp.Op == syntax.AssignUnsetOrNull) {
				p.forget(node.Param.Value)
			}
		}
		return true
	})
}

// sets has the programs of the shell that give their arguments another value.
var sets = []string{"getopts", "mapfile", "printf", "read", "readarray", "unset"}

// expectFailure notes the commands that have to fail for this last statement to go well, as in
// a proof that a test finds a bug.
func (p *parser) expectFailure(cmd syntax.Command) {
	switch cmd := cmd.(type) {
	case *syntax.TestClause, *syntax.ArithmCmd:
	case *syntax.CallExpr:
		if len(cmd.Args) == 0 {
			return
		}
	default:
		return
	}
	var text strings.Builder
	_ = p.printer.Print(&text, cmd)
	test := failureTest.FindStringSubmatch(text.String())
	if test == nil {
		return
	}
	code := test[1] + test[2]
	if !strings.Contains(code, "$") {
		code = "$" + code // In `(( ))` a variable needs no dollar.
	}
	for _, result := range p.resultOf(code) {
		for i := result.first; i < result.end; i++ {
			p.commands[i].hasToFail = true
		}
	}
}

func (p *parser) call(call *syntax.CallExpr, at place, set *options) {
	if len(call.Args) == 0 { // Else they are only for that command.
		p.assign(call.Assigns)
	}
	words := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		words = append(words, p.word(word))
	}
	p.run(p.filledIn(words, call.Args), at, set)
}

// run reads a program and its arguments.
func (p *parser) run(words []string, at place, set *options) {
	words = unwrap(words)
	if len(words) == 0 {
		return
	}
	program := programName(words[0])
	switch {
	case program == "set":
		set.apply(words[1:])
	case slices.Contains(sets, program):
		p.forget(words[1:]...)
	case program == "eval" || program == "source" || program == ".":
		p.forget(slices.Collect(maps.Keys(p.variables))...)
	}
	if script, inner, ok := shellScript(program, words[1:]); ok && p.depth < maxDepth {
		p.depth++
		p.nested(script, inner, at)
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
		hasToFail:   at.hasToFail,
		background:  at.background,
		after:       at.after,
		repeats:     at.repeats,
		pipeline:    at.pipeline,
		writesTo:    at.writesTo,
		hidesErrors: at.hidesErrors,
		readsFrom:   at.readsFrom,
		inline:      inlineScript(program, args, at.input),
	})
	if at.input != "" && slices.Contains(shells, program) && subcommandOf(program, args) == "" {
		p.inside(func(p *parser) { p.script(at.input, place{}, options{}) })
	}
	p.started(program, args)
}

// nested reads the script of `bash -c`, whose commands stand where the shell stood.
func (p *parser) nested(script string, set options, at place) {
	// The other shell does not have the variables of this one, unless they are exported. An exit code can
	// be in its script, because this one fills it in.
	variables, first := p.variables, len(p.commands)
	p.variables = maps.Clone(variables)
	p.forget(slices.Collect(maps.Keys(variables))...)
	defer func() { p.variables = variables }()
	p.script(script, place{decides: at.decides, after: at.after, repeats: at.repeats}, set)
	for i := first; i < len(p.commands); i++ {
		command := &p.commands[i]
		command.background = command.background || at.background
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

// Reading returns the commands whose whole pipeline changes nothing.
func (l *Line) Reading() []Command {
	changes := map[int]bool{}
	for i := range l.Commands {
		if c := &l.Commands[i]; !c.prepares() && !c.readsOnly() {
			changes[c.pipeline] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(l.Commands), func(c Command) bool { return changes[c.pipeline] })
}

// Changes is true when a command of the line writes this file, or names it and does more than
// read.
func (l *Line) Changes(file string) bool {
	return slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.writesTo == file || !c.prepares() && !c.readsOnly() && slices.Contains(c.Args, file)
	})
}

// WritesWith is true when the output of this program goes to a file.
func (l *Line) WritesWith(program string) bool {
	return slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.Program == program && c.writesTo != "" && c.writesTo != "/dev/null"
	})
}

// ReadsOnly is true when no command of the line changes anything.
func (l *Line) ReadsOnly() bool {
	return !slices.ContainsFunc(l.Commands, func(c Command) bool {
		return !c.prepares() && !c.readsOnly()
	})
}
