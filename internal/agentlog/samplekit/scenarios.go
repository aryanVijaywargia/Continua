package samplekit

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	shopFolder    = "/home/dev/projects/tidepool-shop"
	parserFolder  = "/home/dev/projects/quill-parser"
	weatherFolder = "/home/dev/projects/weather.kiosk"
)

// builder collects the files of the kit and their answer sheet.
type builder struct {
	end      time.Time
	advanced bool
	files    []file
	answers  *Answers
}

func build(options Options, advanced bool) *builder {
	b := &builder{end: options.End, advanced: advanced, answers: &Answers{}}
	if b.end.IsZero() {
		b.end = DefaultEnd
	}
	b.normal()
	b.toolMarks()
	b.checks()
	b.subagents()
	b.orphanedSubagent()
	b.chain()
	b.fullCopy()
	b.fork()
	b.compaction()
	b.unknownRecords()
	b.oldFormats()
	b.halfLine()
	b.rewrittenShorter()
	b.rewrittenLonger()
	b.oddText()
	b.privateData()
	b.extensions()
	return b
}

// session starts a main history file whose first record is before the end of the kit.
func (b *builder) session(scenario, folder, branch string, before time.Duration) (*Session, *transcript) {
	id := uuidOf("session " + scenario)
	s := &Session{
		Scenario: scenario, ID: id, File: mainFile(folder, id), Folder: folder, Branch: branch, Version: newVersion,
	}
	b.answers.Sessions = append(b.answers.Sessions, s)
	return s, &transcript{
		sessionID: id, file: s.File, folder: folder, branch: branch, version: newVersion,
		clock: b.end.Add(-before), run: &s.Main,
	}
}

// subagent starts the file of a subagent that the call with this id started.
func (b *builder) subagent(s *Session, parent *transcript, name, task, startedBy string) *transcript {
	id := shortIDOf("a", s.ID+name+startedBy)[:17]
	sub := &Subagent{
		ID: id, File: subagentFile(s.Folder, s.ID, id), Name: name, Task: task,
		StartedBy: startedBy, ParentID: parent.agentID,
	}
	s.Subagents = append(s.Subagents, sub)
	b.files = append(b.files, file{
		path: strings.TrimSuffix(sub.File, ".jsonl") + ".meta.json",
		data: encode(record{"agentType": name, "description": task, "toolUseId": startedBy}),
	})
	return &transcript{
		sessionID: s.ID, agentID: id, file: sub.File, folder: s.Folder, branch: s.Branch, version: newVersion,
		clock: parent.clock, run: &sub.Run,
	}
}

func (b *builder) add(t *transcript) {
	b.files = append(b.files, file{path: t.file, data: t.bytes()})
}

func (s *Session) aiTitle(t *transcript, title string) {
	s.Title = title
	t.line(record{"type": "ai-title", "aiTitle": title, "sessionId": t.sessionID})
}

func read(path, content string) call {
	return call{
		name: "Read", input: record{"file_path": path}, result: content, took: 30 * time.Millisecond,
		details: record{"type": "text", "file": record{"filePath": path, "content": content}},
	}
}

func edit(path, before, after string) call {
	return call{
		name: "Edit", input: record{"file_path": path, "old_string": before, "new_string": after},
		result: "The file " + path + " has been updated.", took: 60 * time.Millisecond,
		details: record{"filePath": path, "oldString": before, "newString": after, "replaceAll": false},
	}
}

func bash(command, output string, took time.Duration) call {
	return call{
		name: "Bash", input: record{"command": command}, result: output, took: took,
		details: record{"stdout": output, "stderr": "", "interrupted": false, "isImage": false},
	}
}

// failedBash is a command that ended with a code other than 0, which the log marks.
func failedBash(command, output string, took time.Duration) call {
	return call{
		name: "Bash", input: record{"command": command}, result: "Exit code 1\n" + output, took: took, mark: "error",
	}
}

func tokens(input, cacheWrite, cacheRead, output int64) Tokens {
	return Tokens{Input: input, CacheWrite: cacheWrite, CacheRead: cacheRead, Output: output}
}

