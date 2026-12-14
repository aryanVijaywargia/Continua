package journal

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// Client calls the journal over HTTP: the shim and the CLI never open the SQLite file.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// StatusError is a journal response other than 2xx.
type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string { return fmt.Sprintf("journal: status %d: %s", e.Status, e.Body) }

// do sends in as JSON and decodes a 200 body into out. It returns the status code.
func (c *Client) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, nil
	}
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, &StatusError{Status: resp.StatusCode, Body: string(data)}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return resp.StatusCode, nil
}

// CreateRun creates a run.
func (c *Client) CreateRun(ctx context.Context, req CreateRunRequest) (*Run, error) {
	var run Run
	_, err := c.do(ctx, http.MethodPost, "/v1/runs", req, &run)
	return &run, err
}

// GetRun reads a run with its steps and gates.
func (c *Client) GetRun(ctx context.Context, id string) (*Run, error) {
	var run Run
	_, err := c.do(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(id), nil, &run)
	return &run, err
}

// Begin journals a call.
func (c *Client) Begin(ctx context.Context, runID string, req BeginRequest) (BeginResponse, error) {
	var resp BeginResponse
	_, err := c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(runID)+"/calls:begin", req, &resp)
	return resp, err
}

// Complete records a call's result.
func (c *Client) Complete(ctx context.Context, runID string, seq int64, req CompleteRequest) error {
	_, err := c.do(ctx, http.MethodPost,
		"/v1/runs/"+url.PathEscape(runID)+"/calls/"+strconv.FormatInt(seq, 10)+":complete", req, nil)
	return err
}

// Abandon releases a claimed step that never went upstream.
func (c *Client) Abandon(ctx context.Context, runID string, seq int64, clientCallID string) error {
	_, err := c.do(ctx, http.MethodPost,
		"/v1/runs/"+url.PathEscape(runID)+"/calls/"+strconv.FormatInt(seq, 10)+":abandon",
		CompleteRequest{ClientCallID: clientCallID}, nil)
	return err
}

// WaitGate long-polls a gate. decided is false when it is still pending.
func (c *Client) WaitGate(ctx context.Context, id string, waitMS int64) (g *Gate, decided bool, err error) {
	var gate Gate
	status, err := c.do(ctx, http.MethodGet,
		"/v1/gates/"+url.PathEscape(id)+"/wait?wait_ms="+strconv.FormatInt(waitMS, 10), nil, &gate)
	if err != nil || status == http.StatusNoContent {
		return nil, false, err
	}
	return &gate, true, nil
}

// ListGates lists gates with status, or every gate.
func (c *Client) ListGates(ctx context.Context, status string) ([]Gate, error) {
	var gates []Gate
	_, err := c.do(ctx, http.MethodGet, "/v1/gates?status="+url.QueryEscape(status), nil, &gates)
	return gates, err
}

// Decide decides a gate.
func (c *Client) Decide(ctx context.Context, id string, req DecisionRequest) (*Gate, error) {
	var g Gate
	_, err := c.do(ctx, http.MethodPost, "/v1/gates/"+url.PathEscape(id)+"/decision", req, &g)
	return &g, err
}

// Undo plans, and unless req.DryRun queues, the undo of a run.
func (c *Client) Undo(ctx context.Context, runID string, req UndoRequest) ([]UndoItem, error) {
	var out struct {
		Plan []UndoItem `json:"plan"`
	}
	_, err := c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(runID)+"/undo", req, &out)
	return out.Plan, err
}

// Poll asks for a compensation to run. It returns nil when there is none.
func (c *Client) Poll(ctx context.Context, req PollRequest) (*Work, error) {
	var w Work
	status, err := c.do(ctx, http.MethodPost, "/v1/executors/poll", req, &w)
	if err != nil || status == http.StatusNoContent {
		return nil, err
	}
	return &w, nil
}

// PutPolicy stores a policy document.
func (c *Client) PutPolicy(ctx context.Context, p *Policy) error {
	_, err := c.do(ctx, http.MethodPut, "/v1/policy", p, nil)
	return err
}

// Attach holds the executor's attachment open. It returns when the connection ends.
// attached is closed once the server has taken the attachment.
func (c *Client) Attach(ctx context.Context, executorID string, attached chan<- struct{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/v1/executors/"+url.PathEscape(executorID)+"/attach", nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &StatusError{Status: resp.StatusCode}
	}
	if attached != nil {
		select {
		case attached <- struct{}{}:
		default:
		}
	}
	_, err = io.Copy(io.Discard, bufio.NewReader(resp.Body))
	return err
}
