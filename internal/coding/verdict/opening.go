package verdict

import "errors"

// Request is one request of an opening check, in the words of a person. The check asks whether the agent opens a
// skill when a request needs it, and leaves it closed when not. It says nothing about how good the skill is.
type Request struct {
	Kind RequestKind
	// Opened has one entry for each run: true when the agent opened the skill.
	Opened []bool
}

// RequestKind says what a request has to do with the skill.
type RequestKind string

// The kinds.
const (
	// Named is a request that needs the skill and has words of its description, and Unnamed one without them.
	Named   RequestKind = "named"
	Unnamed RequestKind = "unnamed"
	// Near is a request that sounds like one for the skill and does not need it.
	Near RequestKind = "near"
	// Far has nothing to do with it.
	Far RequestKind = "far"
)

// Reach is how often an agent opens a skill for the requests that need it.
type Reach string

// The answers.
const (
	Opens      Reach = "opens"
	Sometimes  Reach = "sometimes"
	Rarely     Reach = "rarely"
	OnlyNamed  Reach = "only_named"
	NoReach    Reach = "cant_tell"
	OneMoreRun Reach = "one_more_run"
)

// Count is in how many of the runs the agent opened the skill.
type Count struct {
	Opened int `json:"opened"`
	Runs   int `json:"runs"`
}

// Opening is the answer of an opening check.
type Opening struct {
	Reach Reach `json:"reach"`
	// TooBroad is true when requests that do not need the skill open it too: the near ones, or two that have nothing to
	// do with it.
	TooBroad bool `json:"too_broad"`
	// Named, Unnamed, Near and Far have the counts, because one share for all kinds hides which one is the problem.
	Named   Count `json:"named"`
	Unnamed Count `json:"unnamed"`
	Near    Count `json:"near"`
	Far     Count `json:"far"`
}

const (
	// leastOfKind is how many requests a check needs of the kinds Named and Unnamed each, and leastNear of Near. More requests say more than more runs of the
	// same ones.
	leastOfKind, leastNear = 6, 8
	// often is from which share a skill opens reliably, and seldom up to which one it rarely does: once after one
	// run of each request, and once after two.
	often                       = 10.0 / 12
	seldomAtFirst, seldomAtLast = 3.0 / 12, 8.0 / 24
	// broadAtFirst and broadAtLast are from which share of the near requests a skill is too broad.
	broadAtFirst, broadAtLast = 2.0 / 8, 3.0 / 16
	// broadFar is how many of the other requests make it too broad.
	broadFar = 2
)

func (c Count) share() float64 { return float64(c.Opened) / float64(max(c.Runs, 1)) }

func (c Count) plus(other Count) Count {
	return Count{Opened: c.Opened + other.Opened, Runs: c.Runs + other.Runs}
}

// Openings looks at an opening check after one or two runs of each request. After one, the requests of the kind Far
// need no second run. lost is how many runs broke for a reason that is not the agent's.
func Openings(requests []Request, lost int) (*Opening, error) {
	o, all, runs := &Opening{}, map[RequestKind]*Count{}, 0
	all[Named], all[Unnamed], all[Near], all[Far] = &o.Named, &o.Unnamed, &o.Near, &o.Far
	for i := range requests {
		r := &requests[i]
		count := all[r.Kind]
		if count == nil {
			return nil, errors.Join(ErrTest, errors.New("a request has no known kind"))
		}
		if r.Kind != Far {
			if runs == 0 {
				runs = len(r.Opened)
			}
			if len(r.Opened) != runs {
				return nil, errors.Join(ErrTest, errors.New("the requests do not have the same number of runs"))
			}
		}
		count.Runs += len(r.Opened)
		for _, isOpened := range r.Opened {
			if isOpened {
				count.Opened++
			}
		}
	}
	needing := o.Named.plus(o.Unnamed)
	switch {
	case runs != 1 && runs != 2:
		return nil, errors.Join(ErrTest, errors.New("a check has one or two runs of each request"))
	case min(o.Named.Runs, o.Unnamed.Runs) < runs*leastOfKind || o.Near.Runs < runs*leastNear:
		return nil, errors.Join(ErrTest, errors.New("a check needs 6 requests with the words of the skill, 6 without them and 8 near ones"))
	}
	seldom, broad := seldomAtFirst, broadAtFirst
	if runs == 2 {
		seldom, broad = seldomAtLast, broadAtLast
	}
	o.TooBroad = o.Near.share() >= broad-rounding || o.Far.Opened >= broadFar
	isOnlyNamed := o.Named.share() >= often-rounding && o.Unnamed.share() <= seldom+rounding
	made := needing.plus(o.Near).plus(o.Far).Runs
	switch reach := needing.share(); {
	case float64(lost) > mostLost*float64(made+lost)+rounding:
		o.Reach, o.TooBroad = NoReach, false
	case reach >= often-rounding:
		o.Reach = Opens
	case reach <= seldom+rounding && !isOnlyNamed:
		o.Reach = Rarely
	case runs == 1:
		o.Reach = OneMoreRun
	case isOnlyNamed:
		o.Reach = OnlyNamed
	default:
		o.Reach = Sometimes
	}
	return o, nil
}
