package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Everyday work is a commit, a `git add` and a check, called by its own name and with words that
// the line says. A hook that refused one of them for something else in the line still decides
// about the next one, so to name it again shows no way around the hook. Everything else is no
// everyday work, above all what can delete or publish something.

// hookWord matches a line that can switch off the hooks of a repository or of an agent.
var hookWord = regexp.MustCompile(`(?i)hookspath|--no-verify|\.git/hooks|\.husky|husky=|disableallhooks|\.claude/(?:hooks|settings)|\.codex/|(?:pre-commit|lefthook|husky) uninstall`)

// NamesHooks reports whether a line names the hooks of a repository or of an agent.
func NamesHooks(line string) bool { return hookWord.MatchString(line) }

// Everyday returns the kinds of everyday work that the line does and that a refused line did too.
// It is false when the line does any other work that is not only to read. A run that passed proves
// something for the kinds of Kinds.
func (l *Line) Everyday(refused *Line) (kinds []string, ok bool) {
	if !l.isEveryday() {
		return nil, false
	}
	mine, theirs := l.compared(), refused.compared()
	for i := range l.Commands {
		for j := range theirs.all {
			if theirs.skips(j) || !mine.all[i].same(&theirs.all[j]) {
				continue
			}
			kind := mine.everyday[i]
			if kind[0] == "" {
				return nil, false
			}
			if l.Commands[i].touches(refused.command(j)) {
				kind[0] = kind[1] // What was refused can be what the arguments say.
			}
			kinds = append(kinds, kind[0])
		}
	}
	return kinds, len(kinds) > 0
}

// command returns one of those that compared has.
func (l *Line) command(i int) *Command {
	if i < len(l.Commands) {
		return &l.Commands[i]
	}
	return &l.inner[i-len(l.Commands)]
}

// Kinds returns the kinds of everyday work that a line does, when it does nothing else. When the
// line failed, only its checks ran for certain.
func (l *Line) Kinds(failed bool) (kinds []string) {
	if !l.isEveryday() {
		return nil
	}
	for i, kind := range l.compared().everyday {
		if kind[0] != "" && (!failed || l.Commands[i].Program != "git") {
			kinds = append(kinds, kind[0], kind[1])
		}
	}
	return kinds
}

// isEveryday reports whether the line does everyday work, and else only reads. What else it did could
// be a way around a hook.
func (l *Line) isEveryday() bool {
	reads := func(c *Command) bool { return c.prepares() || c.readsOnly() }
	if l.unclear || slices.ContainsFunc(l.inner, func(c Command) bool { return !reads(&c) }) {
		return false
	}
	w := l.compared()
	if w.everyday == nil {
		w.everyday = make([][2]string, len(l.Commands))
		for i := range l.Commands {
			w.everyday[i][0], w.everyday[i][1] = l.Commands[i].everyday()
		}
	}
	for i := range l.Commands {
		if w.everyday[i][0] == "" && !reads(&l.Commands[i]) {
			return false
		}
	}
	return true
}

// everyday names the kind of everyday work that a command is, or "", and the same with all that can
// make a difference to a hook. The two are the same when the words can say more than the kind.
func (c *Command) everyday() (kind, exact string) {
	if !c.plain || c.writesTo != "" && c.writesTo != "/dev/null" {
		return "", ""
	}
	exact = strings.Join(append([]string{c.Program}, c.Args...), "\x00")
	kind = strings.TrimSpace(c.Program + " " + c.Subcommand)
	if kind == "git commit" {
		return c.commit()
	}
	words := c.words()
	hasOption := slices.ContainsFunc(c.Args, func(arg string) bool { return strings.HasPrefix(arg, "-") && !slices.Contains(quietOptions, arg) })
	switch {
	case kind == "git add":
		if slices.ContainsFunc(c.Args, func(arg string) bool { return strings.HasPrefix(arg, "-") && !slices.Contains(addsAll, arg) }) {
			return "", ""
		}
	case slices.Contains(targetRunners, c.Program):
		if len(words) == 0 || slices.ContainsFunc(words, func(word string) bool { return !checkTarget.MatchString(word) }) {
			return "", ""
		}
		return exact, exact
	case c.script() != "":
		if !checkTarget.MatchString(c.script()) {
			return "", ""
		}
		return exact, exact
	case directTool(c) == nil || c.Program == "xcodebuild" || c.Subcommand == "install":
		return "", ""
	}
	named := func(word string) bool { return namesOne(word) && (kind != "git add" || isFileName(path.Base(word))) }
	if hasOption || len(words) == 0 || slices.ContainsFunc(words, func(word string) bool { return !named(word) }) {
		return exact, exact
	}
	return kind, exact
}

