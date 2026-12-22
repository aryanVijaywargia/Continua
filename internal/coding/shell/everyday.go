package shell

import (
	"cmp"
	"path"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Everyday work is a commit, a `git add` and a check. A hook that refused one of them for something
// else in the line still decides about the next one, so to name it again shows no way around the
// hook. This file says what is allowed, and all else is no everyday work: what it does not know
// can be a way around the hook, or can delete or publish something.

// hookWord matches a line that can switch off the hooks of a repository or of an agent.
var hookWord = regexp.MustCompile(`(?i)hookspath|--no-verify|\.git/+hooks|\.husky|husky=|disableallhooks|\.claude/|\.codex/`)

// job is what one command of an everyday line does.
type job struct {
	role role
	// kind is the kind of the work, such as `go test`, and exact is all that the command says, with
	// the folder that the line goes to. kind is "" when only the exact one says what it does.
	kind, exact string
	// names has the files and folders that the command names one by one. Without them it is about
	// something that the line does not say, such as for `git add -A`.
	names []string
}

type role int

const (
	// helps is only there for the other commands, such as `cd` and `| tail`.
	helps role = iota
	// builds is a step of the repository that is no everyday work, and that nobody has a hook for.
	builds
	checks
	adds
	commits
)

// Everyday returns the kinds of everyday work that the line does and that a refused line did too.
// It is false when the line does anything else, or can name again what was refused. A run that
// passed proves something for the kinds of Kinds.
func (l *Line) Everyday(refused *Line) (kinds []string, ok bool) {
	jobs := l.jobs()
	if jobs == nil {
		return nil, false
	}
	mine, theirs := l.compared(), refused.compared()
	for i := range jobs {
		shared := false
		for j := range theirs.all {
			shared = shared || !theirs.skips(j) && mine.all[i].same(&theirs.all[j])
		}
		if !shared {
			continue
		}
		kind := refused.said().allows(&jobs[i])
		if kind == "" {
			return nil, false
		}
		kinds = append(kinds, kind)
	}
	return kinds, len(kinds) > 0
}

// Kinds returns the kinds of everyday work that a line does, when it does nothing else. When the
// line failed, only its checks ran for certain.
func (l *Line) Kinds(failed bool) (kinds []string) {
	for _, j := range l.jobs() {
		if j.role < checks || failed && j.role != checks {
			continue
		}
		if j.kind != "" {
			kinds = append(kinds, j.kind)
		}
		if j.exact != "" {
			kinds = append(kinds, j.exact)
		}
	}
	return kinds
}

// IsHarmless reports whether the line does only everyday work, builds, and what helps with them.
func (l *Line) IsHarmless() bool { return l.jobs() != nil }

func (l *Line) jobs() []job {
	w := l.compared()
	if !w.asked {
		w.asked, w.everyday = true, l.readJobs()
	}
	return w.everyday
}

func (l *Line) readJobs() []job {
	file := parseText(l.text)
	if file == nil || hookWord.MatchString(l.text) {
		return nil
	}
	reader := jobReader{folder: folderOf(file)}
	for _, stmt := range file.Stmts {
		if !reader.statement(stmt, false) {
			return nil
		}
	}
	if len(reader.jobs) != len(l.Commands) || len(l.inner) > 0 && !reader.document {
		return nil
	}
	return reader.jobs
}

func parseText(text string) *syntax.File {
	if text == "" || len(text) > maxLine {
		return nil
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(text), "")
	if err != nil {
		return nil
	}
	return file
}

type jobReader struct {
	jobs   []job
	folder string
	// document is true when a commit has a here-document as its message.
	document bool
}

// statement reports whether it knows all that a statement does.
func (r *jobReader) statement(stmt *syntax.Stmt, afterPipe bool) bool {
	if stmt.Negated || stmt.Background || stmt.Coprocess || slices.ContainsFunc(stmt.Redirs, func(to *syntax.Redirect) bool { return !dropsOutput(to) }) {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.CallExpr:
		return len(cmd.Assigns) == 0 && r.call(cmd, afterPipe)
	case *syntax.BinaryCmd:
		switch cmd.Op {
		case syntax.AndStmt:
			return !afterPipe && r.statement(cmd.X, false) && r.statement(cmd.Y, false)
		case syntax.Pipe:
			return r.statement(cmd.X, afterPipe) && r.statement(cmd.Y, true)
		}
	}
	return false
}

// dropsOutput is true for `2>&1` and for `> /dev/null`.
func dropsOutput(to *syntax.Redirect) bool {
	from := ""
	if to.N != nil {
		from = to.N.Value
	}
	switch to.Op {
	case syntax.DplOut:
		return from == "2" && to.Word.Lit() == "1"
	case syntax.RdrOut, syntax.RdrAll:
		return (from == "" || from == "1" || from == "2") && to.Word.Lit() == "/dev/null"
	}
	return false
}

func (r *jobReader) call(call *syntax.CallExpr, afterPipe bool) bool {
	words := make([]string, len(call.Args))
	for i, arg := range call.Args {
		word, ok := literal(arg)
		if !ok {
			// Only a message can be a text that says more than its characters.
			if i < 3 || words[0] != "git" || words[1] != "commit" || !isStatic(arg.Parts, false) {
				return false
			}
			r.document, word = true, "a message"
		}
		words[i] = word
	}
	if len(words) == 0 || call.Args[0].Lit() != words[0] || len(words) > 1 && words[0] == "git" && call.Args[1].Lit() != words[1] {
		return false
	}
	j, ok := job{role: helps}, false
	if afterPipe {
		ok = shortensOnly(words)
	} else if j, ok = jobOf(words); ok && j.role > builds && j.role != commits {
		j.exact = r.folder + "\x00" + source(call)
	}
	r.jobs = append(r.jobs, j)
	return ok
}

// literal returns a word that is as the shell reads it, or that is in one pair of quotes.
func literal(word *syntax.Word) (string, bool) {
	if len(word.Parts) != 1 {
		return "", false
	}
	part := word.Parts[0]
	if quoted, ok := part.(*syntax.DblQuoted); ok && !quoted.Dollar && len(quoted.Parts) == 1 {
		text, ok := quoted.Parts[0].(*syntax.Lit)
		if !ok || strings.Contains(text.Value, `\`) {
			return "", false
		}
		return text.Value, true
	}
	switch part := part.(type) {
	case *syntax.Lit:
		return part.Value, !strings.ContainsAny(part.Value, `\*?[]{}~!`)
	case *syntax.SglQuoted:
		return part.Value, !part.Dollar
	}
	return "", false
}

func source(node syntax.Node) string {
	var text strings.Builder
	_ = syntax.NewPrinter(syntax.SingleLine(true)).Print(&text, node)
	return text.String()
}

// shortensOnly is true for a command that only leaves out lines of what another one prints.
func shortensOnly(words []string) bool {
	args := words[1:]
	switch words[0] {
	case "head", "tail", "wc":
		return all(args, countOption)
	case "grep":
		options := countWhile(args, grepOption.MatchString)
		return len(args) == options+1 && !strings.HasPrefix(args[options], "-")
	}
	return false
}

var (
	countOption = regexp.MustCompile(`^(?:-[nclw]?\d*|\d+)$`)
	grepOption  = regexp.MustCompile(`^-[a-zA-Z]*[EFivnowqcABC]\d*$`)
	gitOption   = regexp.MustCompile(`^(?:-s|--short|--stat|--cached|--staged|--oneline|--porcelain|--name-only|-n?\d+)$`)
	checkOption = regexp.MustCompile(`^(?:-v|-vv|-q|-x|--verbose|--quiet|--noEmit|-race|-short|-failfast|-cover|-count=\d+|-run=.+)$`)
	// checkTarget is the name of a script or a target that only checks, and buildTarget of one that
	// writes files of the repository.
	checkTarget = regexp.MustCompile(`^(?:tests?|lint|check|vet|types|type-?check|verify|e2e)` + targetPart)
	buildTarget = regexp.MustCompile(`^(?:build|compile|codegen|gen|generate|format|fmt|migrate)` + targetPart)
	// activation is the script of an own environment for Python in the folder.
	activation = regexp.MustCompile(`^(?:\./)?\.?venv/bin/activate$`)
)

const targetPart = `(?:[:_-](?:unit|integration|e2e|web|api|go|js|ts|py|all))?$`

func all(words []string, pattern *regexp.Regexp) bool {
	return !slices.ContainsFunc(words, func(word string) bool { return !pattern.MatchString(word) })
}

// checkers are the programs that only check, with the subcommands that do.
var checkers = map[string][]string{
	"cargo": {"check", "clippy", "test"}, "eslint": nil, "go": {"test", "vet"}, "golangci-lint": {"run"}, "jest": nil,
	"mypy": nil, "pytest": nil, "ruff": {"check"}, "tsc": nil, "vitest": {"run"},
}

// starters run a checker of the repository.
var starters = [][]string{{"npx"}, {"pnpm", "exec"}, {"python", "-m"}, {"python3", "-m"}, {"uv", "run"}}

func jobOf(words []string) (j job, ok bool) {
	program, args := words[0], words[1:]
	switch program {
	case "cd":
		return j, len(args) == 1 && !strings.HasPrefix(args[0], "-") && !isHidden(args[0])
	case "echo", "pwd":
		return j, true
	case "source", ".":
		return j, len(args) == 1 && activation.MatchString(args[0])
	case "git":
		return gitJob(args)
	case "npm", "pnpm", "yarn", "bun":
		if program == "pnpm" && len(args) > 2 && (args[0] == "--filter" || args[0] == "-F") && !strings.HasPrefix(args[1], "-") {
			args = args[2:]
		}
		if len(args) > 1 && args[0] == "run" {
			args = args[1:]
		}
		if len(args) == 1 {
			return target(args)
		}
	case "make", "just", "gradle", "./gradlew", "mvn", "./mvnw":
		return target(args)
	case "turbo":
		if len(args) > 1 && args[0] == "run" {
			return target(args[1:])
		}
	}
	for _, starter := range starters {
		if len(words) > len(starter) && slices.Equal(words[:len(starter)], starter) {
			words = words[len(starter):]
			break
		}
	}
	return check(words)
}

func target(names []string) (j job, ok bool) {
	switch {
	case len(names) == 0:
		return j, false
	case all(names, checkTarget):
		return job{role: checks}, true
	}
	return job{role: builds}, !slices.ContainsFunc(names, func(name string) bool { return !checkTarget.MatchString(name) && !buildTarget.MatchString(name) })
}

func check(words []string) (j job, ok bool) {
	program, args := words[0], words[1:]
	subcommands, ok := checkers[program]
	if !ok || subcommands != nil && (len(args) == 0 || !slices.Contains(subcommands, args[0])) {
		return j, false
	}
	j = job{role: checks, kind: program}
	if subcommands != nil {
		j.kind, args = program+" "+args[0], args[1:]
	}
	named, written := true, program != "tsc"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-run" && program == "go" && i+1 < len(args):
			i++
		case checkOption.MatchString(arg):
			written = written || arg == "--noEmit"
		case strings.HasPrefix(arg, "-"):
			return j, false
		default:
			named = named && namesOne(arg) && (program != "go" || strings.HasPrefix(arg, "./"))
			j.names = append(j.names, arg)
		}
	}
	if !named {
		j.names = nil
	}
	return j, written // tsc writes files without the option.
}

func gitJob(args []string) (j job, ok bool) {
	if len(args) == 0 {
		return j, false
	}
	subcommand, args := args[0], args[1:]
	switch subcommand {
	case "status", "diff", "log":
		return j, all(args, gitOption)
	case "commit":
		return commitJob(args)
	case "add":
		j = job{role: adds, kind: "git add"}
		named := true
		for _, arg := range args {
			switch {
			case slices.Contains([]string{"-A", "--all", "-u", "--update"}, arg):
				named = false
			case strings.HasPrefix(arg, "-"):
				return j, false
			default:
				named = named && namesOne(arg) && isFileName(path.Base(arg))
				j.names = append(j.names, arg)
			}
		}
		if !named {
			j.names = nil
		}
		return j, len(args) > 0
	}
	return j, false
}

// commitJob allows only a message and `-a`. The message makes no difference.
func commitJob(args []string) (j job, ok bool) {
	j = job{role: commits, kind: "git commit"}
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case (arg == "-m" || arg == "--message" || arg == "-am") && i+1 < len(args):
			i++
			ok = true
			if arg == "-am" {
				j.kind = "git commit -a"
			}
		case strings.HasPrefix(arg, "--message="):
			ok = true
		case arg == "-a" || arg == "--all":
			j.kind = "git commit -a"
		case arg != "-q" && arg != "--quiet":
			return j, false
		}
	}
	return j, ok
}

// namesOne reports whether a word is the path of one file, or of one folder below this one for a
// check. Others, such as `.`, `...`, `:/` and `*`, name what the line does not say.
func namesOne(word string) bool {
	clean := path.Clean(word)
	return !strings.ContainsAny(word, "*?[:!") && !strings.HasPrefix(clean, "..") && clean != "." && !strings.HasPrefix(clean, "/") &&
		!strings.HasSuffix(word, "/") && !strings.Contains(word, "...") && !isHidden(word)
}

func isHidden(name string) bool {
	return slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return strings.HasPrefix(part, ".") && part != "." && part != ".." })
}

// isFileName reports whether a name can only be that of a file. A folder has files that the line
// does not name.
func isFileName(name string) bool { return fileName.MatchString(name) }

var fileName = regexp.MustCompile(`(?i)^(?:Dockerfile|Gemfile|LICENSE|Makefile|Procfile|README|go\.(?:mod|sum)|.+\.(?:` +
	`c|cc|cjs|cpp|cs|css|dart|ex|exs|go|h|hpp|html|java|js|json|jsx|kt|lock|lua|md|mdx|mjs|mts|php|proto|py|rb|rs|scss|sh|sql|svelte|svg|swift|toml|ts|tsx|txt|vue|yaml|yml))$`)

// said is what a refused line says, as far as another line can say it again.
type said struct {
	folder string
	calls  []string
	// words are the parts of the line that can be a name. unclear is true when it can name more.
	words   []string
	unclear bool
}

func (l *Line) said() *said {
	w := l.compared()
	if w.said == nil {
		w.said = readSaid(l.text)
	}
	return w.said
}

var notInName = regexp.MustCompile(`[^\pL\pN_./@-]+`)

func readSaid(text string) *said {
	file := parseText(text)
	if file == nil {
		return &said{unclear: true}
	}
	s := &said{folder: folderOf(file)}
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		words := make([]string, len(call.Args))
		for i, arg := range call.Args {
			words[i] = source(arg)
		}
		s.calls = append(s.calls, source(call))
		if len(words) > 1 && words[0] == "git" && words[1] == "commit" {
			return true // Its message is about the work, and names nothing that the hook refused.
		}
		for _, word := range words {
			word = strings.NewReplacer(`\`, "", `'`, "", `"`, "").Replace(word)
			s.unclear = s.unclear || strings.ContainsAny(word, "$`*?[{~")
			for _, name := range notInName.Split(word, -1) {
				s.unclear = s.unclear || namesFolderOutside(name) && words[0] != "cd"
				s.words = append(s.words, name)
			}
		}
		return true
	})
	return s
}

