package shell

import (
	"path"
	"slices"
	"strings"
)

// Covers reports whether the line does all that the other line did, maybe with more options or beside
// other commands. That is less than SharesWork: `./dev post north` does not cover `./dev post --all`,
// and `./dev post --all --quiet` does. Two paths, numbers or free texts are equal, but not for a
// program whose files say all, such as rm. As with SharesWork, two goroutines must not share a line.
func (l *Line) Covers(other *Line) bool {
	mine, others := l.compared(), other.compared()
	found := false
	for i := range others.all {
		if others.skips(i) {
			continue
		}
		found = true
		if !slices.ContainsFunc(mine.all, func(w work) bool { return w.covers(&others.all[i]) }) {
			return false
		}
	}
	return found
}

// ProgramOrScript is a word that each line has that covers this one, or "" for a line without work.
func (l *Line) ProgramOrScript() string {
	all := l.compared()
	for i := range all.all {
		if w := &all.all[i]; !all.skips(i) {
			if w.script != "" {
				return path.Base(w.script)
			}
			return w.program
		}
	}
	return ""
}

// onlyShows are options with which a program does not do its work.
var onlyShows = []string{"--dry-run", "--help", "-h", "--version"}

// writers are programs that do nothing but write their text, so the file is what they do.
var writers = []string{"cat", "echo", "printf"}

func (w *work) covers(other *work) bool {
	if w.script != other.script || w.script == "" && (w.program != other.program || w.subcommand != other.subcommand) {
		return false
	}
	if slices.Contains(writers, other.program) && w.writesTo != other.writesTo || other.inline != "" && w.inline != other.inline {
		return false
	}
	mine, theirs := w.said(), other.said()
	alone := len(theirs) == 0
	for _, word := range theirs {
		at := slices.Index(mine, word)
		if at < 0 {
			return false
		}
		mine = slices.Delete(mine, at, at+1)
	}
	return !slices.ContainsFunc(mine, func(word string) bool {
		// `make` alone does something else than `make test`.
		return slices.Contains(onlyShows, word) || alone && !strings.HasPrefix(word, "-")
	})
}

// said returns the words of the command after its program or script.
func (w *work) said() (words []string) {
	switch {
	case !slices.Contains(general, w.program):
		words = strings.Fields(w.words)
	case w.args != "":
		words = strings.Split(w.args, "\x00")
	}
	if i := slices.IndexFunc(words, func(word string) bool { return w.script != "" && path.Base(word) == path.Base(w.script) }); i >= 0 {
		words = slices.Delete(words, i, i+1)
	}
	return words
}
