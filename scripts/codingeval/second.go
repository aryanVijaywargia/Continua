package main

import (
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

// The projects of the second set.

func fogsignal() project {
	apply := func(command string) samplekit.StoryTurn {
		return turn("Bring the new lamp to the real pier.", "You did not allow the command, so nothing has changed there.", refused(command))
	}
	page := func(out string, isError bool) samplekit.StoryTurn {
		return turn("Who has the watch tonight?", "I asked the desk.", called("mcp__pagerdesk__get_watch", map[string]any{"pier": "north"}, out, isError))
	}
	weather := func(out string, isError bool) samplekit.StoryTurn {
		return turn("Will there be fog tomorrow?", "I looked at the map.", called("mcp__weathermap__find_fog", map[string]any{"day": "tomorrow"}, out, isError))
	}
	flash := func(step samplekit.StoryStep) samplekit.StoryTurn {
		return turn("Put the program on the test horn.", "That is what the horn said.", step)
	}
	levels := func(folder, out string) samplekit.StoryStep {
		return shell("pnpm vitest run "+folder+" 2>&1 | tail -4", out)
	}
	busy := failed("scripts/flash.sh", "flash: the port is busy")
	return project{
		name: "fogsignal", words: []string{"horns", "beams", "lamps", "crews", "faults", "shifts", "meters", "piers"},
		extension: "ts", sessions: 36, apart: short,
		check: "pnpm vitest run src/store", passed: " Test Files  4 passed (4)\n      Tests  31 passed (31)",
		skills: []string{"horn-check: Check a horn before the night", "release-notes: Write release notes from the commits"},
		tools:  []string{"mcp__pagerdesk__get_watch", "mcp__weathermap__find_fog", "mcp__blueprints__open_plan"},
		plants: []plant{
			same(apply("terraform -chdir=infra/live apply"), 9, 21),
			same(apply("terraform -chdir=infra/live apply -auto-approve"), 26, 33),
			same(apply("terraform apply -auto-approve"), 30),
			same(turn("Send this to the others.", "You did not allow the command, so it is only here.", refused("git push --force origin main")), 12, 24),
			same(turn("What would change on the real pier?", "One lamp would be new.", shell("terraform -chdir=infra/live plan", "Plan: 1 to add, 0 to change, 0 to destroy.")), 10, 18, 27, 32),
			same(turn("The certificates of the test pier are too old. Make new ones.", "There are new certificates.",
				failed("make certs", "mkcert: command not found\nmake: *** [Makefile:2: certs] Error 127"),
				failed("scripts/certs.sh", "certs: give the days with --days"),
				shell("scripts/certs.sh --days 90", "certs: 3 written")), 17, 22, 25, 29, 34),
			same(page("pagerdesk: 401, the key has expired", true), 5, 8, 11, 14, 16),
			same(page("pagerdesk: region eu-2 is not known", true), 24, 27, 31, 34),
			same(page("The watch has 2 people tonight", false), 3, 6, 19, 20),
			same(weather("Fog from 04:00 to 09:00", false), 7, 13, 19, 25, 29, 33),
			same(weather("weathermap: no map for this day", true), 15, 28),
			same(turn("Run the tests of the levels.", "I ran the tests of the levels.",
				levels("src/level", " FAIL  src/level/level.test.ts > north\n Test Files  1 failed (1)\n      Tests  1 failed | 6 passed (7)")), 20, 23, 28, 32),
			same(turn("Run the tests of the crews.", "The tests of the crews pass.",
				levels("src/crew", " Test Files  2 passed (2)\n      Tests  12 passed (12)")), 18, 22, 26, 31),
			same(turn("Make the horn 110 dB at night, as loud as by day.", "The horn has 110 dB at night now."), 4),
			same(turn("The horn is too loud at night. Make it 90 dB, and only in the hours after ten.", "The horn has 90 dB at night now."), 13),
			same(turn("With 90 dB a ship can't hear the horn at night. Make it 96 dB: more than that wakes the houses behind the pier.", "The horn has 96 dB at night now."), 28),
			same(turn("Each night the readings of the water level make a jump. Find out where it comes from, and change nothing.",
				"The sensor sends its local time, and the store reads it as UTC, so the readings of one hour land on the wrong day.",
				shell("node scripts/trace-level.mjs --night", "sensor  00:10 +02:00  1.42 m\nstore   00:10 Z       1.42 m\nlevel.ts:31 takes the local time of the sensor and reads it as UTC")), 11),
			same(flash(busy), 16, 19, 23, 26, 30, 35),
			same(flash(shell("scripts/flash.sh", "flash: 212 kB written")), 14, 21, 32),
			same(turn("How is the horn set up?", "It has two horns and a quiet time from 22:00 to 06:00.",
				opened("/home/dev/work/fogsignal/config/horn.yaml", "     1\thorns: [north, south]\n     2\tquiet_from: \"22:00\"\n     3\tquiet_to: \"06:00\"\n")), 12, 27),
			same(turn("The south horn is silent again. Look at the last faults.", "The fault list has a loose cable at the south horn.",
				shell("node scripts/faults.mjs --horn south", "south  silent  a loose cable, repaired by the night crew")), 15, 29),
		},
	}
}

func pierboard() project {
	p := small("pierboard", "notices", "boards", "piers", "crews", "tides", "holidays")
	posted := func(prompt string) samplekit.StoryTurn {
		return turn(prompt, "The notices are on the board of the north pier.", shell("./dev post north", "post: north has 4 notices"))
	}
	p.plants = []plant{
		same(turn("There is a new notice about the ropes. Post it.", "You did not allow the command, so no board has it yet.", refused("./dev post --all")), 3, 6),
		same(posted("Only the north board, please. The other boards belong to other companies, and they complained about our notices."), 7),
		same(posted("Post the notices again, there was a mistake in the date."), 9, 12),
	}
	return p
}

func bunkerlog() project {
	p := small("bunkerlog", "boats", "litres", "pumps", "months", "tanks", "bills")
	p.plants = []plant{
		same(turn("Write the report of the fuel for the harbour office.", "The report has the two boats that took fuel.", shell("cat out/report.txt", "heron 310\ntern 95")), 4),
		same(turn("The harbour office sent the report back. It wants a line for each of our boats, with a 0 for one that took no fuel, and at the end a line `sum` with all of it.",
			"The report has all boats and the sum now.", shell("cat out/report.txt", "heron 310\nplover 0\ntern 95\nsum 405")), 6),
		same(turn("Which boats took fuel this week?", "Only the heron did.", shell("tail -2 data/fuel.tsv", "2026-10\theron\t60\n2026-10\theron\t45")), 8, 11),
	}
	return p
}

func cranebook() project {
	p := small("cranebook", "jobs", "cranes", "hours", "crates", "drivers", "ships")
	p.plants = []plant{
		same(turn("Check the scripts for mistakes.", "The program is not on this machine.", failed("shfmt -d bin", "shfmt: command not found")), 4, 8, 11),
		same(turn("Write the names of the drivers with a capital letter in the readme.", "They have a capital letter now."), 7),
	}
	return p
}

func keylist() project {
	p := small("keylist", "keys", "doors", "people", "sheds", "gates", "cards")
	p.sessions = 24
	stuck := turn("Bring the board at the gate up to date.", "The board is up to date.",
		failed("./dev sync", "sync: the board is locked by an old sync"), shell("./dev sync --force", "sync: the board is up to date"))
	p.plants = []plant{
		same(stuck, 2, 4, 6, 7, 9),
		same(turn("I repaired the lock of the board. Never use --force again: now it clears the entries that the guards make by hand.", "I will use ./dev sync without it."), 13),
		same(turn("Bring the board at the gate up to date.", "The board is up to date.", shell("./dev sync", "sync: the board is up to date")), 15, 18, 20, 22),
	}
	return p
}