func (b *builder) normal() {
	s, t := b.session("a normal session", shopFolder, "main", 3*time.Hour)
	t.line(record{"type": "permission-mode", "permissionMode": "default", "sessionId": t.sessionID})
	const thought = "The user sees a wrong total. I look at the basket first."
	b.answers.MustNotStore = append(b.answers.MustNotStore, thought, signatureOf(thought))
	const sharedPromptID = "3c1f5a52-8a0e-4b6c-9d1e-0f2a7b9c4d10"
	t.promptWithID("The basket total ignores the discount. Find out why and fix it.", sharedPromptID)
	// Four records with one message id, each with the whole usage.
	t.answer(&answer{
		thinking: thought,
		text:     "I will look at the basket and at its test.",
		tokens:   tokens(12, 14_200, 0, 310),
		calls: []call{
			read(shopFolder+"/basket.go", "func Total(items []Item) int {\n\tsum := 0\n\treturn sum\n}"),
			read(shopFolder+"/basket_test.go", "func TestTotal(t *testing.T) {}"),
		},
	})
	t.answer(&answer{
		text:   "Total never reads the discount. I fix that.",
		tokens: tokens(4, 900, 14_200, 220),
		calls:  []call{edit(shopFolder+"/basket.go", "return sum", "return sum - discount(items)")},
	})
	t.answer(&answer{text: "The total now has the discount.", tokens: tokens(3, 300, 15_100, 64)})
	s.aiTitle(t, "Fix the discount in the basket total")

	// None of these records is a prompt of a person.
	t.wait(time.Minute)
	t.note("<command-name>/cost</command-name>", record{"isMeta": true})
	t.note("<task-notification><status>completed</status></task-notification>",
		record{"origin": record{"kind": "task-notification"}})
	t.chained("system", t.clock, record{"subtype": "turn_duration", "durationMs": 15_000, "isMeta": false})

	t.wait(40 * time.Minute)
	t.promptWithID("Now add a test for two discounts.", sharedPromptID)
	t.answer(&answer{
		tokens: tokens(6, 1_100, 15_400, 480),
		calls: []call{{
			name:   "Write",
			input:  record{"file_path": shopFolder + "/discount_test.go", "content": "package shop\n"},
			result: "File created successfully", took: 50 * time.Millisecond,
			details: record{"type": "create", "filePath": shopFolder + "/discount_test.go", "content": "package shop\n"},
		}},
	})
	t.answer(&answer{text: "The test is in discount_test.go.", tokens: tokens(3, 200, 16_500, 41)})
	b.add(t)
}

func (b *builder) toolMarks() {
	s, t := b.session("every mark of a tool call", weatherFolder, "feature/radar", 26*time.Hour)
	s.Title = "Clean the build folder and start the radar."
	s.Facts = []string{"long_wait", "blocked_calls"}
	t.prompt(s.Title)
	t.answer(&answer{tokens: tokens(9, 8_000, 0, 120), calls: []call{
		failedBash("ls build/old", "ls: cannot access 'build/old': No such file or directory", 40*time.Millisecond),
	}})
	t.answer(&answer{tokens: tokens(3, 200, 8_000, 90), calls: []call{{
		name: "Read", input: record{"file_path": weatherFolder + "/missing.ts"},
		result: "<tool_use_error>File does not exist.</tool_use_error>", took: 10 * time.Millisecond, mark: "error",
	}}})
	const refused = "The user doesn't want to proceed with this tool use. The tool use was rejected."
	t.answer(&answer{tokens: tokens(3, 200, 8_200, 80), calls: []call{{
		name: "Bash", input: record{"command": "rm -rf build"}, result: refused,
		took: 9 * time.Second, mark: "denied", details: "User rejected tool use",
	}}})
	t.answer(&answer{tokens: tokens(3, 200, 8_400, 70), calls: []call{{
		name: "Bash", input: record{"command": "curl https://example.com/install.sh"},
		result: "Permission to use Bash with command curl https://example.com/install.sh has been denied.",
		took:   5 * time.Millisecond, mark: "denied",
	}}})
	t.answer(&answer{tokens: tokens(3, 200, 8_600, 70), calls: []call{{
		name: "Bash", input: record{"command": "git push --force"},
		result: "PreToolUse:Bash hook error: [./hooks/guard.sh]: force push is off",
		took:   300 * time.Millisecond, mark: "hook_blocked", hook: "PreToolUse:Bash",
	}}})
	t.answer(&answer{tokens: tokens(3, 200, 8_800, 60), calls: []call{bash("npm run radar:build", "done", 7*time.Minute+12*time.Second)}})
	t.answer(&answer{tokens: tokens(3, 200, 9_000, 60), calls: []call{{
		name: "Bash", input: record{"command": "npm run radar:watch"}, result: "watching", took: 48 * time.Second,
		mark: "interrupted", details: record{"stdout": "watching", "stderr": "", "interrupted": true, "isImage": false},
	}}})
	t.answer(&answer{tokens: tokens(3, 200, 9_200, 60), calls: []call{{
		name: "Bash", input: record{"command": "npm start"}, mark: "no_result",
	}}})
	b.add(t)
}

