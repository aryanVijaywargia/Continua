package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// TraceFilter limits a Dispatcher to some traces. The zero value limits nothing.
type TraceFilter struct {
	// StartTimeFrom is the earliest start of a trace.
	StartTimeFrom time.Time `json:"start_time_from,omitzero"`
	// Status is running, completed or failed.
	Status string `json:"status,omitempty"`
	// EngineOnly keeps the traces of engine runs.
	EngineOnly bool `json:"engine_only,omitempty"`
}

// OnlyTraces makes list_traces, search_traces, search_spans and aggregate see only the
// traces that pass filter, and their spans, and list_runs only the engine runs whose trace
// passes. It narrows what a call asks for and never widens it. The tools that read one
// trace, session or engine run by its id, and list_sessions, do not use it.
func OnlyTraces(filter TraceFilter) Option {
	return func(d *Dispatcher) { d.only = filter }
}

// narrow adds f to input, the arguments of the tool.
func (f *TraceFilter) narrow(tool string, input map[string]json.RawMessage) error {
	if *f == (TraceFilter{}) {
		return nil
	}
	prefix := ""
	switch tool {
	case "list_traces":
		return f.narrowList(input)
	case "list_runs":
		return f.narrowRuns(input)
	case "search_traces":
	case "search_spans":
		prefix = "trace_"
	case "aggregate":
		entity, err := scalarArg(input["entity"])
		if err != nil {
			return fmt.Errorf("%w: entity: %w", ErrInvalidArguments, err)
		}
		if entity == "spans" {
			prefix = "trace_"
		}
	default:
		return nil
	}
	var filters []any
	if raw, ok := input["filters"]; ok {
		var asked []json.RawMessage
		if err := json.Unmarshal(raw, &asked); err != nil {
			return fmt.Errorf("%w: filters: %w", ErrInvalidArguments, err)
		}
		for _, filter := range asked {
			filters = append(filters, filter)
		}
	}
	add := func(field, op string, value any) {
		filters = append(filters, map[string]any{"field": field, "op": op, "value": value})
	}
	if !f.StartTimeFrom.IsZero() {
		add(prefix+"start_time", "gte", f.StartTimeFrom)
	}
	if f.Status != "" {
		add(prefix+"status", "eq", f.Status)
	}
	if f.EngineOnly {
		add("engine_run_id", "exists", true)
	}
	return setArg(input, "filters", filters)
}

// narrowList adds f to the arguments of list_traces, which has one argument for each
// filter. Two statuses cannot both be asked for, so another status is an error.
func (f *TraceFilter) narrowList(input map[string]json.RawMessage) error {
	if !f.StartTimeFrom.IsZero() {
		from := f.StartTimeFrom
		if raw, ok := input["start_time_from"]; ok {
			var asked time.Time
			if err := json.Unmarshal(raw, &asked); err != nil {
				return fmt.Errorf("%w: start_time_from: %w", ErrInvalidArguments, err)
			}
			if asked.After(from) {
				from = asked
			}
		}
		if err := setArg(input, "start_time_from", from); err != nil {
			return err
		}
	}
	if f.Status != "" {
		if raw, ok := input["status"]; ok {
			if asked, err := scalarArg(raw); err != nil || !strings.EqualFold(asked, f.Status) {
				return fmt.Errorf("%w: the question is limited to traces with the status %s", ErrInvalidArguments, f.Status)
			}
		}
		if err := setArg(input, "status", f.Status); err != nil {
			return err
		}
	}
	if f.EngineOnly {
		return setArg(input, "engine_only", true)
	}
	return nil
}

// runStatuses are the statuses of the engine runs whose trace has each status. A run that
// has not ended has a running trace.
var runStatuses = map[string][]string{
	"running":   {"armed", "open", "waiting_gate", "inactive"},
	"completed": {"completed"},
	"failed":    {"failed"},
}

// narrowRuns adds f to the arguments of list_runs. A run's trace starts when the run is
// created.
func (f *TraceFilter) narrowRuns(input map[string]json.RawMessage) error {
	if !f.StartTimeFrom.IsZero() {
		from := f.StartTimeFrom
		if raw, ok := input["created_from"]; ok {
			var asked time.Time
			if err := json.Unmarshal(raw, &asked); err != nil {
				return fmt.Errorf("%w: created_from: %w", ErrInvalidArguments, err)
			}
			if asked.After(from) {
				from = asked
			}
		}
		if err := setArg(input, "created_from", from); err != nil {
			return err
		}
	}
	if f.Status == "" {
		return nil
	}
	statuses := runStatuses[strings.ToLower(f.Status)]
	if raw, ok := input["status"]; ok {
		if asked, err := scalarArg(raw); err != nil || !slices.Contains(statuses, asked) {
			return fmt.Errorf("%w: the question is limited to runs with the status %s", ErrInvalidArguments, strings.Join(statuses, " or "))
		}
	}
	if len(statuses) == 1 {
		return setArg(input, "status", statuses[0])
	}
	if raw, ok := input["ended"]; ok && string(raw) != "false" {
		return fmt.Errorf("%w: the question is limited to runs that have not ended", ErrInvalidArguments)
	}
	return setArg(input, "ended", false)
}

func setArg(input map[string]json.RawMessage, name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("argument %s: %w", name, err)
	}
	input[name] = raw
	return nil
}
