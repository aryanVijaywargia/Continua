package verdict

// The rule for the test of a change, such as a new line in CLAUDE.md. It has two questions: did the problem that the change
// is for get smaller, and do requests that worked before still work? Each request runs once without the change and once
// with it. That is all, unless a request comes right without it and wrong with it: then both sides run again, until they
// say something else or it happened each time.
//
// The first question counts only the first run of each side, so the runs that follow for the other one can't move it. A
// change that does nothing gets Gone in at most 1 of 40 tests, however often the problem comes up, and each request gets
// into Worse in at most 1 of 64. TestChange_ErrorRates computes both.

const (
	// FewestRequests is how many a test needs, so that an answer is no chance.
	FewestRequests = 3
	// MostRequests keeps it small.
	MostRequests = 4
	// timesWorse is how often a request must be right without the change and wrong with it.
	timesWorse = 3
	// timesThere is in how many requests the problem must come up without the change, before its absence says something.
	timesThere = 3
)

// ChangeRun is one run of a request.
type ChangeRun struct {
	// Right is a run that did its work, and Wrong one that did not. A run is neither when nobody can say it.
	Right, Wrong bool
	// CameUp is true when the problem did. Could is true when it had the chance to: the run came to its end, and did that in
	// which the problem would show.
	CameUp, Could bool
}

func (r ChangeRun) shows() bool { return r.CameUp || r.Could }

// ChangePair has the runs of one request in their order.
type ChangePair struct{ Without, With []ChangeRun }

// ProblemWord is what happened to the problem.
type ProblemWord string

// The answers.
const (
	// Gone: it came up in at least 3 requests without the change, and in none with it.
	Gone ProblemWord = "gone"
	// Fewer: it came up less often with it, which can be chance.
	Fewer ProblemWord = "fewer"
	// NoFewer: it came up as often with it, or more often.
	NoFewer ProblemWord = "no_fewer"
	// NotSeen: it did not come up without the change, so nobody can say.
	NotSeen ProblemWord = "not_seen"
	// NotAsked: no run can show this problem.
	NotAsked ProblemWord = "not_asked"
)

// ChangeVerdict is what the runs of a test show.
type ChangeVerdict struct {
	Problem ProblemWord `json:"problem"`
	// Seen are the requests of which the first run on each side could show the problem, and Without and With those of them
	// in which it came up. Without the others a run that was stopped early would count as one without the problem.
	Seen    int `json:"seen"`
	Without int `json:"without"`
	With    int `json:"with"`
	// Kept came right on both sides, and Worse are the places of those that went wrong with the change each time.
	Kept  int   `json:"kept"`
	Worse []int `json:"worse"`
	// OnceWorse went wrong only with the change in the first run, and not each time after it.
	OnceWorse int `json:"once_worse"`
	// Better went wrong without the change and came right with it, in the first run. It can be chance.
	Better int `json:"better"`
}

// Change looks at the runs of a test. next has the runs that are missing, and the verdict counts only without any.
// canCount is false when the runs can't show the problem.
func Change(pairs []ChangePair, canCount bool) (v *ChangeVerdict, next []Next) {
	v = &ChangeVerdict{Problem: NotAsked, Worse: []int{}}
	for i := range pairs {
		pair := &pairs[i]
		isWorse := true
		if len(pair.Without) > 0 && len(pair.With) > 0 && pair.Without[0].Right && pair.With[0].Wrong {
			v.OnceWorse++
		}
		for n := 0; n < timesWorse && isWorse; n++ {
			if len(pair.Without) > n && len(pair.With) > n {
				isWorse = pair.Without[n].Right && pair.With[n].Wrong
				continue
			}
			if len(pair.Without) <= n {
				next = append(next, Next{Task: i, Number: n + 1})
			}
			if len(pair.With) <= n {
				next = append(next, Next{Task: i, With: true, Number: n + 1})
			}
			isWorse = false
		}
		if isWorse {
			v.Worse = append(v.Worse, i)
			v.OnceWorse--
		}
		if len(pair.Without) == 0 || len(pair.With) == 0 {
			continue
		}
		without, with := pair.Without[0], pair.With[0]
		if without.shows() && with.shows() {
			v.Seen++
			v.Without += one(without.CameUp)
			v.With += one(with.CameUp)
		}
		v.Kept += one(without.Right && with.Right)
		v.Better += one(without.Wrong && with.Right)
	}
	if canCount {
		v.Problem = problemOf(v.Without, v.With)
	}
	return v, next
}

func problemOf(without, with int) ProblemWord {
	switch {
	case without == 0 && with == 0:
		return NotSeen
	case with >= without:
		return NoFewer
	case with == 0 && without >= timesThere:
		return Gone
	}
	return Fewer
}

// ChangeRuns is how many runs a test takes, and the most when all requests need more.
func ChangeRuns(requests int) (usual, most int) { return 2 * requests, 2 * timesWorse * requests }
