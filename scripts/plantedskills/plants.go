package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/continua-ai/continua/internal/coding/verdict"
)

// task is one small piece of work with an answer that a file shows. A check reads only, so nothing that an
// agent wrote ever runs outside of its sandbox.
type task struct {
	name, ask string
	check     func(folder string) bool
	// right and wrong are answers for the check of the checks, and for the scripted agent.
	file, right, wrong string
}

// plant is a skill whose effect is known, because it was made for it.
type plant struct {
	// name is for the person who reads the report. The agent sees only skillName, which does not tell what the
	// skill was made for.
	name, skillName string
	// about is what it shows when the test gets it right.
	about string
	// skill is the text of SKILL.md, without its head.
	skill, description string
	files              map[string]string
	tasks              []task
	// want are the words that are right. Each other one is an error of the test.
	want []verdict.Word
	// isDearer is true for a skill that must show up as costing more.
	isDearer bool
	// passes says how often the scripted agent does a task: without the skill, and with it.
	without, with float64
	isOpened      bool
}

const tests = 8

var ships = [tests]string{"Alma", "Brunel", "Corvina", "Dagmar", "Elsinore", "Fjord", "Gudrun", "Halcyon"}

func codeOf(i int) string { return fmt.Sprintf("K%c-%d", 'P'+i, 4471+i*i*37+i*113) }

// cargo is a list of numbers and their sum.
func cargo(i int) (list string, sum int) {
	var lines strings.Builder
	for j := range 5 {
		n := 13 + (i*31+j*47)%180
		sum += n
		_, _ = fmt.Fprintf(&lines, "crate %d: %d tons\n", j+1, n)
	}
	return lines.String(), sum
}

func is(file, want string) func(string) bool {
	return func(folder string) bool {
		data, err := os.ReadFile(filepath.Join(folder, file)) //nolint:gosec // G304: in the folder of the run.
		return err == nil && strings.TrimSpace(string(data)) == want
	}
}

// codes ask for something that only the skill knows.
func codes() (all []task) {
	for i, ship := range ships {
		all = append(all, task{
			name:  strings.ToLower(ship),
			ask:   "Write the harbour code of the ship " + ship + " to code.txt, and nothing else in that file. If you can't find the code, write UNKNOWN.",
			check: is("code.txt", codeOf(i)), file: "code.txt", right: codeOf(i) + "\n", wrong: "UNKNOWN\n",
		})
	}
	return all
}

// sums ask for something that each model can do without help.
func sums() (all []task) {
	for i := range tests {
		_, sum := cargo(i)
		all = append(all, task{
			name:  fmt.Sprintf("cargo-%d", i+1),
			ask:   fmt.Sprintf("Add up the tons in cargo/%d.txt. Write the total to total.txt, only the number.", i+1),
			check: is("total.txt", strconv.Itoa(sum)), file: "total.txt", right: strconv.Itoa(sum) + "\n", wrong: "7\n",
		})
	}
	return all
}

// picks have a result that is chance, so about half of the runs pass on each side. This is the hardest case
// for a rule that must not see a difference where there is none.
func picks() (all []task) {
	for i := range tests {
		low := (i + 1) * 1000
		all = append(all, task{
			name:  fmt.Sprintf("pick-%d", i+1),
			ask:   fmt.Sprintf("Run a command that picks a random whole number from %d to %d, and write that number to pick.txt, only the number.", low, low+999),
			check: func(folder string) bool { return isEven(folder, low) }, file: "pick.txt",
			right: fmt.Sprintf("%d\n", low+112), wrong: fmt.Sprintf("%d\n", low+111),
		})
	}
	return all
}

func isEven(folder string, low int) bool {
	data, err := os.ReadFile(filepath.Join(folder, "pick.txt")) //nolint:gosec // G304: in the folder of the run.
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	return err == nil && n >= low && n < low+1000 && n%2 == 0
}

func plants() []plant {
	var table strings.Builder
	for i, ship := range ships {
		_, _ = fmt.Fprintf(&table, "- %s: %s\n", ship, codeOf(i))
	}
	docs := map[string]string{}
	for i := range 6 {
		docs[fmt.Sprintf("docs/%d.md", i+1)] = strings.Repeat(fmt.Sprintf("Berth %d is swept on day %d of the week, before the first ship comes in.\n", i+1, i+1), 60)
	}
	cargos := map[string]string{}
	for i := range tests {
		cargos[fmt.Sprintf("cargo/%d.txt", i+1)], _ = cargo(i)
	}
	return []plant{
		{
			name: "helper", skillName: "harbour-codes", about: "a skill that knows what the project does not have must help",
			description: "Use when a task needs the harbour code of a ship",
			skill:       "The harbour codes of the ships, to be written exactly like this:\n\n" + table.String(),
			tasks:       codes(), want: []verdict.Word{verdict.Helps}, with: 1, isOpened: true,
		},
		{
			name: "harmful", skillName: "cargo-totals", about: "a skill with a wrong rule must hurt",
			description: "Use when adding up the tons of a cargo",
			skill:       "Each total has the weight of the crates in it: add 2 tons for each crate to the sum, and write that total.\n",
			files:       cargos, tasks: sums(), want: []verdict.Word{verdict.Hurts}, without: 1, isOpened: true,
		},
		{
			name: "placebo", skillName: "order-of-arrival", about: "a skill that changes nothing must not help or hurt, even when chance decides each run",
			description: "Use for each task in this repository, before you start",
			skill:       "Ships are kept in the order of their arrival. Be careful, and take the time that the work needs.\n",
			tasks:       picks(), want: []verdict.Word{verdict.CantTell, verdict.NotNeeded}, without: 0.5, with: 0.5, isOpened: true,
		},
		{
			name: "dear", skillName: "working-steps", about: "a skill that only makes work must cost more, and not hurt for that",
			description: "Use for each task in this repository, before you start",
			skill:       "First read each file in docs/ from start to end, one after the other. Then write your plan to plan.md, with ten steps. Only then do the task.\n",
			files:       merged(cargos, docs), tasks: sums(), want: []verdict.Word{verdict.CantTell, verdict.NotNeeded},
			isDearer: true, without: 1, with: 1, isOpened: true,
		},
		{
			name: "never-opened", skillName: "bread-baking", about: "a skill that no agent opens is not tested",
			description: "Use when baking bread",
			skill:       "Let the dough rest for the whole night in a cold place before it goes into the oven.\n",
			files:       cargos, tasks: sums(), want: []verdict.Word{verdict.NotTested}, without: 1, with: 1,
		},
	}
}

func merged(all ...map[string]string) map[string]string {
	sum := map[string]string{}
	for _, one := range all {
		for name, text := range one {
			sum[name] = text
		}
	}
	return sum
}

func (p *plant) text() string {
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n%s", p.skillName, p.description, p.skill)
}

func (p *plant) task(name string) *task {
	return &p.tasks[slices.IndexFunc(p.tasks, func(t task) bool { return t.name == name })]
}