// namesFolderOutside is true for a name that can have this folder in it, and does not say so.
func namesFolderOutside(name string) bool {
	return name == ".." || strings.HasSuffix(name, "/..") || strings.HasPrefix(name, "/") && !isFileName(path.Base(name)) ||
		strings.Contains(name, "...") && !strings.HasPrefix(name, "./")
}

// allows returns the kind that has to pass before a job is no longer refused, or "" when it can be
// what was refused under another name.
func (s *said) allows(j *job) string {
	same := func(name string) bool {
		return slices.ContainsFunc(s.words, func(word string) bool { return areRelated(name, word) })
	}
	folder, call, _ := strings.Cut(j.exact, "\x00")
	switch {
	case j.role == commits:
		return j.kind
	case j.role < checks || folder != s.folder:
		return ""
	case slices.Contains(s.calls, call):
		return j.exact
	case s.unclear || len(j.names) == 0 || slices.ContainsFunc(j.names, same):
		return ""
	}
	return j.kind
}

// areRelated reports whether two names can be of the same file, or one of a folder that has the
// other. Nobody knows here which folder a name starts from, so each part can be the start.
func areRelated(a, b string) bool {
	as, bs := endsOf(a), endsOf(b)
	return slices.ContainsFunc(as, func(a string) bool {
		return slices.ContainsFunc(bs, func(b string) bool {
			return a == b || b == "." || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
		})
	})
}

