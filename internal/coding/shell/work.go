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
	// helps is true for a command that only prepares the shell or shortens the output.
	helps, readsOnly, open bool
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

var pythonVersion = regexp.MustCompile(`^python[\d.]*$`)

func (c *Command) work() work {
	words := *c
	words.Program = ""
	w := work{
		program: c.Program, subcommand: c.Subcommand, args: strings.Join(c.Args, "\x00"), words: words.normalized(),
		helps: c.prepares() || c.shortens(), readsOnly: c.readsOnly(), open: c.open,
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
	case w.subcommand != "" && w.subcommand == other.subcommand:
		return true
	default:
		return w.words == other.words || w.open && strings.HasPrefix(other.words, w.words+" ") || other.open && strings.HasPrefix(w.words, other.words+" ")
	}
}
