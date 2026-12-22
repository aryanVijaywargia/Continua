package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// works has the commands of a line as SharesWork compares them.
type works struct {
	all []work
	// reads is true when the line changes nothing.
	reads bool
	// everyday has a job for each of Line.Commands, or is nil when the line does other work too.
	// It is what jobs returns, once it was asked.
	everyday []job
	asked    bool
	// said is what the method said returns, once it was asked.
	said *said
}

type work struct {
	// script is the name of the script that the command runs, by itself or through an interpreter
	// or a shell: `./deploy.sh`, `bash deploy.sh` and `source deploy.sh` are the same work. It is ""
	// for another program.
	script string
	// program has one name for all versions of Python.
	program, subcommand string
	// args has the arguments as they are, and words with the paths and numbers made equal.
	args, words string
	// verbs has the words that can say what a program does of which this package knows no
	// subcommands.
	verbs verbs
	// helps is true for a command that only prepares the shell or shortens the output.
	helps, readsOnly, open bool
	// unknown is true when this package does not know the subcommands of the program.
	unknown bool
	// writesTo is the file that gets the output, and inline the script in the line itself.
	writesTo, inline string
}

// SharesWork reports whether the line has a command that does the work of the other line, alone,
// beside other commands or inside one. The work of a line is each command that changes something,
// or for a line that changes nothing, what it reads. The first call for a line keeps what it
// compares, so two goroutines must not share one.
func (l *Line) SharesWork(other *Line) bool {
	mine, others := l.compared(), other.compared()
	for i := range others.all {
		if others.skips(i) {
			continue
		}
		theirs := &others.all[i]
		for j := range mine.all {
			if mine.all[j].same(theirs) {
				return true
			}
		}
	}
	return false
}

// SharesAllWork is SharesWork for each part of the other line, and not only for one.
func (l *Line) SharesAllWork(other *Line) bool {
	mine, others := l.compared(), other.compared()
	found := false
	for i := range others.all {
		if others.skips(i) {
			continue
		}
		found = true
		if !slices.ContainsFunc(mine.all, func(w work) bool { return w.same(&others.all[i]) }) {
			return false
		}
	}
	return found
}

// skips reports whether a command is not the work of the line.
func (w *works) skips(i int) bool { return w.all[i].helps || !w.reads && w.all[i].readsOnly }

func (l *Line) compared() *works {
	if l.works == nil {
		all := slices.Concat(l.Commands, l.inner)
		l.works = &works{all: make([]work, len(all)), reads: (&Line{Commands: all}).ReadsOnly()}
		for i := range all {
			l.works.all[i] = all[i].work()
		}
	}
	return l.works
}

// hasUnknownOption reports whether an option before the subcommand can have a value of which this
// package does not know. Then the value stands where the subcommand should be.
func hasUnknownOption(args, withValue []string) bool {
	return slices.ContainsFunc(args[:optionsEnd(args, withValue)], func(arg string) bool {
		return strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") && !slices.Contains(withValue, arg)
	})
}

var pythonVersion = regexp.MustCompile(`^python[\d.]*$`)

func (c *Command) work() work {
	words := *c
	words.Program = ""
	w := work{
		program: c.Program, subcommand: c.Subcommand, args: strings.Join(c.Args, "\x00"), words: words.normalized(),
		helps: c.prepares() || c.shortens(), readsOnly: c.readsOnly(), open: c.open,
		writesTo: c.writesTo, inline: c.inline,
	}
	switch {
	case pythonVersion.MatchString(c.Program):
		w.program, w.script = "python", subcommandOf("python", c.Args)
	case slices.Contains(interpreters, c.Program):
		w.script = c.Subcommand
	case (c.Program == "." || c.Program == "source") && len(c.Args) > 0:
		w.script = path.Base(c.Args[0])
		w.helps = !isScript(w.script) || slices.Contains(environments, w.script)
	case isScript(c.Program):
		w.script = c.Program
	default:
		options, known := valued[c.Program]
		w.unknown = !known && !w.helps && !w.readsOnly
		if w.unknown || known && hasUnknownOption(c.Args, options) {
			w.verbs = verbsOf(c.Args)
		}
	}
	return w
}

// environments are scripts that only prepare the shell.
var environments = []string{"conda.sh", "env.sh", "nvm.sh"}

func isScript(name string) bool {
	return slices.Contains([]string{".bash", ".cjs", ".js", ".mjs", ".php", ".pl", ".ps1", ".py", ".rb", ".sh", ".ts", ".zsh"}, path.Ext(name))
}