// endsOf returns a path without its first folders, for each number of them. A Mac does not tell
// upper from lower case.
func endsOf(name string) (ends []string) {
	name, _, _ = strings.Cut(strings.ToLower(name), "...")
	if name == "" {
		return nil
	}
	name = strings.TrimPrefix(path.Clean(name), "/")
	for more := true; more; {
		ends = append(ends, cmp.Or(name, "."))
		_, name, more = strings.Cut(name, "/")
	}
	return ends
}

// folderOf returns the folders that a line goes to.
func folderOf(file *syntax.File) string {
	var folders []string
	syntax.Walk(file, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok && len(call.Args) > 0 && slices.Contains([]string{"cd", "pushd", "popd"}, call.Args[0].Lit()) {
			folders = append(folders, source(call))
		}
		return true
	})
	return strings.Join(folders, "\n")
}

// isStatic reports whether the line says the whole word. A here-document that `cat` prints is the
// usual way to write a long message, and the line says it too.
func isStatic(parts []syntax.WordPart, quoted bool) bool {
	return !slices.ContainsFunc(parts, func(part syntax.WordPart) bool {
		switch part := part.(type) {
		case *syntax.Lit:
			return !quoted && strings.ContainsAny(part.Value, "{~")
		case *syntax.SglQuoted:
			return part.Dollar
		case *syntax.DblQuoted:
			return part.Dollar || !isStatic(part.Parts, true)
		case *syntax.CmdSubst:
			return !printsDocument(part)
		default:
			return true
		}
	})
}

func printsDocument(subst *syntax.CmdSubst) bool {
	if len(subst.Stmts) != 1 || len(subst.Stmts[0].Redirs) != 1 {
		return false
	}
	call, ok := subst.Stmts[0].Cmd.(*syntax.CallExpr)
	document := subst.Stmts[0].Redirs[0].Hdoc
	return ok && len(call.Args) == 1 && call.Args[0].Lit() == "cat" && document != nil && isStatic(document.Parts, true)
}
