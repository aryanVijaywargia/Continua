package shim

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/google/uuid"
)

// catalog follows the tools/list requests of the agent, and has the last full result.
type catalog struct {
	// storing holds one request to continua at a time, so the last one has the last result.
	storing sync.Mutex

	mu sync.Mutex
	// requests has the cursor of each tools/list in flight, by idKey.
	requests map[string]string
	// pages are the tools of the pages before the one that cursor asks for.
	pages  []json.RawMessage
	cursor string
	// result is the tools/list result with the tools of all its pages, or nil.
	result json.RawMessage
	// run is the last run of the shim, and stored the runs that have result.
	run    *uuid.UUID
	stored map[uuid.UUID]bool
	// live has the runs that have no recorded tools for the server: a run that does not
	// replay never starts to.
	live map[uuid.UUID]bool
}

func newCatalog() *catalog {
	return &catalog{requests: map[string]string{}, stored: map[uuid.UUID]bool{}, live: map[uuid.UUID]bool{}}
}

// asked records a tools/list request.
func (c *catalog) asked(m *message) {
	if m.id == nil {
		return
	}
	var cursor string
	_ = json.Unmarshal(m.fields()["cursor"], &cursor)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.requests[idKey(m.id)] = cursor
}

// answered reads a response, and returns whether it completed a new result.
func (c *catalog) answered(m *message) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cursor, ok := c.requests[idKey(m.id)]
	if !ok {
		return false
	}
	delete(c.requests, idKey(m.id))
	var result map[string]json.RawMessage
	var tools []json.RawMessage
	var next string
	if json.Unmarshal(m.result, &result) != nil || json.Unmarshal(result["tools"], &tools) != nil {
		return false
	}
	_ = json.Unmarshal(result["nextCursor"], &next)
	switch {
	case cursor == "":
		c.pages = nil
	case cursor != c.cursor:
		return false // a page of an older listing
	}
	c.pages, c.cursor = append(c.pages, tools...), next
	if next != "" {
		return false
	}
	c.result = m.result
	if cursor != "" {
		delete(result, "nextCursor")
		result["tools"], _ = json.Marshal(c.pages)
		c.result, _ = json.Marshal(result)
	}
	c.stored = map[uuid.UUID]bool{}
	return true
}

// inputSchema returns the schema of a tool's arguments, or nil for an unknown tool.
func (c *catalog) inputSchema(tool string) json.RawMessage {
	c.mu.Lock()
	result := c.result
	c.mu.Unlock()
	var list struct {
		Tools []struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	_ = json.Unmarshal(result, &list)
	for _, t := range list.Tools {
		if t.Name == tool {
			return t.InputSchema
		}
	}
	return nil
}

// publishCatalog stores the catalog in a run that a call joined.
func (s *shim) publishCatalog(run uuid.UUID) {
	s.catalog.mu.Lock()
	s.catalog.run = &run
	s.catalog.mu.Unlock()
	s.storeCatalog(run)
}

// catalogChanged stores a new catalog in the run of the shim, once it has one.
func (s *shim) catalogChanged() {
	run := s.cfg.RunID
	if run == nil {
		s.catalog.mu.Lock()
		run = s.catalog.run
		s.catalog.mu.Unlock()
	}
	if run != nil {
		s.storeCatalog(*run)
	}
}

// storeCatalog stores the catalog in the run, unless the run has it. It works in the
// background: no message waits for it.
func (s *shim) storeCatalog(run uuid.UUID) {
	s.catalog.mu.Lock()
	stored := s.catalog.result == nil || s.catalog.stored[run]
	s.catalog.stored[run] = true
	s.catalog.mu.Unlock()
	if stored {
		return
	}
	s.uploads.add()
	go func() {
		defer s.uploads.done()
		s.catalog.storing.Lock()
		defer s.catalog.storing.Unlock()
		put := func(ctx context.Context) error {
			s.catalog.mu.Lock()
			result := s.catalog.result
			s.catalog.mu.Unlock()
			return s.client.putToolCatalog(ctx, run, s.cfg.Server, result)
		}
		s.persist("the tools of "+s.cfg.Server, put, put(s.ctx))
	}()
}

// listTools answers a tools/list of the agent. A shim on a replay run answers the first page
// with the tools of the recording, the snapshot of the source run, so that the agent sees the
// tools that it called then (#590). The run is the one of CONTINUA_RUN_ID, or else the run of
// the last call: before its first call, a shim that continua finds the run for does not know
// it. Each other tools/list goes upstream, and so does each one in a run that has no recorded
// tools, without asking continua again.
func (s *shim) listTools(m *message) {
	var cursor string
	firstPage := m.fields()["cursor"] == nil || json.Unmarshal(m.fields()["cursor"], &cursor) == nil && cursor == ""
	s.catalog.mu.Lock()
	run := s.cfg.RunID
	if run == nil {
		run = s.catalog.run
	}
	live := run != nil && s.catalog.live[*run]
	s.catalog.mu.Unlock()
	if run == nil || live || m.id == nil || !firstPage {
		s.catalog.asked(m)
		s.sendUpstream(m)
		return
	}
	s.answers.add()
	go func() {
		defer s.answers.done()
		ctx, cancel := context.WithTimeout(s.ctx, s.beginWait)
		defer cancel()
		err := s.link.ready(ctx)
		var recorded json.RawMessage
		if err == nil {
			recorded, err = s.client.replayToolCatalog(ctx, *run, s.cfg.Server)
		}
		var refused *apiError
		switch {
		case err == nil:
			s.agent.write(resultLine(m.id, recorded))
			return
		case errors.As(err, &refused) && refused.status == http.StatusNotFound:
			s.catalog.mu.Lock()
			s.catalog.live[*run] = true
			s.catalog.mu.Unlock()
		default:
			s.log.printf("asked continua for the recorded tools of %s and sent tools/list upstream: %v", s.cfg.Server, err)
		}
		s.catalog.asked(m)
		s.sendUpstream(m)
	}()
}
