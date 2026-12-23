package antigravity

import (
	"bufio"
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

// step is a line of a transcript. The thinking of the model is not in it, so it is never kept.
type step struct {
	Index     int        `json:"step_index"`
	Source    string     `json:"source"`
	Type      string     `json:"type"`
	Status    string     `json:"status"`
	CreatedAt string     `json:"created_at"`
	Content   string     `json:"content"`
	Error     string     `json:"error"`
	ExitCode  *int       `json:"exit_code"`
	Model     string     `json:"model"`
	Calls     []toolCall `json:"tool_calls"`
	// Only newer versions have these, and not in every line.
	Input     int64 `json:"input_tokens"`
	CacheRead int64 `json:"cache_read_tokens"`
	Output    int64 `json:"output_tokens"`
}

type toolCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

const (
	userInput  = "USER_INPUT"
	response   = "PLANNER_RESPONSE"
	checkpoint = "CHECKPOINT"
)

// Of the types of steps that the reader knows, results are those that a tool wrote. The others say
// something about the conversation.
var (
	results = map[string]bool{
		"GENERIC": true, "RUN_COMMAND": true, "VIEW_FILE": true, "LIST_DIRECTORY": true, "GREP_SEARCH": true,
		"CODE_ACTION": true, "READ_URL_CONTENT": true, "SEARCH_WEB": true, "ASK_QUESTION": true,
	}
	others = map[string]bool{
		userInput: true, response: true, checkpoint: true, "SYSTEM_MESSAGE": true, "EPHEMERAL_MESSAGE": true,
		"ERROR_MESSAGE": true, "CONVERSATION_HISTORY": true, "KNOWLEDGE_ARTIFACTS": true,
	}
)

// maxLine is the longest line that is read. A longer one counts as skipped.
const maxLine = 64 << 20

// read reads a conversation from its files.
func (c *conversation) read() (*whole.Session, error) {
	out := &whole.Session{Title: c.about.title}
	steps, err := readTranscript(c.transcript.Path, out)
	if err != nil {
		return nil, err
	}
	used, err := readUsage(c.database.Path)
	if err != nil {
		return nil, err
	}
	convert(out, steps, used)
	out.Folder = c.folder(steps)
	return out, nil
}

// readTranscript returns the steps in their order. A step that is there more than once counts as its last line.
func readTranscript(name string, out *whole.Session) ([]step, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	byIndex := map[int]step{}
	lines := bufio.NewReaderSize(file, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) { // The agent has not written the rest of the last line yet.
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read a transcript of Antigravity: %w", err)
		}
		var s step
		if len(line) > maxLine || !decode(line, &s, out) {
			out.Skipped++
			continue
		}
		out.Records++
		if !results[s.Type] && !others[s.Type] {
			out.Unknown(agentlog.RecordType, s.Type)
			continue
		}
		out.Known++
		byIndex[s.Index] = s
	}
	steps := make([]step, 0, len(byIndex))
	for index := range byIndex {
		steps = append(steps, byIndex[index])
	}
	slices.SortFunc(steps, func(a, b step) int { return a.Index - b.Index })
	return steps, nil
}

// decode reads a line. A field of another type stays empty.
func decode(line []byte, s *step, out *whole.Session) bool {
	err := json.Unmarshal(line, s)
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) && wrongType.Field != "" {
		out.Unknown(agentlog.MissingField, wrongType.Field)
		return true
	}
	return err == nil
}

// usage has the answers of the model as the database counts them.
type usage struct {
	rows []counts
	// answers are the indexes of the steps that are answers, in their order.
	answers []int
}

type counts struct {
	model  string
	tokens agentlog.Tokens
}

// answerStep is the number that the database has for a PLANNER_RESPONSE.
const answerStep = 15

// readUsage reads the tokens and the model of each answer. Without a database there are none.
func readUsage(name string) (used usage, err error) {
	if name == "" {
		return used, nil
	}
	db, err := whole.OpenDatabase(name)
	if errors.Is(err, os.ErrNotExist) {
		return used, nil
	}
	if err != nil {
		return used, err
	}
	defer db.Close()
	for table, columns := range map[string][]string{"steps": {"idx", "step_type"}, "gen_metadata": {"idx", "data"}} {
		if ok, err := db.Has(table, columns...); !ok || err != nil {
			return used, err
		}
	}
	err = errors.Join(
		db.Each(func(rows *sql.Rows) error {
			var index int
			err := rows.Scan(&index)
			used.answers = append(used.answers, index)
			return err
		}, `SELECT idx FROM steps WHERE step_type = ? ORDER BY idx`, answerStep),
		db.Each(func(rows *sql.Rows) error {
			var data []byte
			if err := rows.Scan(&data); err != nil {
				return err
			}
			used.rows = append(used.rows, countsOf(data))
			return nil
		}, `SELECT data FROM gen_metadata ORDER BY idx`),
	)
	if err != nil {
		return used, fmt.Errorf("read the tokens of a conversation of Antigravity: %w", err)
	}
	return used, nil
}

