package shell

import (
	"path"
	"slices"
	"strings"
)

// Covers reports whether the line does all that the other line did, maybe with more options or beside
// other commands. That is less than SharesWork: `./dev post north` does not cover `./dev post --all`,
// and `./dev post --all --quiet` does. With loose, two paths, numbers or free texts are equal, but not
// for a program whose files say all, such as rm. As with SharesWork, two goroutines must not share a
// line.
func (l *Line) Covers(other *Line, loose bool) bool {
	mine, others := l.compared(), other.compared()
	found := false
	for i := range others.all {
		if others.skips(i) {
			continue
		}
		found = true
		if !slices.ContainsFunc(mine.all, func(w work) bool { return w.covers(&others.all[i], loose) }) {
			return false
		}
	}
	return found
}

func (w *work) covers(other *work, loose bool) bool {
	if w.script != other.script || w.script == "" && w.program != other.program {
		return false
	}
	// What a line writes to a file, or runs from its own text, is its work, whatever the options are.
	if other.writesTo != "" && w.writesTo != other.writesTo || other.inline != "" && w.inline != other.inline {
		return false
	}
	mine, theirs := w.said(loose), other.said(loose)
	if len(theirs) == 0 {
		// `make` alone does something else than `make test`.
		return !slices.ContainsFunc(mine, func(word string) bool { return !strings.HasPrefix(word, "-") })
	}
	for _, word := range theirs {
		at := slices.Index(mine, word)
		if at < 0 {
			return false
		}
		mine = slices.Delete(mine, at, at+1)
	}
	return true
}

// said returns the words of the command after its program or script.
func (w *work) said(loose bool) (words []string) {
	switch {
	case loose && !slices.Contains(general, w.program):
		words = strings.Fields(w.words)
	case w.args != "":
		words = strings.Split(w.args, "\x00")
	}
	if i := slices.IndexFunc(words, func(word string) bool { return w.script != "" && path.Base(word) == path.Base(w.script) }); i >= 0 {
		words = slices.Delete(words, i, i+1)
	}
	return words
}
