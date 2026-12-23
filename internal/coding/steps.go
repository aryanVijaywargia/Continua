package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// Problem is why a step is worth a look, as in the contract. It is "" for a quiet step.
type Problem string

// The problems.
const (
	UnmarkedFailure Problem = "unmarked_failure"
	MarkedError     Problem = "error"
	Blocked         Problem = "blocked"
	LongCommand     Problem = "long_wait"
)

// Check is what the output of a test, build, lint or type check shows.
type Check struct {
	Tool, Verdict string
	Evidence      string
	Unmarked      bool
	FeedsPipe     bool
}

// Step is one answer of the model, one tool call or one compaction.
type Step struct {
	Ref StepRef
	// RequestID is "" for a step before the first request.
	RequestID string
	Kind      agentlog.Kind
	Name      string
	Title     string
	StartedAt time.Time
	// EndedAt is nil for a call without a result.
	EndedAt *time.Time
	// Mark is "" for a call that can still run: it has no result, and its session is live.
	Mark    agentlog.Mark
	Check   *Check
	Problem Problem
	// Tokens are zero for an inherited step, and Cost is nil.
	Tokens agentlog.Tokens
	Cost   *Cost
	// StartedSubagent is the subagent that the call started, or "".
	StartedSubagent string
	Inherited       bool
	// CountedIn is the session that owns an inherited step.
	CountedIn           string
	HasInput, HasOutput bool
}

// StepQuery picks steps of one agent of a session.
type StepQuery struct {
	SessionID, SubagentID string
	// RequestID and Problem are "" for the steps of all of them.
	RequestID string
	Problem   Problem
	After     int64
	Limit     int
}

// StepPage is one page of steps in the order of their Seq.
type StepPage struct {
	Steps []Step
	Total int64
	// More is true when there are steps after the page.
	More bool
}