// The numbers of the fields were found by comparing them with the transcripts that have the same counts.
const (
	fieldAnswer    = 1
	fieldUsage     = 4
	fieldModel     = 19
	fieldInput     = 2
	fieldOutput    = 3
	fieldCacheRead = 5
)

// countsOf reads a row about an answer. It has no tokens when the row does not have both counts, as after
// a change of the format.
func countsOf(data []byte) (c counts) {
	about, ok := inner(data, fieldAnswer)
	if !ok {
		return c
	}
	if model, ok := inner(about, fieldModel); ok && isModel.Match(model) {
		c.model = string(model)
	}
	message, ok := inner(about, fieldUsage)
	if !ok {
		return c
	}
	input, hasInput := number(message, fieldInput)
	output, hasOutput := number(message, fieldOutput)
	if !hasInput || !hasOutput {
		return c
	}
	cached, _ := number(message, fieldCacheRead) // It is not there when it is 0.
	c.tokens = agentlog.Tokens{Input: input, CacheRead: cached, Output: output}
	return c
}

var isModel = regexp.MustCompile(`^[\w./:-]{1,100}$`)

// perAnswer returns the counts of each answer, by the index of its step. The rows say nothing about their
// steps, so they are only taken when there is one for each answer. Otherwise all counts are with the last
// answer: the sum of the conversation is right, and nothing says what a single answer used.
func (u *usage) perAnswer(steps []step) map[int]counts {
	found := make(map[int]counts, len(u.rows))
	if len(u.rows) == len(u.answers) {
		for i, index := range u.answers {
			found[index] = u.rows[i]
		}
		return found
	}
	last := -1
	for i := range steps {
		if steps[i].Type == response {
			last = steps[i].Index
		}
	}
	var sum counts
	for _, row := range u.rows {
		sum.model = cmp.Or(row.model, sum.model)
		sum.tokens = sum.tokens.Add(row.tokens)
	}
	found[last] = sum
	return found
}

func convert(out *whole.Session, steps []step, used usage) {
	counted := used.perAnswer(steps)
	model := ""
	for i := range steps {
		s := &steps[i]
		at := timeOf(s.CreatedAt)
		id := strconv.Itoa(s.Index)
		switch s.Type {
		case userInput:
			if text := request(s.Content); text != "" {
				out.Add(whole.Event{Prompt: &whole.Prompt{ID: id, At: at, Typed: s.Source == "USER_EXPLICIT", Text: text}})
			}
		case checkpoint:
			out.Add(whole.Event{Compaction: &whole.Compaction{ID: id, Trigger: "auto", At: at}})
		case response:
			c, ok := counted[s.Index]
			if !ok || c.tokens == (agentlog.Tokens{}) {
				c.tokens = agentlog.Tokens{Input: s.Input, CacheRead: s.CacheRead, Output: s.Output}
			}
			model = cmp.Or(c.model, s.Model, model, "unknown")
			text := s.Content
			if s.Status == "ERROR" {
				text = cmp.Or(text, s.Error)
			}
			out.Add(whole.Event{Answer: &whole.Answer{ID: id, Model: model, Start: at, Tokens: c.tokens, Text: strings.TrimSpace(text)}})
			addCalls(out, s, at, resultsAfter(steps[i+1:]))
		}
	}
}

// resultsAfter returns the results that come before the next answer or prompt.
func resultsAfter(steps []step) (found []*step) {
	for i := range steps {
		s := &steps[i]
		if s.Type == response || s.Type == userInput {
			break
		}
		if results[s.Type] {
			found = append(found, s)
		}
	}
	return found
}

// addCalls adds the calls of an answer. They have no id, and the results come in their order. When there
// are more or fewer of them, nothing says which result is that of which call.
func addCalls(out *whole.Session, answer *step, at time.Time, after []*step) {
	for i := range answer.Calls {
		c := &answer.Calls[i]
		call := &whole.Call{
			ID: fmt.Sprintf("%d/%d", answer.Index, i+1), Answer: strconv.Itoa(answer.Index), Name: c.Name,
			Input: string(c.Args), Title: whole.TitleOf(c.Args), Start: at,
		}
		c.describe(call)
		if len(after) == len(answer.Calls) {
			after[i].finish(call)
		}
		out.Add(whole.Event{Call: call})
	}
}

// arguments are those that say what a call did.
type arguments struct {
	CommandLine  string          `json:"CommandLine"`
	Cwd          string          `json:"Cwd"`
	AbsolutePath string          `json:"AbsolutePath"`
	TargetFile   string          `json:"TargetFile"`
	ServerName   string          `json:"ServerName"`
	ToolName     string          `json:"ToolName"`
	Arguments    json.RawMessage `json:"Arguments"`
}