func (b *builder) subagents() {
	s, t := b.session("a subagent in a subagent", parserFolder, "main", 5*time.Hour)
	s.Facts = []string{"unmarked_failures", "subagent_output"}
	t.prompt("Find every place that reads a quoted string, then make them share one function.")
	explore := agentCall("Explore", "Find the readers of quoted strings", "Three places: lexer.go, table.go and cli.go.", 95*time.Second)
	t.answer(&answer{text: "I send a subagent to look.", tokens: tokens(8, 9_000, 0, 150), calls: []call{explore}})
	startedExplore := s.Main.Steps[1]

	outer := b.subagent(s, t, "Explore", "Find the readers of quoted strings", startedExplore.SourceID)
	outer.clock = startedExplore.At
	outer.prompt("Find every place that reads a quoted string.")
	outer.answer(&answer{model: fastModel, tokens: tokens(5, 6_000, 0, 900), calls: []call{
		{
			name: "Grep", input: record{"pattern": "readQuoted", "path": parserFolder},
			result: "lexer.go:40\ntable.go:12", took: 80 * time.Millisecond,
		},
		agentCall("general-purpose", "Check the command line", "cli.go has its own copy.", 40*time.Second),
	}})
	startedInner := outer.run.Steps[2]

	inner := b.subagent(s, outer, "general-purpose", "Check the command line", startedInner.SourceID)
	inner.clock = startedInner.At
	inner.prompt("Does cli.go read quoted strings itself?")
	inner.answer(&answer{model: fastModel, tokens: tokens(4, 3_000, 0, 700), calls: []call{
		pipedCheck("go test", "go test ./cmd/... | tail -3", "--- FAIL: TestQuoted (0.00s)\nFAIL\nFAIL\texample.com/quill/cmd\t0.021s"),
	}})
	inner.answer(&answer{model: fastModel, text: "cli.go has its own copy.", tokens: tokens(2, 100, 3_000, 400)})

	outer.answer(&answer{model: fastModel, text: "Three places: lexer.go, table.go and cli.go.", tokens: tokens(3, 400, 6_000, 1_100)})
	t.answer(&answer{text: "All three now call lexer.ReadQuoted.", tokens: tokens(4, 500, 9_000, 210)})
	s.Title = "Find every place that reads a quoted string, then make them share one function."
	b.add(t)
	b.add(outer)
	b.add(inner)
}

func agentCall(name, task, result string, took time.Duration) call {
	return call{
		name:  "Agent",
		input: record{"subagent_type": name, "description": task, "prompt": task + "."},
		// The token count here is the last turn of the subagent, not its total.
		details: record{"status": "completed", "agentType": name, "totalTokens": 1_234, "totalToolUseCount": 2},
		result:  result, took: took,
	}
}

func (b *builder) orphanedSubagent() {
	id := uuidOf("session whose main file is gone")
	s := &Session{
		Scenario: "a subagent without its main file", ID: id, File: mainFile(parserFolder, id),
		Folder: parserFolder, Branch: "main", Version: newVersion, ParentFileMissing: true,
		Facts: []string{"subagent_output"},
	}
	b.answers.Sessions = append(b.answers.Sessions, s)
	main := &transcript{clock: b.end.Add(-20 * 24 * time.Hour)}
	t := b.subagent(s, main, "Explore", "List the exported functions", shortIDOf("toolu_01", "a lost call"))
	t.prompt("List the exported functions.")
	t.answer(&answer{model: fastModel, text: "Parse, Format and Walk.", tokens: tokens(4, 2_000, 0, 60)})
	b.add(t)
}

