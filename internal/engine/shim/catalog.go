package shim

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// catalog follows the tools/list requests of the agent, and has the last full result.
type catalog struct {
	// storing holds one request to continua at a time, so the last one has the last result.
	storing sync.Mutex

	mu sync.Mutex
	// requests has each tools/list in flight, by idKey.
	requests map[string]listing
	// pages are the tools of the pages before the one that cursor asks for.
	pages  []json.RawMessage
	cursor string
	// changes is how often the server can have changed its tools, and pagesOf the changes before
	// the oldest of the pages.
	changes, pagesOf int
	// reads has the tools with a readOnlyHint in result. It is nil after a change, until the agent
	// lists the tools again.
	reads map[string]bool
	// result is the tools/list result with the tools of all its pages, or nil.
	result json.RawMessage
	// run is the last run of the shim, and stored the runs that have result.
	run    *uuid.UUID
	stored map[uuid.UUID]bool
	// live has the runs that have no recorded tools for the server: a run that does not
	// replay never starts to.
	live map[uuid.UUID]bool
}

// listing is one tools/list request.
type listing struct {
	cursor  string
	changes int
}

func newCatalog() *catalog {
	return &catalog{requests: map[string]listing{}, stored: map[uuid.UUID]bool{}, live: map[uuid.UUID]bool{}}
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
	c.requests[idKey(m.id)] = listing{cursor, c.changes}
}

// changed forgets the hints of the tools: the server said that its tools changed, or a new session
// can be with another version of it. A list that is on its way can be from before the change.
func (c *catalog) changed() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.changes++
	c.reads = nil
}

// effectHint returns read for a tool that its server says only reads, in the current list of its
// tools, and else nil. Without a hint, continua takes the call for a write, which is safe: a write
// that counts as a read can run twice.
func (c *catalog) effectHint(tool string) *contract.StepEffect {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reads[tool] {
		return nil
	}
	read := contract.StepEffectRead
	return &read
}

// readTools returns the tools with a readOnlyHint. A name that two tools have needs it on both.
func readTools(tools []json.RawMessage) map[string]bool {
	reads := map[string]bool{}
	for _, raw := range tools {
		var tool struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnlyHint bool `json:"readOnlyHint"`
			} `json:"annotations"`
		}
		_ = json.Unmarshal(raw, &tool)
		other, twice := reads[tool.Name]
		reads[tool.Name] = tool.Annotations.ReadOnlyHint && (other || !twice)
	}
	return reads
}

// answered reads a response, and returns whether it completed a new result.
func (c *catalog) answered(m *message) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	request, ok := c.requests[idKey(m.id)]
	if !ok {
		return false
	}
	delete(c.requests, idKey(m.id))
	cursor := request.cursor
	var result map[string]json.RawMessage
	var tools []json.RawMessage
	var next string
	if json.Unmarshal(m.result, &result) != nil || json.Unmarshal(result["tools"], &tools) != nil {
		return false
	}
	_ = json.Unmarshal(result["nextCursor"], &next)
	switch {
	case cursor == "":
		c.pages, c.pagesOf = nil, request.changes
	case cursor != c.cursor:
		return false // a page of an older listing
	}
	c.pagesOf = min(c.pagesOf, request.changes) // two listings can have the same cursor
	c.pages, c.cursor = append(c.pages, tools...), next
	if next != "" {
		return false
	}
	c.result, c.reads = m.result, nil
	if c.pagesOf == c.changes {
		c.reads = readTools(c.pages)
	}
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
