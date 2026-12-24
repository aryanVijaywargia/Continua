package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// continua is a `continua serve` process with the traces of `continua demo` in a new
// CONTINUA_HOME.
type continua struct {
	bin, home string
	cmd       *exec.Cmd
	baseURL   string
}

// startContinua starts the server and loads the demo traces. env comes after the
// variables that pick the database and turn the AI features on, so it can change them.
func startContinua(ctx context.Context, bin, home string, log io.Writer, env ...string) (*continua, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		return nil, err
	}
	env = append(os.Environ(), append([]string{
		"DATABASE_URL=", "CONTINUA_HOME=" + home, "CONTINUA_AUTH_TOKEN=", "HOST=127.0.0.1", "PORT=" + port,
		"CONTINUA_ENDPOINT=http://127.0.0.1:" + port, "CONTINUA_AI_DISABLED=",
	}, env...)...)

	c := &continua{bin: bin, home: home, baseURL: "http://127.0.0.1:" + port}
	c.cmd = exec.Command(bin, "serve")
	c.cmd.Env = env
	c.cmd.Stdout, c.cmd.Stderr = log, log
	if err := c.cmd.Start(); err != nil {
		return nil, fmt.Errorf("start continua serve: %w", err)
	}
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && ctx.Err() == nil; time.Sleep(20 * time.Millisecond) {
		if resp, err := http.Get(c.baseURL + "/api/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				demo := exec.CommandContext(ctx, bin, "demo")
				demo.Env = env
				if out, err := demo.CombinedOutput(); err != nil {
					return nil, errors.Join(fmt.Errorf("continua demo: %w\n%s", err, out), c.stop())
				}
				return c, nil
			}
		}
	}
	return nil, errors.Join(errors.New("continua serve was not healthy after 30 s"), c.stop())
}

// stop ends the server as Ctrl-C does.
func (c *continua) stop() error {
	if err := c.cmd.Process.Signal(os.Interrupt); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- c.cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		return errors.Join(errors.New("continua serve did not stop in 15 s"), c.cmd.Process.Kill())
	}
}

// planLimit is the code of an answer, and the reason of a finished run, when the usage limit of
// the ChatGPT plan, or the one of Continua in it, is reached.
const planLimit = "plan_limit"

var errPlanLimit = errors.New("the usage limit in ChatGPT is reached, for the plan or for this app")

// send sends a request with a JSON body, when body is not nil, and returns the response.
func (c *continua) send(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		defer resp.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		var refused struct{ Code string }
		if json.Unmarshal(msg, &refused) == nil && refused.Code == planLimit {
			return nil, errPlanLimit
		}
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, msg)
	}
	return resp, nil
}

