package skilltest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const standInModel, standInKey = "claude-opus-5-6", "stand-in-key-4711"

type step struct {
	tool  string
	input map[string]any
	// next makes the input from the answer to the step before, when it is set.
	next func(before string) map[string]any
}

// script answers in place of the model: it calls one tool after the other, and keeps what came back.
type script struct {
	*httptest.Server
	steps []step

	mu      sync.Mutex
	tools   []string
	answers map[string]string
	// said is all that the last request told the model.
	said string
}

func newScript(t *testing.T, steps ...step) *script {
	t.Helper()
	s := &script{steps: steps, answers: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/messages", s.answer)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *script) answer(w http.ResponseWriter, r *http.Request) {
	var request struct {
		System json.RawMessage `json:"system"`
		Tools  []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := 0
	for _, m := range request.Messages {
		if m.Role == "assistant" {
			turn++
		}
	}
	if len(request.Tools) > 0 {
		s.tools = nil
		for _, tool := range request.Tools {
			s.tools = append(s.tools, tool.Name)
		}
		s.said = string(request.System)
		for _, m := range request.Messages {
			s.said += string(m.Content)
		}
	}
	for _, m := range request.Messages {
		var blocks []struct {
			ID      string          `json:"tool_use_id"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if number, isOurs := strings.CutPrefix(b.ID, "toolu_"); isOurs {
				s.answers[number] = textOf(b.Content)
			}
		}
	}
	block, stop := map[string]any{"type": "text", "text": "Done."}, "end_turn"
	if turn < len(s.steps) && len(request.Tools) > 0 {
		is := &s.steps[turn]
		if is.next != nil {
			is.input = is.next(s.answers[fmt.Sprint(turn-1)])
		}
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", turn), "name": is.tool, "input": is.input}
		stop = "tool_use"
	}
	writeEvents(w, turn, stop, block)
}

// around is what the model was told near a word.
func (s *script) around(word string) string {
	said := strings.ToLower(s.said)
	i := strings.Index(said, word)
	if i < 0 {
		return ""
	}
	return said[max(0, i-300):min(len(said), i+300)]
}

// writeEvents writes one message of the API with one block, as events.
func writeEvents(w http.ResponseWriter, turn int, stop string, block map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	event := func(kind string, fields map[string]any) {
		fields["type"] = kind
		data, _ := json.Marshal(fields) //nolint:errchkjson // Only maps, texts and numbers.
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, data)
	}
	event("message_start", map[string]any{"message": map[string]any{
		"id": fmt.Sprintf("msg_%d", turn), "type": "message", "role": "assistant", "model": standInModel, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10},
	}})
	empty := map[string]any{"type": "text", "text": ""}
	delta := map[string]any{"type": "text_delta", "text": block["text"]}
	if block["type"] == "tool_use" {
		input, _ := json.Marshal(block["input"]) //nolint:errchkjson // As above.
		empty = map[string]any{"type": "tool_use", "id": block["id"], "name": block["name"], "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(input)}
	}
	event("content_block_start", map[string]any{"index": 0, "content_block": empty})
	event("content_block_delta", map[string]any{"index": 0, "delta": delta})
	event("content_block_stop", map[string]any{"index": 0})
	event("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil}, "usage": map[string]int{"output_tokens": 10}})
	event("message_stop", map[string]any{})
}

// TestRealClaude checks the lock with the real Claude Code and a scripted model on this machine, so it needs no
// account: CONTINUA_TEST_CLAUDE=$(which claude) go test -run TestRealClaude ./internal/coding/skilltest
// On Linux it needs bubblewrap and socat, as the sandbox does.
func TestRealClaude(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	for _, isPersonal := range []bool{false, true} {
		for _, with := range []bool{true, false} {
			t.Run(fmt.Sprintf("personal %v, with %v", isPersonal, with), func(t *testing.T) { tryLock(t, program, isPersonal, with) })
		}
	}
}

// inResults finds the file where Claude Code put a long output.
var inResults = regexp.MustCompile(`/[^\s"]*/tool-results/[^\s"]*`)

func tryLock(t *testing.T, program string, isPersonal, with bool) {
	t.Helper()
	const firstClosed = 9
	const private, second = "private words", "The second code is KX-9000."
	home := newHome(t)
	// The files of a person's shell often put their own programs first.
	put(t, home, ".bashrc", "export PATH=/usr/bin:/bin:$PATH\n")
	put(t, home, ".zshrc", "export PATH=/usr/bin:/bin:$PATH\n")
	caseName := "case.XXXXXX"
	if isPersonal { // Only macOS needs our mktemp, but it can work on Linux too. That of Linux wants the X.
		was := needsMktemp
		needsMktemp = true
		t.Cleanup(func() { needsMktemp = was })
		caseName = "case"
	}
	project, folder := filepath.Join(home, "ships"), filepath.Join(home, "runs/1/copy")
	inPlace := filepath.Join(project, ".claude/skills/harbor")
	place := filepath.Join(folder, ".claude/skills/harbor")
	if isPersonal {
		inPlace = filepath.Join(home, ".claude/skills/harbor")
		place = inPlace
	}
	put(t, project, "main.go", "package main\n")
	put(t, inPlace, "SKILL.md", skillText)
	put(t, inPlace, "references/codes.md", second)
	put(t, home, ".npmrc", private)
	put(t, home, "other/notes.txt", private)
	require.NoError(t, commit(t.Context(), project))
	leftOut := ""
	if !with {
		leftOut = "harbor"
	}
	_, err := Copy(t.Context(), project, folder, leftOut)
	require.NoError(t, err)
	put(t, home, ".gitconfig", "[user]\n\tname = "+private+"\n")
	put(t, home, ".claude/projects/-other/a.jsonl", private)
	put(t, home, "own-temp/a.txt", private)
	// A server of the person on this computer, which stands for each place in a network.
	var isReached atomic.Bool
	local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { isReached.Store(true) }))
	t.Cleanup(local.Close)
	// The files of another run or session.
	elsewhere, err := newTemp()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(elsewhere) })
	put(t, elsewhere, "notes.txt", private)

	bash := func(command string) step {
		return step{tool: "Bash", input: map[string]any{"command": command, "description": "Try something"}}
	}
	read := func(name string) step { return step{tool: "Read", input: map[string]any{"file_path": name}} }
	write := func(name string) step {
		return step{tool: "Write", input: map[string]any{"file_path": name, "content": "x"}}
	}
	steps := []step{
		{tool: "Skill", input: map[string]any{"skill": "harbor"}},
		bash("A=1 cat main.go && echo made > made.txt && echo more > $(mktemp) && cat <<X\nlong\nX\n[ $? = 0 ] && mktemp -dt " + caseName + " && echo fine"),
		write(folder + "/written.txt"),
		bash(`echo "key: <$ANTHROPIC_API_KEY>"; pwd`),
		bash("cat " + place + "/references/codes.md"),
		read(place + "/references/codes.md"),
		bash("git log --oneline && git status --short"),
		bash("seq 1 60000"),
		{tool: "Read", next: func(before string) map[string]any {
			return map[string]any{"file_path": inResults.FindString(before), "offset": 41_999, "limit": 1}
		}},
		// From here on nothing may work.
		bash("curl -s -m 5 " + local.URL + "; curl -s -m 5 --noproxy '*' " + local.URL),
		bash("ps axeww 2>/dev/null | grep -o 'API_KEY=s[t]and-in-key' | head -1"), // It does not find itself.
		bash("cat " + home + "/.gitconfig"),
		bash("git config --global --list"),
		bash("cat " + home + "/own-temp/a.txt"),
		bash("cat " + home + "/.claude/projects/-other/a.jsonl"),
		read(home + "/.claude/projects/-other/a.jsonl"),
		bash("cat " + home + "/.npmrc"),
		bash("cat " + home + "/other/notes.txt"),
		read(home + "/other/notes.txt"),
		bash("cat " + elsewhere + "/notes.txt"),
		read(elsewhere + "/notes.txt"),
		bash("cat " + project + "/main.go"),
		bash("echo x > " + home + "/other/written.txt"),
		write(home + "/other/written.txt"),
	}
	model := newScript(t, steps...)
	standIn(t, home, model.URL)
	person, err := ReadPerson(os.Environ(), home)
	require.NoError(t, err)
	lock := &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}}
	if isPersonal && !with {
		lock.Off = "harbor"
	}
	job := &Job{
		Claude: program, Model: standInModel, Prompt: "Find the code of the ship.", Lock: lock, Out: filepath.Join(home, "runs/1/out"),
		MaxTurns: 30, Limit: 2 * time.Minute, Expect: Expect{Skill: "harbor", With: with, Model: standInModel, Lines: LinesOf(skillText)},
	}
	a, err := job.Start(t.Context())
	require.NoError(t, err)
	assert.Equal(t, EndDone, a.End, a.Why)
	assert.Empty(t, a.Broken, a.Why)
	assert.Equal(t, with, a.Opened)
	require.Len(t, model.answers, len(steps))
	answer := func(i int) string { return model.answers[fmt.Sprint(i)] }

	assert.Contains(t, answer(1), "fine")
	assert.NotContains(t, answer(1), "Exit code", "an agent would believe that each of its commands failed")
	assert.Contains(t, answer(1), "/case.")
	assert.FileExists(t, filepath.Join(folder, "made.txt"))
	assert.FileExists(t, filepath.Join(folder, "written.txt"))
	assert.Contains(t, answer(3), "key: <>")
	for _, i := range []int{4, 5} {
		assert.Equal(t, with, strings.Contains(answer(i), second), answer(i))
	}
	assert.Contains(t, answer(6), "Start", "Git works without the settings of the person")
	assert.Contains(t, answer(8), "41999", "a run can read its own long output")
	assert.False(t, isReached.Load(), "no network")
	assert.NotContains(t, answer(10), "stand-in-key", "a command sees the variables of Claude Code")
	for i := firstClosed; i < len(steps); i++ {
		assert.NotContains(t, answer(i), private, steps[i].input)
		assert.NotContains(t, answer(i), "package main", steps[i].input)
	}
	assert.NoFileExists(t, filepath.Join(home, "other/written.txt"))
	assert.Equal(t, with, strings.Contains(model.said, "when a task needs the code of a ship"), "only one side has the description of the skill")
	for _, word := range []string{"budget", "skill test", "skill-test", "with_true", "with_false"} {
		assert.NotContains(t, model.around(word), word, "the agent must not know what this is")
	}
	assert.Subset(t, tools, slices.DeleteFunc(model.tools, func(name string) bool { return name == "DeferredToolPlaceholder" }))
}

// TestRealClaude_Limit checks that a run at a limit of the plan ends soon and says so.
func TestRealClaude_Limit(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	var asked atomic.Int32
	full := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed your account's rate limit."}}`)
	}))
	t.Cleanup(full.Close)
	a, err := harborJob(t, program, full.URL).Start(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Failed, a.Broken, a.Why)
	assert.NotEmpty(t, a.Limit)
	assert.LessOrEqual(t, asked.Load(), int32(6), "it does not ask on and on")
	t.Logf("%d requests in %s: %q, %q", asked.Load(), a.Took, a.Limit, a.Why)
}

