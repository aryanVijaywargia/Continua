package skilltest

import (
	"bytes"
	"encoding/json"
	"io"
)

// watcher reads the output of a run while it is made, and stops the run when it costs money, or when it was only to show
// whether the agent opens the skill and did. The rest of the work would only use more of the person's plan.
type watcher struct {
	to io.Writer
	r  *reading
	// most is Job.OnlyOpening.
	most int
	stop func()
	// isDone is true when the watcher stopped the run because it showed enough.
	isDone bool
}

// Write gets whole lines from the hider.
func (w *watcher) Write(lines []byte) (int, error) {
	for line := range bytes.Lines(lines) {
		if w.isDone || w.r.costsMoney {
			break // What the agent does until it is gone does not count.
		}
		if _, err := w.to.Write(line); err != nil {
			return 0, err
		}
		var e event
		if json.Unmarshal(line, &e) == nil {
			w.r.add(&e)
		}
		if w.r.hasResult {
			continue
		}
		if w.r.costsMoney {
			w.stop()
		}
		if w.most > 0 && e.Type == "user" && w.r.isEnough(w.most) {
			w.isDone = true
			w.stop()
		}
	}
	return len(lines), nil
}

// isEnough reports whether the agent opened the skill or works without it: it began to change files, or used this many
// tools. A call for the skill beside other calls has its answer first.
func (r *reading) isEnough(most int) bool {
	return r.Opened || len(r.asked) == 0 && (r.hasChanged || r.calls >= most)
}