// Steps reads one page of steps without their text.
func (db *DB) Steps(ctx context.Context, query *StepQuery) (*StepPage, error) {
	source, err := db.q.GetSourceID(ctx, codingsqlite.GetSourceIDParams{Session: query.SessionID, Subagent: query.SubagentID})
	if err != nil {
		return nil, notFound(err)
	}
	var request *int64
	if query.RequestID != "" {
		of, number, ok := parseID(query.RequestID)
		if !ok || of != source.ID {
			return nil, ErrNotFound
		}
		request = &number
	}
	problem := orNull(string(query.Problem))
	total, err := db.q.CountSteps(ctx, codingsqlite.CountStepsParams{Source: source.ID, Request: request, Problem: problem})
	if err != nil {
		return nil, fmt.Errorf("count the steps: %w", err)
	}
	// One more row than the page has says whether there are more.
	rows, err := db.q.ListSteps(ctx, codingsqlite.ListStepsParams{
		Source: source.ID, After: query.After, Request: request, Problem: problem, MaxRows: int64(query.Limit) + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("read the steps: %w", err)
	}
	page := &StepPage{Total: total, More: len(rows) > query.Limit}
	live := isLive(source.LastActivityAt, time.Now())
	for i := range rows[:min(len(rows), query.Limit)] {
		step := stepOf(&rows[i], query)
		if live && step.Mark == agentlog.NoResult && rows[i].StepDetail.EndedAt == nil {
			step.Mark = ""
		}
		page.Steps = append(page.Steps, step)
	}
	return page, nil
}

func stepOf(row *codingsqlite.ListStepsRow, query *StepQuery) Step {
	detail := &row.StepDetail
	step := Step{
		Ref:  StepRef{ID: publicID(detail.Source, detail.Seq), SessionID: query.SessionID, SubagentID: query.SubagentID, Seq: detail.Seq},
		Kind: agentlog.Kind(detail.Kind), Name: detail.Name, Title: deref(detail.Title),
		StartedAt: timeOf(detail.StartedAt), Mark: agentlog.Mark(deref(detail.Mark)), Problem: Problem(detail.Problem),
		StartedSubagent: row.Starts, Inherited: detail.CountedIn != nil, CountedIn: deref(row.Owner),
		HasInput: row.HasInput == 1, HasOutput: row.HasOutput == 1,
	}
	if step.Kind == agentlog.Answer {
		step.Name = modelOf(step.Name)
	}
	if step.StartedSubagent == "" {
		step.StartedSubagent = deref(detail.StartedSubagent)
	}
	if detail.Request != 0 {
		step.RequestID = publicID(detail.Source, detail.Request)
	}
	if detail.EndedAt != nil {
		ended := timeOf(*detail.EndedAt)
		step.EndedAt = &ended
	}
	if !step.Inherited {
		step.Tokens = agentlog.Tokens{
			Input: detail.InputTokens, CacheWrite: detail.CacheWriteTokens, CacheRead: detail.CacheReadTokens, Output: detail.OutputTokens,
		}
		if row.CostNanos != nil {
			step.Cost = costOf(*row.CostNanos, 0)
		}
	}
	if detail.CheckTool != nil {
		step.Check = &Check{
			Tool: *detail.CheckTool, Verdict: deref(detail.CheckVerdict), Evidence: deref(detail.Evidence),
			Unmarked: step.Problem == UnmarkedFailure, FeedsPipe: deref(detail.FeedsPipe) == 1,
		}
	}
	return step
}

// Text is a stored text, or why there is none.
type Text struct {
	// State is "none" when the history has no text here.
	State         string
	Text          string
	OriginalBytes int64
	Cut           bool
	Masked        int64
}

// StepText reads what went into a step and what came out.
func (db *DB) StepText(ctx context.Context, id string) (input, output Text, err error) {
	source, seq, ok := parseID(id)
	if !ok {
		return Text{}, Text{}, ErrNotFound
	}
	found, err := db.q.StepExists(ctx, codingsqlite.StepExistsParams{Source: source, Seq: seq})
	if err != nil {
		return Text{}, Text{}, err
	}
	if found == 0 {
		return Text{}, Text{}, ErrNotFound
	}
	if input, err = db.text(ctx, source, agentlog.Input, seq); err != nil {
		return Text{}, Text{}, err
	}
	output, err = db.text(ctx, source, agentlog.Output, seq)
	return input, output, err
}

// RequestText reads the whole prompt of a request.
func (db *DB) RequestText(ctx context.Context, id string) (Text, error) {
	source, number, ok := parseID(id)
	if !ok {
		return Text{}, ErrNotFound
	}
	found, err := db.q.RequestExists(ctx, codingsqlite.RequestExistsParams{Source: source, Number: number})
	if err != nil {
		return Text{}, err
	}
	if found == 0 {
		return Text{}, ErrNotFound
	}
	return db.text(ctx, source, agentlog.Prompt, number)
}

func (db *DB) text(ctx context.Context, source int64, role agentlog.Role, n int64) (Text, error) {
	row, err := db.q.GetText(ctx, codingsqlite.GetTextParams{Source: source, Role: string(role), N: n})
	if isNoRows(err) {
		return Text{State: "none"}, nil
	}
	if err != nil {
		return Text{}, fmt.Errorf("read a text: %w", err)
	}
	return Text{
		State: row.State, Text: deref(row.Text), OriginalBytes: row.OriginalBytes, Cut: row.Cut == 1, Masked: row.Masked,
	}, nil
}

// publicID names a step by its file and seq, and a request by its file and number.
func publicID(source, n int64) string { return fmt.Sprintf("%d-%d", source, n) }

func parseID(id string) (source, n int64, ok bool) {
	first, second, found := strings.Cut(id, "-")
	source, err := strconv.ParseInt(first, 10, 64)
	n, errN := strconv.ParseInt(second, 10, 64)
	return source, n, found && err == nil && errN == nil
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }

// notFound turns the answer of a query without a row into ErrNotFound.
func notFound(err error) error {
	if isNoRows(err) {
		return ErrNotFound
	}
	return err
}
