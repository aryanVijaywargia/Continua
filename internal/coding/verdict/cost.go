package verdict

import (
	"math"
	"math/rand/v2"
)

const (
	shuffles = 9_999
	costSeed = 1
)

// Cost says how much more or less the runs with the skill cost. It is never a reason for Helps or Hurts.
type Cost struct {
	// Times is the cost with the skill for each cost without it: 1.3 is 30% more.
	Times float64
	// IsClear is true when chance does not explain the difference.
	IsClear bool
}

// CostOf compares the costs of a round, or returns nil when one is not known. It mixes the costs of each
// task between its two sides, many times, and counts how often the difference gets as large. The same
// round has the same answer each time.
func CostOf(test *Test) *Cost {
	var logs [][]float64
	for i := range test.Tasks {
		task := &test.Tasks[i]
		if len(task.With) < firstLook || len(task.With) != len(task.Without) {
			return nil
		}
		of := make([]float64, 0, 2*len(task.With))
		for _, side := range [][]Run{task.With, task.Without} {
			for _, run := range side {
				if run.Cost <= 0 {
					return nil
				}
				of = append(of, math.Log(run.Cost))
			}
		}
		logs = append(logs, of)
	}
	if len(logs) < leastTasks {
		return nil
	}
	difference := func() (all float64) {
		for _, of := range logs {
			sum, half := 0.0, len(of)/2
			for i := range half {
				sum += of[i] - of[half+i]
			}
			all += sum / float64(half)
		}
		return all / float64(len(logs))
	}
	is := difference()
	random := rand.New(rand.NewPCG(costSeed, uint64(len(logs)))) //nolint:gosec // G404: it has to be the same each time.
	more, less := 1, 1
	for range shuffles {
		for _, of := range logs {
			random.Shuffle(len(of), func(i, j int) { of[i], of[j] = of[j], of[i] })
		}
		by := difference()
		more += one(by >= is-rounding)
		less += one(by <= is+rounding)
	}
	return &Cost{Times: math.Exp(is), IsClear: float64(min(more, less))/(shuffles+1) <= firstLevel}
}
