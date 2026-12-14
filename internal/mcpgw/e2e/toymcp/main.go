// Command toymcp is the engine v2 prototype's toy MCP stdio server (#579): a read tool,
// a write tool that appends one line to a file (the external counter), and a delete
// tool that dedupes by the idempotency key in _meta. It logs every tools/call to --log.
// It needs no initialize, so it serves the 2026-07-28 revision as well.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const toolsList = `{"tools":[` +
	`{"name":"read_file","description":"Read a text file.","inputSchema":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]},"annotations":{"readOnlyHint":true}},` +
	`{"name":"append_line","description":"Append one line to a text file.","inputSchema":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"string"},"sleep_ms":{"type":"integer"}},"required":["path","line"]}},` +
	`{"name":"delete_line","description":"Delete the first line equal to line from a text file.","inputSchema":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"string"}},"required":["path","line"]},"annotations":{"destructiveHint":true}}` +
	`]}`

var supported = []string{"2025-06-18", "2025-11-25", "2026-07-28"}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type server struct {
	logPath string
	outMu   sync.Mutex
	fileMu  sync.Mutex
}

func main() {
	logPath := flag.String("log", "", "append one JSON line per tools/call")
	flag.Parse()
	s := &server{logPath: *logPath}
	in := bufio.NewReaderSize(os.Stdin, 1<<20)
	var wg sync.WaitGroup
	for {
		line, err := in.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var req request
			if json.Unmarshal(line, &req) == nil && len(req.ID) > 0 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					s.handle(req)
				}()
			}
		}
		if err != nil {
			wg.Wait()
			return
		}
	}
}

func (s *server) handle(req request) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := "2025-11-25"
		if slices.Contains(supported, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		s.reply(req.ID, fmt.Sprintf(`{"protocolVersion":%q,"capabilities":{"tools":{"listChanged":false}},"serverInfo":{"name":"toy","version":"0.1.0"}}`, version))
	case "tools/list":
		s.reply(req.ID, toolsList)
	case "ping":
		s.reply(req.ID, `{}`)
	case "tools/call":
		s.call(req)
	default:
		s.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, req.ID))
	}
}

func (s *server) call(req request) {
	var p struct {
		Name      string `json:"name"`
		Arguments struct {
			Path    string `json:"path"`
			Line    string `json:"line"`
			SleepMS int    `json:"sleep_ms"`
		} `json:"arguments"`
		Meta map[string]any `json:"_meta"`
	}
	_ = json.Unmarshal(req.Params, &p)
	key, _ := p.Meta["continua/idempotency_key"].(string)
	s.logCall(p.Name, req.Params, key)
	a := p.Arguments
	switch p.Name {
	case "read_file":
		data, err := os.ReadFile(a.Path)
		if err != nil && !os.IsNotExist(err) {
			s.toolError(req.ID, err.Error())
			return
		}
		s.toolResult(req.ID, map[string]any{"content": string(data), "lines": strings.Count(string(data), "\n")})
	case "append_line":
		time.Sleep(time.Duration(a.SleepMS) * time.Millisecond)
		n, err := s.appendLine(a.Path, a.Line)
		if err != nil {
			s.toolError(req.ID, err.Error())
			return
		}
		s.toolResult(req.ID, map[string]any{"line_no": n, "line": a.Line})
	case "delete_line":
		deleted, deduped, err := s.deleteLine(a.Path, a.Line, key)
		if err != nil {
			s.toolError(req.ID, err.Error())
			return
		}
		s.toolResult(req.ID, map[string]any{"deleted": deleted, "deduped": deduped})
	default:
		s.toolError(req.ID, "unknown tool "+p.Name)
	}
}

func (s *server) appendLine(path, line string) (int, error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	data, err := os.ReadFile(path)
	return strings.Count(string(data), "\n"), err
}

// deleteLine deletes the first line equal to line. With a key it runs once per key: the
// ledger <path>.undo.log records each key it applied, and each repeat it deduped.
func (s *server) deleteLine(path, line, key string) (deleted, deduped bool, err error) {
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	ledger := path + ".undo.log"
	if key != "" {
		data, err := os.ReadFile(ledger)
		if err != nil && !os.IsNotExist(err) {
			return false, false, err
		}
		for _, l := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(l, key+"\t") && strings.HasSuffix(l, "\tapplied") {
				return false, true, appendText(ledger, key+"\t"+line+"\tdeduped\n")
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, false, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for i, l := range lines {
		if strings.TrimSuffix(l, "\n") == line {
			lines = slices.Delete(lines, i, i+1)
			deleted = true
			break
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o600); err != nil {
		return false, false, err
	}
	return deleted, false, appendText(ledger, key+"\t"+line+"\tapplied\n")
}

func appendText(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return errors.Join(err, f.Close())
}

func (s *server) logCall(tool string, params json.RawMessage, key string) {
	if s.logPath == "" {
		return
	}
	rec, _ := json.Marshal(map[string]any{"tool": tool, "params": params, "key": key, "pid": os.Getpid()})
	s.fileMu.Lock()
	defer s.fileMu.Unlock()
	_ = appendText(s.logPath, string(rec)+"\n")
}

func (s *server) toolResult(id json.RawMessage, structured map[string]any) {
	text, _ := json.Marshal(structured)
	result, _ := json.Marshal(map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(text)}},
		"structuredContent": structured,
		"isError":           false,
	})
	s.reply(id, string(result))
}

func (s *server) toolError(id json.RawMessage, msg string) {
	result, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": msg}}, "isError": true})
	s.reply(id, string(result))
}

func (s *server) reply(id json.RawMessage, result string) {
	s.write(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result))
}

func (s *server) write(line string) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = os.Stdout.WriteString(line + "\n")
}
