package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// toyTools are the tools of the toy MCP server. The spaces and escapes are there for the
// byte-identity test.
const toyTools = `{ "tools": [` +
	`{"name":"read_file","description":"Read a text file — all of it.","inputSchema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]},"annotations":{"readOnlyHint":true}}, ` +
	`{"name":"append_line","description":"Append one line to a text file.","inputSchema":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"string"}},"required":["path","line"]}}, ` +
	`{"name":"undo_line","inputSchema":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"string"}},"required":["path","line"]}}, ` +
	`{"name":"ask","inputSchema":{"type":"object"}}] }`

// toyMCPServer is a stdio MCP server with an external effect that a test can count: the
// lines of a file. It needs no initialize, so it serves 2025-11-25 and 2026-07-28. It
// answers each tools/call in the background, and runs until its input ends and each call
// has its answer. With --stay it does not end then, as some servers do.
func toyMCPServer() {
	flags := flag.NewFlagSet("toy", flag.ExitOnError)
	record := flags.String("record", "", "file that gets each line of the input as it came")
	exitCode := flags.Int("exit", 0, "exit code")
	flags.String("api-key", "", "a secret that the toy does not use")
	stay := flags.String("stay", "", "file that gets the process id of a toy that only a signal ends")
	_ = flags.Parse(os.Args[1:])
	if *stay != "" {
		appendText(*stay, strconv.Itoa(os.Getpid())+"\n")
	}
	s := &toyServer{answers: map[string]chan struct{}{}}
	fmt.Fprintln(os.Stderr, "toy: started")
	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			break
		}
		if *record != "" {
			appendText(*record, string(line))
		}
		s.handle(line)
	}
	s.calls.Wait()
	if *stay != "" {
		time.Sleep(time.Minute) // not for ever, in case a test leaves it behind
	}
	os.Exit(*exitCode)
}

type toyServer struct {
	calls   sync.WaitGroup
	writing sync.Mutex
	// answers has the questions to the client that wait for an answer, by id.
	mu      sync.Mutex
	answers map[string]chan struct{}
}

func (s *toyServer) handle(line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Name            string          `json:"name"`
			Arguments       json.RawMessage `json:"arguments"`
			Meta            struct {
				Key string `json:"continua/idempotencyKey"`
			} `json:"_meta"`
		} `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil {
		s.write(`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"Parse error"}}`)
		return
	}
	switch m.Method {
	case "":
		s.mu.Lock()
		if answered := s.answers[string(m.ID)]; answered != nil {
			close(answered)
		}
		s.mu.Unlock()
	case "initialize":
		s.reply(m.ID, `{"protocolVersion":"`+m.Params.ProtocolVersion+`","capabilities":{"tools":{}},"serverInfo":{"name":"toy","version":"0.1.0"}}`)
	case "tools/list":
		s.reply(m.ID, toyTools)
	case "ping":
		s.reply(m.ID, `{}`)
	case "resources/read": // a large message, and values that a decoder changes
		s.reply(m.ID, `{"contents":[{"uri":"toy:\/\/big","text":"`+strings.Repeat("caf\\u00e9 <&> ü ", 300_000)+`"}], "n":12345678901234567890, "n":1e400}`)
	case "tools/call":
		s.calls.Go(func() { s.call(m.ID, m.Params.Name, m.Params.Arguments, m.Params.Meta.Key) })
	default:
		if m.ID != nil {
			s.write(`{"error":{"message":"Method not found","code":-32601},"id":` + string(m.ID) + `,"jsonrpc":"2.0"}`)
		}
	}
}

// call runs a tool. Its arguments also say how it ends: after sleep_ms, when the file until
// exists, or with the death of the server, which can come in the middle of the answer. With
// nan, the answer is not valid JSON. The toy writes the text of say before its answer. undo_line
// is append_line for a compensation: a second call with the same idempotency key does nothing.
func (s *toyServer) call(id json.RawMessage, tool string, arguments json.RawMessage, key string) {
	var args struct {
		Path    string `json:"path"`
		Line    string `json:"line"`
		SleepMS int    `json:"sleep_ms"`
		Until   string `json:"until"`
		Die     bool   `json:"die"`
		Cut     bool   `json:"cut"`
		NaN     bool   `json:"nan"`
		Say     string `json:"say"`
	}
	_ = json.Unmarshal(arguments, &args)
	if tool == "undo_line" {
		keys := args.Path + ".keys"
		if key == "" || slices.Contains(linesOf(keys), key) {
			s.reply(id, `{"content":[{"type":"text","text":"done before: `+key+`"}]}`)
			return
		}
		appendText(keys, key+"\n")
		tool = "append_line"
	}
	switch tool {
	case "append_line":
		appendText(args.Path, args.Line+"\n")
		time.Sleep(time.Duration(args.SleepMS) * time.Millisecond)
		// Not for ever, in case a test leaves the toy behind.
		for end := time.Now().Add(time.Minute); args.Until != "" && time.Now().Before(end); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(args.Until); err == nil {
				break
			}
		}
		if args.Say != "" {
			s.write(args.Say)
		}
		if args.Cut {
			_, _ = os.Stdout.WriteString(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":{"content":[`)
		}
		if args.Die {
			os.Exit(7)
		}
		if args.NaN {
			s.reply(id, `{"content":[],"structuredContent":{"mean":NaN}}`)
			return
		}
		s.reply(id, `{"content":[{"type":"text","text":"appended `+args.Line+`"}],"structuredContent":{"n":12345678901234567890},"isError":false}`)
	case "read_file":
		data, err := os.ReadFile(args.Path)
		if err != nil {
			s.reply(id, `{"content":[{"type":"text","text":"cannot read the file"}],"isError":true}`)
			return
		}
		text, _ := json.Marshal(string(data))
		s.reply(id, `{"content":[{"type":"text","text":`+string(text)+`}]}`)
	case "ask": // asks the client before it answers
		question := `"q-` + strings.Trim(string(id), `"`) + `"`
		answered := make(chan struct{})
		s.mu.Lock()
		s.answers[question] = answered
		s.mu.Unlock()
		s.write(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":"p","progress":0.50}}`)
		s.write(`{"jsonrpc":"2.0","id":` + question + `,"method":"roots/list"}`)
		<-answered
		s.reply(id, `{"content":[]}`)
	default:
		s.write(`{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":-32602,"message":"Unknown tool: ` + tool + `"}}`)
	}
}

func (s *toyServer) reply(id json.RawMessage, result string) {
	s.write(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + result + `}`)
}

func (s *toyServer) write(line string) {
	s.writing.Lock()
	defer s.writing.Unlock()
	_, _ = os.Stdout.WriteString(line + "\n")
}

func appendText(path, text string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	if _, err := f.WriteString(text); err != nil {
		panic(err)
	}
	if err := f.Close(); err != nil {
		panic(err)
	}
}

// linesOf returns the lines of a file that the toy wrote, or none without the file.
func linesOf(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var lines []string
	for line := range bytes.Lines(data) {
		lines = append(lines, string(bytes.TrimSuffix(line, []byte("\n"))))
	}
	return lines
}