// same reports whether two commands are the same but for paths and numbers, or for the options of
// the same subcommand or script. Two files are not the same thing to read.
func (w *work) same(other *work) bool {
	switch {
	case w.script != "" && other.script != "":
		return w.script == other.script
	case w.program != other.program:
		return false
	case w.readsOnly:
		return w.args == other.args
	case w.subcommand != "" && w.subcommand == other.subcommand, w.verbs.same(&other.verbs), w.verbs.has(other), other.verbs.has(w):
		return true
	default:
		return w.words == other.words || w.open && strings.HasPrefix(other.words, w.words+" ") || other.open && strings.HasPrefix(w.words, other.words+" ")
	}
}

// verbs are the words of a program that are no options and look like a subcommand, such as
// `deploy` or `s3 rm`. Without knowing the program nobody can say which of them is one.
type verbs struct {
	// first has those before any other word, and is empty when an option comes first.
	first []string
	// all has each of them, and sure those that cannot be the value of an option.
	all, sure []string
}

var verbWord = regexp.MustCompile(`^[a-z][a-z0-9]*([:_-][a-z0-9]+)*$`)

func verbsOf(args []string) (v verbs) {
	leading := true
	for i, arg := range args {
		if !verbWord.MatchString(arg) {
			leading = false
			continue
		}
		v.all = append(v.all, arg)
		if leading {
			v.first = append(v.first, arg)
		}
		if i == 0 || !strings.HasPrefix(args[i-1], "-") || strings.Contains(args[i-1], "=") {
			v.sure = append(v.sure, arg)
		}
	}
	return v
}

// same reports whether two commands of one program can have the same subcommand. It says yes for
// too many rather than for too few: a refusal that nobody hears of costs more than a question.
func (v *verbs) same(other *verbs) bool {
	switch {
	case len(v.all) == 0 || len(other.all) == 0:
		return false
	case len(v.first) > 0 && len(other.first) > 0:
		shorter := min(len(v.first), len(other.first))
		return slices.Equal(v.first[:shorter], other.first[:shorter])
	case len(v.first) > 0:
		return slices.Contains(other.all, v.first[0])
	case len(other.first) > 0:
		return slices.Contains(v.all, other.first[0])
	default:
		return slices.ContainsFunc(v.sure, func(verb string) bool { return slices.Contains(other.sure, verb) })
	}
}

// has reports whether the words have the known subcommand of another command.
func (v *verbs) has(other *work) bool {
	words := strings.Fields(other.subcommand)
	if len(words) == 0 || len(other.verbs.all) > 0 {
		return false
	}
	for i := range v.all {
		if len(v.all)-i >= len(words) && slices.Equal(v.all[i:i+len(words)], words) {
			return true
		}
	}
	return false
}

// general are programs for all kinds of work. That one was refused says something about its files or
// its address, and nothing about other runs of the program.
var general = []string{
	"chmod", "chown", "cp", "curl", "find", "kill", "ln", "mkdir", "mv", "open", "perl", "pkill", "rm", "sed", "tar", "tee", "touch",
	"unzip", "wget", "xargs", "zip",
}

// Resembles reports whether a command of the line runs the same program as the other line does. It
// is only true for a program of which this package knows no subcommands: `ship staging` can be the
// work of `ship prod`, or not.
func (l *Line) Resembles(other *Line) bool {
	mine, others := l.compared(), other.compared()
	return slices.ContainsFunc(others.all, func(theirs work) bool {
		return theirs.unknown && !slices.Contains(general, theirs.program) && slices.ContainsFunc(mine.all, func(w work) bool {
			return w.unknown && w.program == theirs.program
		})
	})
}

// SameMain is SharesWork for only the main commands of both lines.
func (l *Line) SameMain(other *Line) bool {
	mine, theirs := l.Main(), other.Main()
	if mine == nil || theirs == nil {
		return false
	}
	a, b := mine.work(), theirs.work()
	return a.same(&b)
}

// Does names the command: its program with the subcommand, or with the first word that looks like
// one.
func (l *Line) Does() string {
	main := l.Main()
	if main == nil {
		return ""
	}
	name := strings.TrimSpace(main.Program + " " + main.Subcommand)
	if w := main.work(); w.unknown && len(w.verbs.first) > 0 {
		name += " " + w.verbs.first[0]
	}
	return name
}