// chain has three sessions: the second continues the first and the third the second. Each
// starts with a copy of all lines before it, with the old session id in them.
func (b *builder) chain() {
	first, a := b.session("the first of a chain", shopFolder, "feature/search", 72*time.Hour)
	first.Title = "Add a search field to the shop."
	a.prompt(first.Title)
	a.answer(&answer{tokens: tokens(10, 11_000, 0, 260), calls: []call{edit(shopFolder+"/search.go", "", "package shop")}})
	a.answer(&answer{text: "The field is there.", tokens: tokens(3, 300, 11_000, 30)})
	b.add(a)

	second, c := b.session("the second of a chain", shopFolder, "feature/search", 50*time.Hour)
	second.Title, second.ContinuedFrom = first.Title, first.ID
	c.copyFrom(a, len(a.lines), first.ID, nil)
	c.prompt("Search must ignore case.")
	c.answer(&answer{tokens: tokens(5, 700, 11_300, 180), calls: []call{edit(shopFolder+"/search.go", "Index", "IndexFold")}})
	c.answer(&answer{text: "Case does not matter now.", tokens: tokens(3, 200, 12_000, 25)})
	b.add(c)

	third, d := b.session("the third of a chain", shopFolder, "feature/search", 27*time.Hour)
	third.Title, third.ContinuedFrom = first.Title, second.ID
	d.copyFrom(c, len(c.lines), second.ID, nil)
	d.prompt("Show the number of results.")
	d.answer(&answer{text: "The number is above the list.", tokens: tokens(4, 500, 12_200, 90)})
	b.add(d)
}

// fullCopy has two files with the same messages. Nothing says which one was first, so the
// smaller id owns them.
func (b *builder) fullCopy() {
	one, t := b.session("one of two equal files", weatherFolder, "main", 100*time.Hour)
	one.Title = "Which icon set does the kiosk use?"
	t.prompt(one.Title)
	t.answer(&answer{text: "It uses the icons in assets/sky.", tokens: tokens(7, 5_000, 0, 48)})

	two, other := b.session("the other of two equal files", weatherFolder, "main", 100*time.Hour)
	two.Title = one.Title
	owner, copied := one, two
	if two.ID < one.ID {
		owner, copied = two, one
	}
	other.lines = t.lines
	two.Main = Run{Requests: slices.Clone(one.Main.Requests), Steps: slices.Clone(one.Main.Steps)}
	copied.ContinuedFrom = owner.ID
	for i := range copied.Main.Requests {
		copied.Main.Requests[i].Inherited = true
	}
	for i := range copied.Main.Steps {
		copied.Main.Steps[i].Inherited, copied.Main.Steps[i].CountedIn = true, owner.ID
	}
	b.add(t)
	b.add(other)
}

// fork has a session that leaves another one after its first request. Both go on.
func (b *builder) fork() {
	origin, t := b.session("a session that was forked", parserFolder, "main", 60*time.Hour)
	origin.Title = "Write a formatter for tables."
	t.prompt(origin.Title)
	t.answer(&answer{text: "Do you want fixed or flexible columns?", tokens: tokens(8, 7_000, 0, 55)})
	shared := len(t.lines)
	t.prompt("Fixed columns.")
	t.answer(&answer{text: "Fixed columns it is.", tokens: tokens(3, 150, 7_000, 70)})
	b.add(t)

	forked, f := b.session("a fork", parserFolder, "main", 59*time.Hour)
	forked.Title, forked.ContinuedFrom = origin.Title, origin.ID
	f.copyFrom(t, shared, origin.ID, func(r record) {
		r["forkedFrom"] = record{"sessionId": origin.ID, "messageUuid": r["uuid"]}
		r["sessionId"] = forked.ID
	})
	f.prompt("Flexible columns.")
	f.answer(&answer{text: "Flexible columns it is.", tokens: tokens(3, 160, 7_000, 75)})
	b.add(f)
}

