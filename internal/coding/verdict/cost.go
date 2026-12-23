package verdict

import (
	"math/rand/v2"
)

const (
	shuffles = 9_999
	costSeed = 1
	// matters is the smallest difference that a word is given for, as a share of the whole cost of a run without
	// the skill. An agent that takes one step more or less, by chance, stays below it.
	matters = 0.10
	// halvings is how often the search for an end of the range cuts it in half.
	halvings = 30
)

// Price is the word about the cost of a skill.
type Price string

const (
	// Dearer and Cheaper say that the whole range of the difference is large enough to matter.
	Dearer  Price = "dearer"
	Cheaper Price = "cheaper"
	// SamePrice says that the whole range is too small to matter.
	SamePrice Price = "same"
	// UnclearPrice is for all else.
	UnclearPrice Price = "unclear"
)

// Cost says how much more or less a run with the skill costs, in the unit of Run.Cost. It is never a reason for
// Helps or Hurts.
type Cost struct {
	Price Price `json:"price"`
	// More is what a run with the skill costs more, below zero when it costs less. Low and High are its range.
	More float64 `json:"more"`
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	// Share is More as a share of Without, the whole cost of a run without the skill.
	Share   float64 `json:"share"`
	Without float64 `json:"without"`
}

// CostOf compares the costs of a round, or returns nil when one is not known. The ends of the range are the
// differences that a shuffle of the runs inside each task only just does not rule out, on each side with the limit
// of the first round. The same round has the same answer each time.
func CostOf(test *Test) *Cost {
	if len(test.Tasks) < leastTasks {
		return nil
	}
	var tasks []costs
	whole, widest := 0.0, 0.0
	for i := range test.Tasks {
		task := &test.Tasks[i]
		if len(task.With) < firstLook || len(task.With) != len(task.Without) {
			return nil
		}
		var of costs
		sum := 0.0
		for j := range task.With {
			with, without := task.With[j], task.Without[j]
			if with.Cost <= 0 || without.Cost <= 0 || without.Whole <= 0 {
				return nil
			}
			of.with, of.without = append(of.with, with.Cost), append(of.without, without.Cost)
			sum += without.Whole
			widest = max(widest, with.Cost, without.Cost)
		}
		whole += sum / float64(len(task.With))
		tasks = append(tasks, of)
	}
	c := &Cost{More: differenceOf(tasks), Without: whole / float64(len(tasks))}
	c.Share = c.More / c.Without
	mixed := mix(tasks)
	c.Low, c.High = endOf(mixed, c.More, -2*widest), endOf(mixed, c.More, 2*widest)
	switch least := matters * c.Without; {
	case c.Low >= least:
		c.Price = Dearer
	case c.High <= -least:
		c.Price = Cheaper
	case c.Low > -least && c.High < least:
		c.Price = SamePrice
	default:
		c.Price = UnclearPrice
	}
	return c
}

// costs has what the runs of one task cost, as many on each side.
type costs struct{ with, without []float64 }

// differenceOf is the mean over the tasks, each with the same weight.
func differenceOf(tasks []costs) (all float64) {
	for _, of := range tasks {
		sum := 0.0
		for i := range of.with {
			sum += of.with[i] - of.without[i]
		}
		all += sum / float64(len(of.with))
	}
	return all / float64(len(tasks))
}

// shuffled is the difference after a shuffle of the runs inside each task. When each run with the skill costs `more`
// less, it is seen - more*part, so one shuffle is good for each `more`.
type shuffled struct{ seen, part float64 }

func mix(tasks []costs) []shuffled {
	type run struct {
		cost float64
		with float64 // 1 for a run with the skill, else 0
	}
	runs := make([][]run, len(tasks))
	for i, of := range tasks {
		for j := range of.with {
			runs[i] = append(runs[i], run{of.with[j], 1}, run{of.without[j], 0})
		}
	}
	random := rand.New(rand.NewPCG(costSeed, uint64(len(tasks)))) //nolint:gosec // G404: it has to be the same each time.
	mixed := make([]shuffled, shuffles)
	for i := range mixed {
		for _, of := range runs {
			random.Shuffle(len(of), func(i, j int) { of[i], of[j] = of[j], of[i] })
			half := len(of) / 2
			weight := 1 / float64(half*len(runs))
			for j := range half {
				mixed[i].seen += weight * (of[j].cost - of[half+j].cost)
				mixed[i].part += weight * (of[j].with - of[half+j].with)
			}
		}
	}
	return mixed
}

// endOf looks for the end of the range between the difference and a place that is surely outside.
func endOf(mixed []shuffled, is, step float64) float64 {
	inside, outside := is, is+step
	for range halvings {
		if middle := (inside + outside) / 2; canBe(mixed, middle, is) {
			inside = middle
		} else {
			outside = middle
		}
	}
	return outside
}

// canBe is true when chance explains what is seen of a skill that costs `more`: after that is taken away from the runs
// with the skill, enough shuffles have a difference as large as the rest.
func canBe(mixed []shuffled, more, is float64) bool {
	sign, asLarge := 1.0, 1
	if is < more {
		sign = -1
	}
	for _, m := range mixed {
		asLarge += one(sign*(m.seen-more*m.part) >= sign*(is-more)-rounding)
	}
	return float64(asLarge)/float64(len(mixed)+1) > firstLevel
}