// call sends a request and decodes its JSON answer into out.
func (c *continua) call(ctx context.Context, method, path string, body, out any) error {
	resp, err := c.send(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	return nil
}

// loadDemo reads the ids of the demo project, its traces, spans and sessions.
func (c *continua) loadDemo(ctx context.Context) (*demo, error) {
	var projects struct{ Projects []struct{ ID, Name string } }
	if err := c.call(ctx, http.MethodGet, "/api/projects", nil, &projects); err != nil {
		return nil, err
	}
	d := &demo{traces: map[string]string{}, spans: map[string][]string{}, sessions: map[string]string{}}
	for _, p := range projects.Projects {
		if p.Name == "demo" {
			d.projectID = p.ID
		}
	}
	if d.projectID == "" {
		return nil, errors.New("continua demo made no project named demo")
	}
	query := "?project_id=" + url.QueryEscape(d.projectID)
	var traces struct{ Traces []struct{ ID, Name string } }
	if err := c.call(ctx, http.MethodGet, "/api/traces"+query+"&limit=100", nil, &traces); err != nil {
		return nil, err
	}
	for _, trace := range traces.Traces {
		d.traces[trace.Name] = trace.ID
		var spans struct {
			Spans []struct {
				SpanID string `json:"span_id"`
			}
		}
		if err := c.call(ctx, http.MethodGet, "/api/traces/"+trace.ID+"/spans"+query, nil, &spans); err != nil {
			return nil, err
		}
		for _, span := range spans.Spans {
			d.spans[trace.ID] = append(d.spans[trace.ID], span.SpanID)
		}
	}
	var sessions struct {
		Sessions []struct {
			ID         string
			ExternalID string `json:"external_id"`
		}
	}
	if err := c.call(ctx, http.MethodGet, "/api/sessions"+query+"&limit=100", nil, &sessions); err != nil {
		return nil, err
	}
	for _, session := range sessions.Sessions {
		d.sessions[session.ExternalID] = session.ID
	}
	return d, nil
}

// scopeOf returns the kind and the id of a question's scope.
func (d *demo) scopeOf(scope string) (kind, id string, err error) {
	if scope == "project" {
		return "project", "", nil
	}
	key, err := d.key(scope)
	if err != nil {
		return "", "", err
	}
	kind, id, _ = strings.Cut(key, ":")
	return kind, id, nil
}

// serverClient asks the in-app agent of continua serve.
type serverClient struct {
	c    *continua
	demo *demo
	mode string
}

// setUp checks that a model is configured, agrees to send the demo data to its host,
// sets the daily token cap, and runs the connection test of Settings. It returns what
// the report says about the model.
func (s *serverClient) setUp(ctx context.Context, dailyTokenCap int64) (map[string]any, error) {
	query := "?project_id=" + s.demo.projectID
	var settings struct {
		Provider        string `json:"provider"`
		Model           string `json:"model"`
		FastModel       string `json:"fast_model"`
		RemoteHost      string `json:"remote_host"`
		ConsentRequired bool   `json:"consent_required"`
	}
	if err := s.c.call(ctx, http.MethodGet, "/api/ai/settings"+query, nil, &settings); err != nil {
		return nil, err
	}
	if settings.Provider == "" || settings.Model == "" {
		return nil, errors.New("no model: set CONTINUA_AI_PROVIDER and CONTINUA_AI_MODEL (and CONTINUA_AI_BASE_URL for a server of your own)")
	}
	update := map[string]any{"daily_token_cap": dailyTokenCap}
	if settings.ConsentRequired {
		// Running the eval is the consent: the data is the demo data, and the host is the
		// one that the environment names.
		update["consent_host"] = settings.RemoteHost
		slog.Info("the demo questions and traces go to the model's host", "host", settings.RemoteHost)
	}
	if err := s.c.call(ctx, http.MethodPut, "/api/ai/settings"+query, update, &struct{}{}); err != nil {
		return nil, err
	}
	var capabilities map[string]any
	if err := s.c.call(ctx, http.MethodPost, "/api/ai/settings/test"+query, nil, &capabilities); err != nil {
		return nil, fmt.Errorf("the connection test of the model failed: %w", err)
	}
	return map[string]any{
		"provider": settings.Provider, "model": settings.Model, "fast_model": settings.FastModel,
		"remote_host": settings.RemoteHost, "mode": s.mode, "capabilities": capabilities,
	}, nil
}

// runEvent holds the fields of an AIRunEvent that the eval reads.
type runEvent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Failed   bool   `json:"failed"`
	Entities []struct {
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		TraceID string `json:"trace_id"`
	} `json:"entities"`
	Usage *struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
		ToolCalls    int64 `json:"tool_calls"`
	} `json:"usage"`
}

// message is the question as the UI sends it: a question about the project gets the
// paragraph of its scope and the time.
func (s *serverClient) message(q *question, kind string) string {
	if kind == "project" {
		return withProjectScope(q.Question, time.Now())
	}
	return q.Question
}

// ask asks the question in a new thread about its scope, and reads the run's events to
// its end.
func (s *serverClient) ask(ctx context.Context, q *question) (answer, error) {
	kind, id, err := s.demo.scopeOf(q.Scope)
	if err != nil {
		return answer{}, err
	}
	query := "?project_id=" + s.demo.projectID
	thread := map[string]any{"scope_kind": kind}
	if id != "" {
		thread["scope_id"] = id
	}
	var created struct{ ID string }
	if err := s.c.call(ctx, http.MethodPost, "/api/ai/threads"+query, thread, &created); err != nil {
		return answer{}, err
	}
	resp, err := s.c.send(ctx, http.MethodPost, "/api/ai/threads/"+created.ID+"/runs"+query,
		map[string]any{"message": s.message(q, kind), "mode": s.mode})
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()

	a := answer{read: map[string]bool{}}
	var text strings.Builder
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<22)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var event runEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return answer{}, fmt.Errorf("read an event: %w", err)
		}
		for _, entity := range event.Entities {
			key := entity.Kind + ":" + entity.ID
			if entity.Kind == "span" {
				key = "span:" + entity.TraceID + "/" + entity.ID
			}
			a.read[key] = true
		}
		switch event.Type {
		case "tool.finished":
			if event.Failed {
				a.ToolErrors++
			}
		case "text.delta":
			text.WriteString(event.Text)
		case "error":
			a.Error = event.Text
		case "run.finished":
			if event.Reason == planLimit {
				return answer{}, errPlanLimit
			}
			a.Status = event.Status
			if event.Usage != nil {
				a.InputTokens, a.OutputTokens, a.ToolCalls = event.Usage.InputTokens, event.Usage.OutputTokens, event.Usage.ToolCalls
			}
		}
	}
	if err := lines.Err(); err != nil {
		return answer{}, fmt.Errorf("read the events: %w", err)
	}
	if a.Status == "" {
		return answer{}, errors.New("the event stream ended before run.finished")
	}
	a.Text = text.String()
	return a, nil
}
