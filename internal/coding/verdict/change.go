package verdict

import "slices"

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
	// Problems has what the run says of each thing that the change is for, in the same order in all runs.
	Problems []Shown
}

// CameUp is true when one of the problems did.
func (r ChangeRun) CameUp() bool { return slices.Contains(r.Problems, Present) }

// Shown is what a run says of a problem.
type Shown string

const (
	// Unknown: it could not show, because the run was stopped or did nothing in which it would.
	Unknown Shown = ""
	// Absent: it had the chance to come up and did not.
	Absent Shown = "absent"
	// Present: it came up.
	Present Shown = "present"
)

// together says if both runs could show the same problem, and if one of those came up in the first run.
func together(without, with ChangeRun) (seen, cameUp bool) {
	for i := range min(len(without.Problems), len(with.Problems)) {
		if without.Problems[i] != Unknown && with.Problems[i] != Unknown {
			seen, cameUp = true, cameUp || without.Problems[i] == Present
		}
	}
	return seen, cameUp
}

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
	// Seen are the requests of which the first run on each side could show the same problem, and Without are those of them in
	// which it came up without the change. Otherwise a run that was stopped early would count as one without the problem.
	// With has each request in which one came up with the change, also when the other side could not show it.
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
		seen, cameUp := together(without, with)
		v.Seen += one(seen)
		v.Without += one(cameUp)
		v.With += one(with.CameUp())
		v.Kept += one(without.Right && with.Right)
		v.Better += one(without.Wrong && with.Right)
	}
	switch {
	case canCount && v.Seen == 0:
		v.Problem = NotSeen
	case canCount:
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