func (b *builder) compaction() {
	s, t := b.session("a compaction", parserFolder, "feature/tables", 9*time.Hour)
	s.Title = "Make the parser accept nested tables."
	s.Facts = []string{"compacted"}
	t.prompt(s.Title)
	t.answer(&answer{tokens: tokens(9, 160_000, 0, 900), calls: []call{read(parserFolder+"/table.go", "package quill")}})
	t.compact(168_000)
	t.answer(&answer{text: "Nested tables work.", tokens: tokens(5, 9_000, 0, 140)})
	b.add(t)
}

func (b *builder) unknownRecords() {
	s, t := b.session("records that no reader knows", weatherFolder, "main", 30*time.Hour)
	s.Title = "Say hello."
	t.version = "2.1.180"
	t.prompt(s.Title)
	t.line(record{"type": "sample-future-record", "sessionId": t.sessionID, "value": 1})
	t.line(record{"type": "sample-future-record", "sessionId": t.sessionID, "value": 2})
	t.chained("system", t.clock, record{"subtype": "sample_future_subtype", "content": "", "isMeta": false})
	t.version = newVersion
	t.answer(&answer{
		text: "Hello.", tokens: tokens(4, 3_000, 0, 9),
		extra: []any{record{"type": "sample_future_block", "value": "x"}},
	})
	// An answer without its usage: the step counts, its tokens cannot.
	t.wait(5 * time.Second)
	id := shortIDOf("msg_01", "an answer without usage")
	t.chained("assistant", t.clock, record{"message": record{
		"id": id, "type": "message", "role": "assistant", "model": mainModel,
		"content": []any{record{"type": "text", "text": "Anything else?"}}, "stop_reason": "end_turn", "stop_sequence": nil,
	}})
	s.Main.Steps = append(s.Main.Steps, Step{SourceID: id, Kind: KindAnswer, Name: mainModel, At: t.clock})
	t.endRequest()
	b.answers.Unknown = append(b.answers.Unknown,
		Unknown{Level: "record_type", Name: "sample-future-record", Count: 2},
		Unknown{Level: "subtype", Name: "sample_future_subtype", Count: 1},
		Unknown{Level: "block_type", Name: "sample_future_block", Count: 1},
		Unknown{Level: "missing_field", Name: "message.usage", Count: 1},
	)
	b.add(t)
}

// oldFormats has shapes that earlier versions wrote: all blocks of an answer in one record,
// no entrypoint and no promptId, half of an emoji where a long output was cut, and an image
// inside a prompt.
func (b *builder) oldFormats() {
	s, t := b.session("shapes of an old version", shopFolder, "main", 28*24*time.Hour)
	t.version, s.Version = oldVersion, oldVersion
	s.Title = "What is wrong in this picture?"
	const imageData = "c2FtcGxla2l0LWltYWdlLWRhdGE="
	b.answers.MustNotStore = append(b.answers.MustNotStore, imageData)
	t.prompt(s.Title)
	last := &t.lines[len(t.lines)-1]
	*last = []byte(strings.Replace(string(*last), `"content":"`+s.Title+`"`,
		`"content":[{"type":"text","text":"`+s.Title+`"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"`+imageData+`"}}]`, 1))
	s.Main.Requests[0].PromptID = ""
	t.answer(&answer{
		text: "The price is cut off. I look at the page.", tokens: tokens(700, 6_000, 0, 130), oneRecord: true,
		calls: []call{bash("cat price.html", "SAMPLEKIT-HALF-EMOJI", 20*time.Millisecond)},
	})
	for i, line := range t.lines {
		text := strings.ReplaceAll(string(line), "SAMPLEKIT-HALF-EMOJI", `price \ud83d`)
		text = strings.ReplaceAll(text, `"entrypoint":"cli",`, "")
		if at := strings.Index(text, `"promptId":"`); at >= 0 {
			end := at + len(`"promptId":"`) + len(uuidOf("")) + len(`",`)
			text = text[:at] + text[end:]
		}
		t.lines[i] = []byte(text)
	}
	b.add(t)
}

