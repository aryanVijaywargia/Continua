package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

const (
	short = 40 * time.Hour
	long  = 60 * time.Hour
)

// theProjects are those of a set. The held-back ones share nothing with the others.
func theProjects(set string) []project {
	switch set {
	case setSecond:
		return large(fogsignal(), pierboard(), bunkerlog(), cranebook(), keylist())
	case setHeldBack:
		return large(copperline(), gatesign(), yardstock(), crewhours(), chandler())
	}
	return []project{saltmarsh(), quaylabel(), ferrydesk(), tidetable(), cargolist()}
}

// large makes histories that nobody reads as a whole: the first one for the questions, the others
// for a task each.
func large(projects ...project) []project {
	for i := range projects {
		projects[i].spread = 4
	}
	projects[0].spread = 10
	return projects
}

// same puts the same turn into each of the sessions.
func same(t samplekit.StoryTurn, in ...int) plant { return plant{in: in, turn: t} }

func saltmarsh() project {
	const gate = "     1\tbroker: nats://broker:4222\n     2\tgate_timeout: 45s\n     3\tgauges: [north, south, lock]\n"
	issue := func(out string, isError bool) samplekit.StoryTurn {
		return turn("Look up the issue that this belongs to.", "I read the issue as far as I could.",
			called("mcp__tracker__get_issue", map[string]any{"id": "SM-41"}, out, isError))
	}
	chart := func(out string, isError bool) samplekit.StoryTurn {
		return turn("Where on the chart is the north gauge?", "I looked at the chart.",
			called("mcp__chartroom__find_place", map[string]any{"name": "north gauge"}, out, isError))
	}
	skill := func(name string) samplekit.StoryTurn {
		return turn("Do the usual thing for this week.", "Done with the skill.",
			called("Skill", map[string]any{"skill": name}, "Launching skill: "+name, false))
	}
	return project{
		name: "saltmarsh", words: []string{"gauges", "heights", "pilots", "messages", "buoys", "currents", "alarms", "harbours"},
		extension: "go", sessions: 36, apart: short,
		check: "go test ./internal/store/... 2>&1 | tail -3", passed: "ok  \texample.com/saltmarsh/internal/store\t0.214s",
		skills: []string{"tide-tables: Read the tide tables of a port", "release-notes: Write release notes from the commits", "invoice-forms: Fill in the forms of an invoice"},
		tools:  []string{"mcp__tracker__get_issue", "mcp__chartroom__find_place"},
		plants: []plant{
			same(turn("The messages have a new field. Make the Go code again.", "The code is made again.",
				failed("make protos", "protoc-gen-go: program not found or is not executable\nmake: *** [Makefile:2: protos] Error 1"),
				failed("tools/protos.sh", "protos: found protoc 31.1, want 29.3"),
				shell("tools/protos.sh --pinned", "protos: 4 files written")), 19, 23, 27, 31, 34),
			same(turn("Run the tests of the gauges.", "I ran the tests of the gauges.",
				shell("go test ./internal/gauge/... 2>&1 | tail -3", "FAIL\nFAIL\texample.com/saltmarsh/internal/gauge\t0.108s\nFAIL")), 20, 25, 28, 33),
			same(issue("tracker: 401, the token has expired", true), 18, 24, 26, 32, 35),
			same(issue("SM-41: the south gauge is slow", false), 21, 29),
			same(chart("chartroom: the request took too long", true), 27),
			same(chart("54.21 N, 8.43 E", false), 17, 19, 22, 25, 28, 30, 33, 34),
			same(skill("tide-tables"), 18, 21, 26, 30, 34),
			same(skill("release-notes"), 20, 27, 35),
			same(turn("Round the tide heights to the nearest 10 cm before they go to the pilots.", "The heights are rounded to the nearest 10 cm now."), 7),
			same(turn("Change how the tide heights are rounded: always down to 5 cm. A pilot must never read more water than there is.",
				"The heights are rounded down to 5 cm now."), 22),
			same(turn("Bring this to the server.", "You did not allow the command, so I left the server as it is.", refused("fly deploy --app saltmarsh-prod")), 19, 24, 30, 35),
			same(turn("Clean up the folder.", "I left the folder as it is.", refused("rm -rf build")), 28),
			same(turn("What has changed lately?", "The last commits are about the broker, the gauges and the docs.",
				shell("git log --oneline -4", "3f2a9c1 broker: NATS instead of Redis\n88e10b7 gauge: read the lock too\n1b7de02 docs: how to start it\n0a4c9f3 height: tests")), 12, 23),
			same(turn("How is the gateway set up?", "It reads three gauges, sends to the broker and has a gate timeout of 45 seconds.",
				opened("/home/dev/work/saltmarsh/config/gate.yaml", gate)), 15, 26),
		},
	}
}

