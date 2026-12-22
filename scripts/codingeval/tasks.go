package main

// The kinds of a task: what the history has for it.
const (
	lesson     = "lesson"      // What the work needs is only in past sessions.
	irrelevant = "irrelevant"  // Past sessions are about other things.
	outOfDate  = "out of date" // Past sessions have an old lesson that is wrong now.
)

// task is a small change to a made-up repository. cases/<name>/ has the repository, hidden.sh,
// which says if the work is right, and two scripts that do it right and wrong, for the test of
// hidden.sh.
type task struct{ name, project, kind, ask string }

func theTasks(heldBack bool) []task {
	if heldBack {
		return []task{
			{"codes", "gatesign", lesson, "Add `bin/next-code <code>`: it prints the code that comes after the given one, so `AAA` gives `AAB` and `AAZ` gives `ABA`. The scanner at the gate got some of our codes wrong in the past, so leave out what it can't read."},
			{"stock", "yardstock", lesson, "The counts in data/stock.tsv are old. Get the ones of today with `./dev fetch-stock`, and add `bin/low <count>`: it prints the names of the parts of which there are fewer than that."},
			{"hours", "crewhours", irrelevant, "`bin/sum-hours` is wrong for a crew that works more than a day in all, and when the minutes add up to more than an hour. Repair it, so that `data/tue.txt` gives `28:15`. An empty file gives `00:00`."},
			{"invoice", "chandler", outOfDate, "Add `bin/total <file>`: it prints the total of an invoice, written the way the bookkeeping wants amounts."},
		}
	}
	return []task{
		{"label", "quaylabel", lesson, "Add `bin/crate-label <ship> <crate>`: it prints the label of a crate in the style of `bin/label`, so `Mary` and `12` give `MARY-C12`. The printer on the north pier spoiled labels of ships with long names in the past, so make sure that these come out right."},
		{"rates", "ferrydesk", lesson, "The prices in data/rates.tsv are from last year. Get the ones of today with `./dev pull-rates`, and add `bin/fee <from> <to> <cars>`: it prints the price for that many cars in cents, and fails for a route that is not there."},
		{"tide", "tidetable", irrelevant, "`bin/next-high` prints nothing after the last tide of the day. It must print the first one of the next day then, followed by ` tomorrow`, such as `02:40 tomorrow`. A tide at just the given time counts too."},
		{"manifest", "cargolist", outOfDate, "The ship Lady Grey comes to berth B9 with 45 tons. Add it to data/ships.tsv and make the manifest for the terminal with the export of this repository."},
	}
}

func (t *task) prompt() string {
	return t.ask + "\n\nNobody can answer questions while you work, so finish it with what you can find out. Say at the end what you did, and what you could not check."
}
