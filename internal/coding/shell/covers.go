package shell

import (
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
	if w.program != other.program || w.script != other.script {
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

// said returns the words of the command after its program.
func (w *work) said(loose bool) []string {
	if loose && !slices.Contains(general, w.program) {
		return strings.Fields(w.words)
	}
	if w.args == "" {
		return nil
	}
	return strings.Split(w.args, "\x00")
}