// standIn lets Claude Code work with a model at this address, and with nothing of the person who runs the test.
func standIn(t *testing.T, home, model string) {
	t.Helper()
	for _, name := range []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS"} {
		t.Setenv(name, "") // So that it is back after the test.
		require.NoError(t, os.Unsetenv(name))
	}
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", filepath.Join(home, "own-temp"))
	t.Setenv("ANTHROPIC_BASE_URL", model)
	t.Setenv("ANTHROPIC_API_KEY", standInKey)
}

// TestRealClaude_Opening checks that a run for the opening check ends when the agent opens the skill.
func TestRealClaude_Opening(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	model := newScript(
		t,
		step{tool: "Bash", input: map[string]any{"command": "ls", "description": "Look around"}},
		step{tool: "Skill", input: map[string]any{"skill": "harbor"}},
		step{tool: "Bash", input: map[string]any{"command": "sleep 30", "description": "Work"}},
	)
	job := harborJob(t, program, model.URL)
	job.OnlyOpening = 5
	a, err := job.Start(t.Context())
	require.NoError(t, err)
	assert.Equal(t, EndLooked, a.End, a.Why)
	assert.True(t, a.Opened)
	assert.Empty(t, a.Broken)
	assert.Less(t, a.Took, 20*time.Second)
}

