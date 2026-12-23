package coding

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// ToolUse is how often the agents called one of their own tools, which is no MCP server and no skill.
type ToolUse struct {
	Name   string
	Agents []agentlog.Agent
	// Failed is how many of the calls have an error mark.
	Calls, Failed int64
	// WithoutResult is how many of the calls are of an agent that keeps no results.
	WithoutResult int64
	// Median is how long a call took that came to an end, and nil when none did.
	Median *time.Duration
}

// CommandUse is how often a shell command ran, and how often it failed.
type CommandUse struct {
	// Name is the program with its subcommand, or the tool of a check.
	Name         string
	Runs, Failed int64
	LastFailed   Proof
}

// failedRun is the last failed run of a command in a session.
type failedRun struct {
	session     *Session
	at          int64
	source, seq int64
}

// Tools returns the tools that the sessions which the filter picks called in its period, the most
// called first, and the commands that failed most, at most limit. As in Quarters, the period counts
// in quarters of an hour, and only small tables are read.
func (db *DB) Tools(ctx context.Context, filter *Filter, limit int) (tools []ToolUse, commands []CommandUse, err error) {
	picked, err := db.pickAnyTime(ctx, filter)
	if err != nil {
		return nil, nil, err
	}
	if tools, err = db.toolUses(ctx, picked, filter); err != nil {
		return nil, nil, err
	}
	commands, err = db.failingCommands(ctx, picked, filter, limit)
	return tools, commands, err
}

func (db *DB) toolUses(ctx context.Context, picked map[int64]*Session, filter *Filter) ([]ToolUse, error) {
	since, before := filter.quarters()
	rows, err := db.q.ListToolUses(ctx, codingsqlite.ListToolUsesParams{Since: since, Before: before})
	if err != nil {
		return nil, fmt.Errorf("read the uses of tools: %w", err)
	}
	used, durations := map[string]*ToolUse{}, map[string][]int64{}
	for i := range rows {
		row := &rows[i]
		s := picked[row.Session]
		if s == nil {
			continue
		}
		tool := used[row.Name]
		if tool == nil {
			tool = &ToolUse{Name: row.Name}
			used[row.Name] = tool
		}
		tool.Calls += row.Calls
		tool.Failed += row.Failed
		if !s.Agent.KeepsResults() {
			tool.WithoutResult += row.Calls
		}
		if !slices.Contains(tool.Agents, s.Agent) {
			tool.Agents = append(tool.Agents, s.Agent)
		}
		for duration := range strings.SplitSeq(row.Durations, ",") {
			if ms, err := strconv.ParseInt(duration, 10, 64); err == nil {
				durations[row.Name] = append(durations[row.Name], ms)
			}
		}
	}
	tools := make([]ToolUse, 0, len(used))
	for name, tool := range used {
		slices.Sort(tool.Agents)
		tool.Median = medianOf(durations[name])
		tools = append(tools, *tool)
	}
	slices.SortFunc(tools, func(a, b ToolUse) int { return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name)) })
	return tools, nil
}

func medianOf(ms []int64) *time.Duration {
	if len(ms) == 0 {
		return nil
	}
	slices.Sort(ms)
	median := time.Duration(ms[(len(ms)-1)/2]+ms[len(ms)/2]) * time.Millisecond / 2
	return &median
}

func (db *DB) failingCommands(ctx context.Context, picked map[int64]*Session, filter *Filter, limit int) ([]CommandUse, error) {
	since, before := filter.quarters()
	rows, err := db.q.ListCommandUses(ctx, codingsqlite.ListCommandUsesParams{Since: since, Before: before})
	if err != nil {
		return nil, fmt.Errorf("read the uses of commands: %w", err)
	}
	used, last := map[string]*CommandUse{}, map[string]failedRun{}
	for i := range rows {
		row := &rows[i]
		s := picked[row.Session]
		if s == nil {
			continue
		}
		command := used[row.Name]
		if command == nil {
			command = &CommandUse{Name: row.Name}
			used[row.Name] = command
		}
		command.Runs += row.Runs
		command.Failed += row.Failed
		if at := row.LastFailedAt; at != nil && (last[row.Name].session == nil || *at > last[row.Name].at) {
			last[row.Name] = failedRun{s, *at, row.LastFailedSource, row.LastFailedSeq}
		}
	}
	var commands []CommandUse
	for name := range last {
		commands = append(commands, *used[name])
	}
	slices.SortFunc(commands, func(a, b CommandUse) int {
		return cmp.Or(cmp.Compare(b.Failed, a.Failed), cmp.Compare(b.Runs, a.Runs), cmp.Compare(a.Name, b.Name))
	})
	commands = commands[:min(limit, len(commands))]
	sources := make([]int64, len(commands))
	for i := range commands {
		sources[i] = last[commands[i].Name].source
	}
	subagents, err := db.q.ListSubagentsOf(ctx, sources)
	if err != nil {
		return nil, fmt.Errorf("read which agents ran the commands: %w", err)
	}
	for i := range commands {
		run := last[commands[i].Name]
		commands[i].LastFailed = Proof{
			Step: StepRef{ID: publicID(run.source, run.seq), SessionID: run.session.ID, Seq: run.seq},
			At:   timeOf(run.at), Project: run.session.Repository.ID,
		}
		for _, row := range subagents {
			if row.ID == run.source {
				commands[i].LastFailed.Step.SubagentID = row.SubagentID
			}
		}
	}
	return commands, nil
}