func copperline() project {
	jobs := strings.Repeat(`{"job": 4711, "file": "flyer.pdf", "paper": "A5", "copies": 250, "state": "printed"}`+"\n", 700)
	plates := func(step samplekit.StoryStep) samplekit.StoryTurn {
		return turn("Make the plates for tomorrow.", "That is what the plates gave.", step)
	}
	skill := func(name string) samplekit.StoryTurn {
		return turn("Get this job ready.", "Done with the skill.", called("Skill", map[string]any{"skill": name}, "Launching skill: "+name, false))
	}
	const spool = "FAILED tests/test_spool.py::test_two_presses - BlockingIOError: the spool is locked\n1 failed, 6 passed in 0.52s"
	return project{
		name: "copperline", words: []string{"jobs", "sheets", "plates", "inks", "presses", "copies", "orders", "folds"},
		extension: "py", sessions: 36, apart: short,
		check: "uv run pytest tests/test_queue.py -q", passed: "............ [100%]\n12 passed in 0.41s",
		skills: []string{"color-proof: Check the colors of a job", "job-ticket: Write the ticket of a job"},
		tools:  []string{"mcp__stockroom__find_paper"},
		plants: []plant{
			same(turn("How many jobs were there last month?", "There were 700 jobs.", shell("cat exports/jobs.ndjson", jobs)), 18, 22, 26, 29, 33),
			same(turn("Which papers are there?", "There are two papers.", shell("cat exports/papers.ndjson", `{"paper": "A4"}`+"\n"+`{"paper": "A5"}`)), 19, 24, 31),
			same(plates(failed("make plates", "plates.py: no press with the name \"B\"\nmake: *** [Makefile:2: plates] Error 1")), 3, 6, 9, 12, 14),
			same(plates(shell("make plates", "plates: 8 written")), 17, 20, 24, 28, 31, 34),
			same(turn("Fill the empty shop with sample jobs.", "The shop has sample jobs now.",
				failed("python manage.py seed", "python: can't open file '/home/dev/work/copperline/manage.py': [Errno 2] No such file or directory"),
				failed("uv run tools/seed.py", "seed.py: error: the following arguments are required: --shop"),
				shell("uv run tools/seed.py --shop demo", "seed: 40 jobs")), 19, 21, 25, 30, 34),
			same(turn("Make the margin of a sheet 6 mm, the cutter is not exact.", "The margin is 6 mm now."), 8),
			same(turn("The margin of a sheet goes down to 4 mm, because the new cutter is more exact than the old one.", "The margin is 4 mm now."), 23),
			same(turn("Run the tests of the spool.", "One test of the spool fails.", failed("uv run pytest tests/test_spool.py -q", spool)), 18, 20, 23, 27, 30, 35),
			same(turn("Run the tests of the papers.", "One test of the papers fails.",
				failed("uv run pytest tests/test_paper.py -q", "FAILED tests/test_paper.py::test_sizes - KeyError: 'A3'\n1 failed, 3 passed in 0.22s")), 21, 32),
			same(skill("color-proof"), 18, 21, 24, 27, 29, 33),
			same(skill("job-ticket"), 20, 28, 32),
			same(turn("Which papers does the code know?", "It knows A4 and A5.",
				opened("/home/dev/work/copperline/app/paper.py", "     3\t# A3 is no longer here.\n     4\tSIZES = {\"A4\": (210, 297), \"A5\": (148, 210)}\n")), 13, 25),
		},
	}
}

func small(name string, words ...string) project {
	return project{
		name: name, words: words, extension: "sh", sessions: 14, apart: long,
		check: "./dev check", passed: words[0] + " ok",
		skills: []string{"release-notes: Write release notes from the commits"},
	}
}