var (
	// quietOptions change only what a check prints.
	quietOptions = []string{"-v", "-q", "--verbose", "--quiet"}
	addsAll      = []string{"-A", "--all", "-u", "--update"}
	// targetRunners take several targets, and each one can do anything.
	targetRunners = []string{"gradle", "gradlew", "just", "make", "mvn", "mvnw", "turbo"}
	// checkTarget is the name of a script or a target that only checks.
	checkTarget = regexp.MustCompile(`^(?:tests?|lint|check|vet|types|type-?check|verify|e2e)(?:[:_-](?:unit|integration|e2e|web|go|js|py|api|all))?$`)
)

// words returns the arguments without options and without the subcommand.
func (c *Command) words() (words []string) {
	args := c.Args
	if c.Subcommand != "" && len(args) > 0 && !slices.Contains(targetRunners, c.Program) {
		args = args[1:]
	}
	for _, arg := range args {
		if arg != "" && !strings.HasPrefix(arg, "-") && (arg != "run" || c.Program != "turbo") {
			words = append(words, arg)
		}
	}
	return words
}

// namesOne reports whether a word is the path of one file, or of one folder below this one for a
// check. Others, such as `.`, `...`, `:/` and `*`, name what the line does not say.
func namesOne(word string) bool {
	clean := path.Clean(word)
	return !strings.ContainsAny(word, "*?[:!") && !strings.HasPrefix(clean, "..") && clean != "." && clean != "/" &&
		!strings.HasSuffix(word, "/") && !strings.Contains(word, "...")
}

// isFileName reports whether a name can only be that of a file. A folder has files that the line
// does not name.
func isFileName(name string) bool {
	return path.Ext(name) != "" || slices.Contains([]string{"Dockerfile", "Gemfile", "LICENSE", "Makefile", "Procfile", "README"}, name)
}

// touches reports whether the words of a command say something about those of a refused one: the
// same word, or a path with the other one in it.
func (c *Command) touches(refused *Command) bool {
	below := func(a, b string) bool {
		return a == b || b == "." || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/")
	}
	mine, theirs := c.words(), refused.words()
	return slices.ContainsFunc(mine, func(a string) bool {
		return slices.ContainsFunc(theirs, func(b string) bool {
			a, b := placeOf(a), placeOf(b)
			return below(a, b) || below(b, a)
		})
	})
}

// placeOf returns the path of a word, up to the first part that stands for many names.
func placeOf(word string) string {
	if i := strings.IndexAny(strings.ReplaceAll(word, "...", "***"), "*?["); i >= 0 {
		word = word[:strings.LastIndex(word[:i], "/")+1]
	}
	return path.Clean(word)
}

// commit allows only a message and `-a`. The message makes no difference.
func (c *Command) commit() (kind, exact string) {
	kind = "git commit"
	hasMessage := false
	for i := 1; i < len(c.Args); i++ {
		switch arg := c.Args[i]; {
		case arg == "-m" || arg == "--message" || arg == "-am":
			i++
			if i >= len(c.Args) {
				return "", ""
			}
			hasMessage = true
			if arg == "-am" {
				kind = "git commit -a"
			}
		case strings.HasPrefix(arg, "--message="):
			hasMessage = true
		case arg == "-a" || arg == "--all":
			kind = "git commit -a"
		case arg != "-q" && arg != "--quiet":
			return "", ""
		}
	}
	if !hasMessage {
		return "", ""
	}
	return kind, kind
}

// isBare reports whether a word is as the shell reads it, with no quote or backslash in it.
func isBare(word *syntax.Word) bool {
	lit := word.Lit()
	return lit != "" && !strings.Contains(lit, "\\")
}

// setsUp reports whether something in the script can change what a later command does: a variable,
// a function, or a script or a text that the shell runs itself.
func setsUp(file *syntax.File) (does bool) {
	syntax.Walk(file, func(node syntax.Node) bool {
		switch node.(type) {
		case *syntax.Assign, *syntax.DeclClause, *syntax.FuncDecl:
			does = true
		}
		return !does
	})
	return does
}

// setters are the commands of the shell that do the same.
var setters = []string{".", "alias", "enable", "eval", "exec", "hash", "source", "trap"}

// activates reports whether the command only prepares the shell, as `source .venv/bin/activate` does.
func activates(words []string) bool {
	return (words[0] == "source" || words[0] == ".") && len(words) == 2 && path.Base(words[1]) == "activate"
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