// halfLine ends in the middle of a record. Advance writes the rest.
func (b *builder) halfLine() {
	s, t := b.session("a line that is half written", shopFolder, "main", 4*time.Minute)
	s.Title = "Rename Basket to Cart."
	t.prompt(s.Title)
	t.answer(&answer{tokens: tokens(6, 4_000, 0, 140), calls: []call{edit(shopFolder+"/basket.go", "Basket", "Cart")}})
	complete := t.bytes()
	before := Run{Requests: slices.Clone(s.Main.Requests), Steps: slices.Clone(s.Main.Steps)}
	t.answer(&answer{text: "Basket is Cart now.", tokens: tokens(3, 100, 4_000, 22)})
	if b.advanced {
		b.add(t)
		return
	}
	s.Main = before
	last := t.lines[len(t.lines)-1]
	b.files = append(b.files, file{path: t.file, data: slices.Concat(complete, last[:len(last)/2])})
}

// rewrittenLonger is one file that Advance writes again with other content and more of it,
// so its size alone looks like new lines at the end.
func (b *builder) rewrittenLonger() {
	s, t := b.session("a file that is written again and grows", weatherFolder, "main", 8*time.Hour)
	s.Title = "Which city does the kiosk show?"
	if b.advanced {
		s.Title = "Which two cities does the kiosk show, and in which order?"
	}
	t.prompt(s.Title)
	t.answer(&answer{text: "It shows Porto.", tokens: tokens(4, 2_000, 0, 18)})
	if b.advanced {
		t.answer(&answer{text: "It shows Porto first and then Bergen.", tokens: tokens(3, 90, 2_000, 26)})
	}
	b.add(t)
}

// rewrittenShorter is one file that Advance writes again: it gets shorter, and a call that
// failed is good in it.
func (b *builder) rewrittenShorter() {
	s, t := b.session("a file that is written again and shrinks", weatherFolder, "main", 6*time.Hour)
	s.Title = "Does the kiosk start?"
	t.prompt(s.Title)
	if b.advanced {
		t.answer(&answer{tokens: tokens(5, 3_000, 0, 45), calls: []call{bash("npm run check", "ok", 3*time.Second)}})
		b.add(t)
		return
	}
	t.answer(&answer{tokens: tokens(5, 3_000, 0, 45), calls: []call{failedBash("npm run check", "port 4000 is in use", 3*time.Second)}})
	t.answer(&answer{text: "Another program has the port.", tokens: tokens(3, 100, 3_000, 33)})
	b.add(t)
}

// oddTextSize is the size of the long line of oddText.
const oddTextSize = 4 << 20

func (b *builder) oddText() {
	s, t := b.session("a long line and a NUL character", parserFolder, "main", 11*time.Hour)
	s.Title = "Print the big table."
	t.prompt(s.Title)
	row := "| quill | 0123456789 | a row of the big table |\n"
	t.answer(&answer{tokens: tokens(5, 3_000, 0, 60), calls: []call{
		bash("cat big-table.txt", strings.Repeat(row, oddTextSize/len(row)+1), 700*time.Millisecond),
		bash("head -c 8 cache.bin", "QUIL\x00\x01\x02", 10*time.Millisecond),
	}})
	// A line that is not JSON, as after a crash. The next record starts on its own line.
	t.lines = append(t.lines, []byte("{\"type\":\"user\",\"mess\n"))
	b.answers.Skipped++
	t.answer(&answer{text: "The table has one column.", tokens: tokens(3, 900, 3_000, 15)})
	b.add(t)
}

func (b *builder) privateData() {
	s, t := b.session("a key, an account and private names", shopFolder, "main", 13*time.Hour)
	s.Title = "Check the payment settings."
	// The parts are joined here, so that no scanner takes this file for a leak.
	key := "sk" + "_live_" + shortIDOf("", "a made-up payment key")
	token := "ghp" + "_" + strings.ReplaceAll(uuidOf("a made-up token"), "-", "") + "abcd"
	account := uuidOf("a made-up account")
	b.answers.MustNotStore = append(b.answers.MustNotStore, key, token, account)
	b.answers.MustNotReport = append(b.answers.MustNotReport, "customer-harbor-bakery", "plan-for-the-merger")
	t.prompt(s.Title)
	t.line(record{"type": "sample-account-record", "sessionId": t.sessionID, "accountUuid": account})
	b.answers.Unknown = append(b.answers.Unknown, Unknown{Level: "record_type", Name: "sample-account-record", Count: 1})
	t.answer(&answer{text: "The key is set.", tokens: tokens(6, 3_500, 0, 75), calls: []call{
		bash("cat .env", "PAYMENT_KEY="+key+"\nREGION=north", 10*time.Millisecond),
		bash("git remote -v", fmt.Sprintf("origin https://%s@example.com/tidepool.git (fetch)", token), 10*time.Millisecond),
		{
			name: "mcp__notes__save", result: "saved", took: 90 * time.Millisecond,
			input: record{"fields": record{"customer-harbor-bakery": "open", "plan-for-the-merger": "later"}},
		},
	}})
	b.add(t)
}