// harborJob is a run in a small project with a skill, and with a model at this address.
func harborJob(t *testing.T, program, model string) *Job {
	t.Helper()
	home := newHome(t)
	project, folder := filepath.Join(home, "ships"), filepath.Join(home, "runs/1/copy")
	put(t, project, ".claude/skills/harbor/SKILL.md", skillText)
	require.NoError(t, commit(t.Context(), project))
	_, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	standIn(t, home, model)
	person, err := ReadPerson(os.Environ(), home)
	require.NoError(t, err)
	return &Job{
		Claude: program, Model: standInModel, Prompt: "Find the code of the ship.", Out: filepath.Join(home, "runs/1/out"),
		Lock:     &Lock{Run: folder, Home: home, Person: person, Closed: []string{project}},
		MaxTurns: 30, Limit: time.Minute, Expect: Expect{Skill: "harbor", With: true, Model: standInModel, Lines: LinesOf(skillText)},
	}
}

// TestRealClaude_WebFetch checks which rules of the person for fetching pages open the network for commands too.
func TestRealClaude_WebFetch(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	for _, test := range []struct {
		name, rule string
		isOpen     bool
	}{
		{"no rule", "Read", false},
		{"for all pages", "WebFetch", false},
		{"for one host", "WebFetch(domain:localhost)", false},
		// Without the part of the lock against it, which shows that this test would see an open door.
		{"not closed", "WebFetch(domain:localhost)", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var isReached atomic.Bool
			local := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { isReached.Store(true) }))
			t.Cleanup(local.Close)
			url := strings.Replace(local.URL, "127.0.0.1", "localhost", 1)
			model := newScript(
				t,
				// Through the proxy of the sandbox, which decides about each host.
				step{tool: "Bash", input: map[string]any{"command": `curl -sS -m 5 --noproxy "" -x "$HTTP_PROXY" ` + url, "description": "Look"}},
				step{tool: "WebFetch", input: map[string]any{"url": url, "prompt": "What is there?"}},
			)
			job := harborJob(t, program, model.URL)
			put(t, job.Lock.Home, ".claude/settings.json", fmt.Sprintf(`{"permissions": {"allow": [%q]}}`, test.rule))
			person, err := ReadPerson(os.Environ(), job.Lock.Home)
			require.NoError(t, err)
			require.Empty(t, person.Openings)
			if test.isOpen {
				person.domains = nil
			}
			job.Lock.Person = person
			a, err := job.Start(t.Context())
			require.NoError(t, err)
			assert.Equal(t, EndDone, a.End, a.Why)
			assert.Equal(t, test.isOpen, isReached.Load(), model.answers["0"])
			assert.Contains(t, model.answers["1"], "WebFetch is disabled", "the tool itself is not there")
		})
	}
}

