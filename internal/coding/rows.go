package coding

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

// readers is how many parts of the sessions are read at once. The file has as many connections.
const readers = 4

// rows is what the findings and the habits of some sessions come from.
type rows struct {
	commands []codingsqlite.ListCommandRunsRow
	refused  []codingsqlite.ListRefusedCommandsRow
	requests []codingsqlite.ListTypedRequestsRow
	skills   []codingsqlite.ListSkillUsesRow
	invoked  []codingsqlite.ListInvokedSkillsRow
	outputs  []codingsqlite.ListLargeOutputsRow
	// arguments has those that agents gave to the MCP tools with a large result, the most frequent first.
	arguments   map[string][]string
	compactions []codingsqlite.ListLastCompactionsRow
	said        []codingsqlite.ListSaidRow
	blocks      *blocks
}

// readRows reads all at once, because a person or an agent waits for it. The invoked skills and the
// compactions, which are few, are those of all sessions.
func (db *DB) readRows(ctx context.Context, sessions []int64) (*rows, error) {
	r := &rows{}
	largeOutputs := func(ctx context.Context, part []int64) ([]codingsqlite.ListLargeOutputsRow, error) {
		return db.q.ListLargeOutputs(ctx, codingsqlite.ListLargeOutputsParams{LeastBytes: largeOutput, Sessions: part})
	}
	var reads errgroup.Group
	reads.Go(func() (err error) {
		r.commands, err = inParts(ctx, "commands", sessions, db.q.ListCommandRuns)
		return err
	})
	reads.Go(func() (err error) {
		r.blocks, err = db.blocks(ctx, sessions)
		return err
	})
	reads.Go(func() (err error) {
		r.refused, err = inParts(ctx, "refused commands", sessions, db.q.ListRefusedCommands)
		return err
	})
	reads.Go(func() (err error) {
		r.requests, err = inParts(ctx, "typed requests", sessions, db.q.ListTypedRequests)
		slices.SortStableFunc(r.requests, func(a, b codingsqlite.ListTypedRequestsRow) int {
			return cmp.Or(cmp.Compare(a.StartedAt, b.StartedAt), cmp.Compare(a.Source, b.Source))
		})
		return err
	})
	reads.Go(func() (err error) {
		r.skills, err = inParts(ctx, "uses of skills", sessions, db.q.ListSkillUses)
		return err
	})
	reads.Go(func() (err error) {
		if r.invoked, err = db.q.ListInvokedSkills(ctx); err != nil {
			return fmt.Errorf("read the skills in use: %w", err)
		}
		return nil
	})
	reads.Go(func() (err error) {
		r.outputs, err = inParts(ctx, "large results", sessions, largeOutputs)
		slices.SortStableFunc(r.outputs, func(a, b codingsqlite.ListLargeOutputsRow) int {
			return cmp.Or(cmp.Compare(a.StartedAt, b.StartedAt), cmp.Compare(a.Source, b.Source))
		})
		if err == nil {
			r.arguments, err = db.arguments(ctx, r.outputs)
		}
		return err
	})
	reads.Go(func() (err error) {
		if r.compactions, err = db.q.ListLastCompactions(ctx, manyCompactions); err != nil {
			return fmt.Errorf("read the compactions: %w", err)
		}
		return nil
	})
	reads.Go(func() (err error) {
		r.said, err = inParts(ctx, "answers about tests", sessions, db.q.ListSaid)
		slices.SortStableFunc(r.said, func(a, b codingsqlite.ListSaidRow) int {
			return cmp.Or(cmp.Compare(a.At, b.At), cmp.Compare(a.Source, b.Source))
		})
		return err
	})
	return r, reads.Wait()
}

// arguments reads which arguments the MCP tools among these calls had, in all their calls.
func (db *DB) arguments(ctx context.Context, outputs []codingsqlite.ListLargeOutputsRow) (map[string][]string, error) {
	var names []string
	for i := range outputs {
		if IsMCPTool(outputs[i].Name) {
			names = append(names, outputs[i].Name)
		}
	}
	slices.Sort(names)
	of := map[string][]string{}
	for part := range slices.Chunk(slices.Compact(names), maxIDs) {
		found, err := db.q.ListArguments(ctx, part)
		if err != nil {
			return nil, fmt.Errorf("read the arguments of tools: %w", err)
		}
		for _, row := range found {
			of[row.Name] = append(of[row.Name], row.Argument)
		}
	}
	return of, nil
}

// inParts reads the rows of the sessions in several queries at once. The rows of one session stay
// together and in their order.
func inParts[T any](ctx context.Context, what string, sessions []int64, read func(context.Context, []int64) ([]T, error)) ([]T, error) {
	size := min(maxIDs, len(sessions)/readers+1)
	parts := slices.Collect(slices.Chunk(sessions, size))
	found := make([][]T, len(parts))
	var reads errgroup.Group
	for i, part := range parts {
		reads.Go(func() (err error) {
			found[i], err = read(ctx, part)
			return err
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, fmt.Errorf("read the %s: %w", what, err)
	}
	return slices.Concat(found...), nil
}