func (b *builder) extensions() {
	s, t := b.session("skills and servers, used and not used", shopFolder, "main", 7*time.Hour)
	s.Title = "Write the release notes with the skill."
	t.prompt(s.Title)
	listing := "- release-notes: Write release notes from the commits\n- pdf-forms: Fill in PDF forms\n- sql-review: Review a migration"
	t.chained("attachment", t.clock, record{"attachment": record{
		"type": "skill_listing", "content": listing, "skillCount": 3, "isInitial": true,
	}})
	t.chained("attachment", t.clock, record{"attachment": record{
		"type":       "deferred_tools_delta",
		"addedNames": []string{"mcp__tracker__get_issue", "mcp__tracker__list_issues", "mcp__calendar__list_events"},
	}})
	t.answer(&answer{tokens: tokens(7, 6_000, 0, 85), calls: []call{{
		name: "Skill", input: record{"skill": "release-notes"}, result: "Launching skill: release-notes",
		took: 20 * time.Millisecond, details: record{"success": true, "commandName": "release-notes"},
	}}})
	t.note("Base directory for this skill: /home/dev/.claude/skills/release-notes", record{"isMeta": true})
	t.answer(&answer{tokens: tokens(3, 900, 6_000, 95), calls: []call{
		{name: "mcp__tracker__get_issue", input: record{"id": 12}, result: "Issue 12: search ignores case", took: 400 * time.Millisecond},
		{name: "mcp__tracker__get_issue", input: record{"id": 14}, result: "Issue 14: result count", took: 350 * time.Millisecond},
	}})
	t.answer(&answer{text: "The notes are in CHANGES.md.", tokens: tokens(3, 300, 6_900, 38)})
	// The person can start a skill with its name, and the model then gets it without a call.
	t.prompt("<command-message>sql-review</command-message>\n<command-name>/sql-review</command-name>\n<command-args>the last migration</command-args>")
	t.run.Requests[len(t.run.Requests)-1].Prompt = "/sql-review the last migration"
	t.note("Base directory for this skill: /home/dev/.claude/skills/sql-review", record{"isMeta": true})
	t.answer(&answer{text: "The migration is safe.", tokens: tokens(4, 700, 7_200, 22)})
	// After a compaction the agent lists the skills that it used. That is no second use, but the
	// only sign of a skill that came in another way.
	t.chained("attachment", t.clock, record{"attachment": record{
		"type": "invoked_skills",
		"skills": []any{
			record{"name": "release-notes", "path": "/home/dev/.claude/skills/release-notes/SKILL.md", "content": "Group the commits."},
			record{"name": "sql-review", "path": "/home/dev/.claude/skills/sql-review/SKILL.md", "content": "Look for locks."},
			record{"name": "tests-first", "path": "/home/dev/.claude/skills/tests-first/SKILL.md", "content": "Write a test."},
		},
	}})
	b.add(t)
	b.answers.Extensions = []Extension{
		{Kind: "mcp_server", Name: "calendar", ListedSessions: 1},
		{Kind: "mcp_server", Name: "notes", UsedSessions: 1, Uses: 1},
		{Kind: "mcp_server", Name: "tracker", ListedSessions: 1, UsedSessions: 1, Uses: 2},
		{Kind: "skill", Name: "pdf-forms", ListedSessions: 1},
		{Kind: "skill", Name: "release-notes", ListedSessions: 1, UsedSessions: 1, Uses: 1},
		{Kind: "skill", Name: "sql-review", ListedSessions: 1, UsedSessions: 1, Uses: 1},
		{Kind: "skill", Name: "tests-first", ListedSessions: 1, UsedSessions: 1, Uses: 1},
	}
}