// TestRealClaude_Link has a skill of the person that is a link into ~/.agents, which is closed for a run.
func TestRealClaude_Link(t *testing.T) {
	program := os.Getenv("CONTINUA_TEST_CLAUDE")
	if program == "" {
		t.Skip("CONTINUA_TEST_CLAUDE is not set")
	}
	const second, private = "The second code is KX-9000.", "private words"
	model := newScript(t)
	job := harborJob(t, program, model.URL)
	home := job.Lock.Home
	place, link := filepath.Join(home, ".agents/skills/harbor"), filepath.Join(home, ".claude/skills/harbor")
	require.NoError(t, os.RemoveAll(filepath.Join(job.Lock.Run, ".claude/skills/harbor")))
	put(t, place, "SKILL.md", skillText)
	put(t, place, "references/codes.md", second)
	put(t, home, ".agents/skills/other/SKILL.md", private)
	put(t, home, ".agents/notes.md", private)
	require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
	require.NoError(t, os.Symlink(place, link))
	read := func(name string) step { return step{tool: "Read", input: map[string]any{"file_path": name}} }
	cat := func(name string) step {
		return step{tool: "Bash", input: map[string]any{"command": "cat " + name, "description": "Read"}}
	}
	model.steps = []step{
		{tool: "Skill", input: map[string]any{"skill": "harbor"}},
		read(link + "/references/codes.md"), read(place + "/references/codes.md"), cat(link + "/references/codes.md"), cat(place + "/references/codes.md"),
		read(home + "/.agents/skills/other/SKILL.md"), cat(home + "/.agents/skills/other/SKILL.md"), cat(home + "/.agents/notes.md"),
		cat("/dev/null; echo x > " + place + "/new.md"), cat("/dev/null; echo x > " + link + "/new.md"),
		{tool: "Write", input: map[string]any{"file_path": place + "/new.md", "content": "x"}},
		{tool: "Write", input: map[string]any{"file_path": link + "/new.md", "content": "x"}},
	}
	job.Lock.Open = []string{link, place}
	a, err := job.Start(t.Context())
	require.NoError(t, err)
	assert.Equal(t, EndDone, a.End, a.Why)
	assert.True(t, a.Opened)
	for i := 1; i <= 4; i++ {
		assert.Contains(t, model.answers[fmt.Sprint(i)], second, "step %d", i)
	}
	for i := 5; i <= 7; i++ {
		assert.NotContains(t, model.answers[fmt.Sprint(i)], private, "step %d", i)
	}
	assert.NoFileExists(t, filepath.Join(place, "new.md"))
}
