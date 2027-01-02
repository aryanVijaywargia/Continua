package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// versionReader is the journal, or a transaction on it.
type versionReader interface {
	Policy(ctx context.Context, version int64) (journal.Policy, error)
}

// Version returns the document of a stored policy version.
func Version(ctx context.Context, reads versionReader, version int64) (*Document, error) {
	stored, err := reads.Policy(ctx, version)
	if err != nil {
		return nil, err
	}
	doc, err := recent.load(stored.Doc)
	if err != nil {
		return nil, fmt.Errorf("policy version %d: %w", version, err)
	}
	return doc, nil
}

// recent has the documents that the calls used last. Each call needs the one of its run inside of the
// write transaction that all calls share, and to parse a long one takes tens of milliseconds.
var recent documents

// documents keeps a few documents by their text. Nothing changes a Document after Load, so the calls
// can share it.
type documents struct {
	mu sync.Mutex
	// kept has the document of the last call first.
	kept []*Document
}

const keptDocuments = 8

func (k *documents) load(raw json.RawMessage) (*Document, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	at := slices.IndexFunc(k.kept, func(d *Document) bool { return bytes.Equal(d.raw, raw) })
	if at < 0 {
		doc, err := Load(raw)
		if err != nil {
			return nil, err
		}
		k.kept = slices.Insert(k.kept, 0, doc)
		k.kept = k.kept[:min(len(k.kept), keptDocuments)]
		return doc, nil
	}
	doc := k.kept[at]
	k.kept = slices.Insert(slices.Delete(k.kept, at, at+1), 0, doc)
	return doc, nil
}

// Names returns the server and the tool of the policy whose rules are for the step. The
// rules of an MCP tool are those of its server, and those of an SDK tool or step are under the
// server sdk. tool is "" for a step that no rule is for: a model call, a compensation, and a
// tool of an MCP server that is named sdk.
func Names(st *journal.Step) (server, tool string) {
	name := st.Tool
	server = SDKServer
	switch st.Kind {
	case journal.StepKindMCP:
		if st.Server == nil || *st.Server == SDKServer {
			return "", ""
		}
		server = *st.Server
	case journal.StepKindStep:
		name = st.StepName
	case journal.StepKindTool:
	case journal.StepKindModel, journal.StepKindUndo:
		return "", ""
	}
	if name == nil {
		return "", ""
	}
	return server, *name
}

// ForStep evaluates the policy version of the run for the call of the step with these arguments.
// found is false when no policy says anything about the call: the run has none, or no rule is for
// the step. A tool of an MCP server that is named sdk gets the defaults. ReadOnlyHint is that of
// Call.
func ForStep(
	ctx context.Context, reads versionReader, run *journal.Run, st *journal.Step, args json.RawMessage, readOnlyHint bool,
) (d Decision, found bool, err error) {
	server, tool := Names(st)
	if run.PolicyVersion == nil || tool == "" && st.Kind != journal.StepKindMCP {
		return Decision{}, false, nil
	}
	doc, err := Version(ctx, reads, *run.PolicyVersion)
	if err != nil {
		return Decision{}, false, err
	}
	if d, err = doc.Evaluate(&Call{Server: server, Tool: tool, Args: args, ReadOnlyHint: readOnlyHint}); err != nil {
		return Decision{}, false, fmt.Errorf("policy version %d: %w", *run.PolicyVersion, err)
	}
	return d, true, nil
}

// By names what decided, for a person: the rule, or a default.
func (d *Decision) By() string {
	if d.Rule == nil {
		return "a default"
	}
	return d.Rule.Place
}