func (c *toolCall) arguments() (in arguments) {
	_ = json.Unmarshal(c.Args, &in) // A field of another type stays empty.
	return in
}

func (c *toolCall) describe(call *whole.Call) {
	in := c.arguments()
	switch c.Name {
	case "run_command":
		call.Command(in.CommandLine, in.Cwd)
	case "view_file", "read_file":
		call.Reads = []string{in.AbsolutePath}
	case "write_to_file", "replace_file_content", "multi_replace_file_content":
		call.Changes = []string{in.TargetFile}
	case "call_mcp_tool":
		if in.ServerName != "" {
			call.Name = "mcp__" + in.ServerName + "__" + in.ToolName
			call.Input, call.Title = string(in.Arguments), whole.TitleOf(in.Arguments)
		}
	}
}

var (
	// header is before what a tool printed: when it ran, and for a command how it ended.
	header    = regexp.MustCompile(`^\s*(?:(Created|Completed) At: *(\S+)[^\n]*(?:\n|$)\s*)`)
	exited    = regexp.MustCompile(`(?m)^\s*(?:The c|C)ommand exited with code (-?\d+)`)
	cutOutput = regexp.MustCompile(`<truncated \d+ [\w ]*>`)
	refused   = regexp.MustCompile(`(?i)\buser (?:has )?(?:denied|rejected|declined)\b`)
	cancelled = regexp.MustCompile(`(?i)\b(?:cancell?ed|interrupted) by (?:the )?user\b|\buser (?:has )?cancell?ed\b`)
)

const outputStarts = "Output:"

// finish adds the result to a call.
func (s *step) finish(call *whole.Call) {
	text := s.Content
	var completed time.Time
	for {
		line := header.FindStringSubmatch(text)
		if line == nil {
			break
		}
		if at := timeOf(line[2]); !at.IsZero() && line[1] == "Completed" {
			completed = at
		} else if !at.IsZero() {
			call.Start = at
		}
		text = text[len(line[0]):]
	}
	if s.Status == "RUNNING" {
		call.Output = text
		return
	}
	call.End = cmp.Or(completed, timeOf(s.CreatedAt), call.Start)
	call.Output = cmp.Or(text, s.Error)
	call.Cut = cutOutput.MatchString(text)
	exit := s.ExitCode
	if call.IsCommand {
		// The output can have the same words as the sentence before it.
		before, printed, ok := strings.Cut(text, outputStarts)
		if ok {
			call.Output = strings.TrimPrefix(strings.TrimLeft(printed, " "), "\n")
		}
		if code := exited.FindStringSubmatch(before); exit == nil && code != nil {
			if n, err := strconv.Atoi(code[1]); err == nil {
				exit = &n
			}
		}
	}
	switch problem := s.Error; {
	case refused.MatchString(problem):
		call.Mark = agentlog.Denied
	case cancelled.MatchString(problem):
		call.Mark = agentlog.Interrupted
	case exit != nil && *exit != 0:
		call.Mark = agentlog.Failed
	case exit != nil:
		call.Mark = agentlog.OK
	case call.IsCommand: // It went on in the background, or somebody stopped it.
		call.Mark = agentlog.NoResult
	case s.Status == "ERROR":
		call.Mark = agentlog.Failed
	default:
		call.Mark = agentlog.OK
	}
	if call.IsCommand {
		call.ExitCode = exit
	}
}

// request returns what the user wrote, without what Antigravity adds to it.
func request(content string) string {
	const start, end = "<USER_REQUEST>", "</USER_REQUEST>"
	if _, rest, ok := strings.Cut(content, start); ok {
		content = rest
		if at := strings.LastIndex(content, end); at >= 0 {
			content = content[:at]
		}
	} else {
		content, _, _ = strings.Cut(content, "<ADDITIONAL_METADATA>")
	}
	return strings.TrimSpace(content)
}

func timeOf(text string) time.Time {
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return time.Time{}
	}
	return at.UTC()
}

// folder returns the folder of the conversation: the one that the list has, and of several the one in which
// most commands ran.
func (c *conversation) folder(steps []step) string {
	if len(c.about.folders) == 1 {
		return c.about.folders[0]
	}
	ran := map[string]int{}
	best := ""
	for i := range steps {
		for j := range steps[i].Calls {
			to := steps[i].Calls[j].arguments().Cwd
			if to == "" || len(c.about.folders) > 0 && !slices.Contains(c.about.folders, to) {
				continue
			}
			if ran[to]++; best == "" || ran[to] > ran[best] {
				best = to
			}
		}
	}
	if best == "" && len(c.about.folders) > 0 {
		return c.about.folders[0]
	}
	return best
}