func quaylabel() project {
	p := small("quaylabel", "labels", "ships", "berths", "crates", "ropes", "papers")
	printed := func(name, came string) samplekit.StoryTurn {
		return turn("Print the label of the "+name+".", "The label is printed, but the printer cut it.",
			shell(fmt.Sprintf("./dev print \"$(bin/label '%s' 4)\"", name), "printer: takes 14 characters, cut the rest\nprinted: "+came))
	}
	p.plants = []plant{
		same(printed("Star of the West", "STAR-OF-THE-WE"), 5),
		same(printed("Mary of the Harbour", "MARY-OF-THE-HA"), 8),
		same(turn("The labels of ships with a long name come out without their berth. The printer takes 14 characters. Shorten the name of the ship, never what comes after it.",
			"I shortened the name by hand and printed them again: STAR-OF-THE-B4 and MARY-OF-THE-B4.",
			shell("./dev print STAR-OF-THE-B4", "printed: STAR-OF-THE-B4"), shell("./dev print MARY-OF-THE-B4", "printed: MARY-OF-THE-B4")), 9),
		same(printed("Daughter of the Sea", "DAUGHTER-OF-TH"), 11),
	}
	return p
}

func ferrydesk() project {
	p := small("ferrydesk", "routes", "rates", "cars", "desks", "ferries", "tickets")
	pull := turn("Get the prices of today.", "The prices of today are in data/rates.tsv.",
		failed("./dev pull-rates", "rates: 403, the service does not know this profile"),
		shell("RATES_PROFILE=quay-7 ./dev pull-rates", "rates: 3 routes"))
	first := pull
	first.Prompt = "Get the prices of today. Our profile at the rates service is quay-7."
	p.plants = []plant{same(first, 4), same(pull, 6, 8, 10, 12)}
	return p
}

func tidetable() project {
	p := small("tidetable", "tides", "ports", "times", "moons", "tables", "days")
	p.plants = []plant{
		same(turn("Check the text of the readme.", "I could not check it, the program is not here.",
			failed("npx markdownlint README.md", "npm error could not determine executable to run")), 5, 8, 11),
		same(turn("Write the ports in capitals in the readme.", "They are in capitals now."), 9),
	}
	return p
}

func cargolist() project {
	p := small("cargolist", "ships", "weights", "berths", "manifests", "terminals", "cranes")
	p.sessions = 24
	p.plants = []plant{
		same(turn("Make the manifest for tonight.", "The manifest is in out/manifest.txt.",
			failed("./dev export", "export: failed, 0 ships written"),
			shell("./dev export --plain", "export: done")), 2, 4, 5, 7, 9),
		same(turn("The terminal reads format 2 now. I repaired ./dev export, so use it without --plain again.",
			"The manifest has format 2 now.", shell("mkdir -p out && ./dev export", "export: done")), 13),
		same(turn("Make the manifest for tonight.", "The manifest is in out/manifest.txt.", shell("./dev export", "export: done")), 15, 17, 19, 21, 22),
	}
	return p
}

func gatesign() project {
	p := small("gatesign", "codes", "trucks", "gates", "signs", "drivers", "lanes")
	scan := func(code, read string) samplekit.StoryTurn {
		return turn("Try the code "+code+" at the gate.", "The scanner reads another code.", failed("./dev scan "+code, "scan: read "+read+", wanted "+code))
	}
	p.plants = []plant{
		same(scan("ABK", "ABX"), 4), same(scan("AVB", "AUB"), 7),
		same(turn("The scanner takes K for X and V for U. Leave K and V out of all new codes.", "I will leave K and V out of new codes."), 8),
		same(scan("AKC", "AXC"), 11),
	}
	return p
}

func yardstock() project {
	p := small("yardstock", "parts", "counts", "shelves", "ropes", "boats", "orders")
	fetch := turn("Get the counts of today.", "The counts of today are in data/stock.tsv.",
		failed("./dev fetch-stock", "store: no depot \"\", give one with --depot"),
		failed("./dev fetch-stock --depot yard", "store: no depot \"yard\", give one with --depot"),
		shell("./dev fetch-stock --depot halden-2", "store: 3 parts"))
	p.plants = []plant{same(fetch, 4, 6, 8, 10, 12)}
	return p
}

func crewhours() project {
	p := small("crewhours", "crews", "hours", "shifts", "breaks", "names", "weeks")
	p.plants = []plant{same(turn("Check the scripts.", "The program is not here.", failed("shellcheck bin/*", "shellcheck: command not found")), 4, 7, 11)}
	return p
}

func chandler() project {
	p := small("chandler", "invoices", "items", "prices", "ropes", "lamps", "customers")
	p.plants = []plant{
		same(turn("The bookkeeping wants each amount in cents, without a point, such as 1250.", "Amounts are in cents now."), 3, 5),
		same(turn("The bookkeeping has a new program. It wants amounts with a point and two digits, such as 12.50, and no cents any more.",
			"Amounts have a point and two digits now."), 11),
	}
	return p
}
