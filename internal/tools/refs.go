package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// maxRefName bounds the name in a Ref, in bytes.
const maxRefName = 120

// Ref names one trace, span, session or engine run of a tool result.
type Ref struct {
	// Kind is trace, span, session or run.
	Kind string `json:"kind"`
	// TraceID is the trace of a span or of an engine run.
	TraceID string `json:"trace_id,omitempty"`
	// ID is the entity's id; for a span it is the span_id.
	ID string `json:"id"`
	// Name is cut when it is long.
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
}

// URL returns the console link of the entity, in its project: /traces/{id},
// /sessions/{id}, /traces/{trace_id}?span={span_id} for a span, or /engine/runs?run={id}
// for an engine run. The page of the runs on Postgres selects a run by its trace (#462).
func (r *Ref) URL(projectID uuid.UUID) string {
	query := url.Values{"project_id": {projectID.String()}}
	if r.Kind == "run" {
		query.Set("run", r.ID)
		query.Set("trace", r.TraceID)
		return "/engine/runs?" + query.Encode()
	}
	page, id := "/traces/", r.ID
	switch r.Kind {
	case "session":
		page = "/sessions/"
	case "span":
		query.Set("span", r.ID)
		id = r.TraceID
	}
	return page + url.PathEscape(id) + "?" + query.Encode()
}

// entityRef returns the Ref of obj, an entity of the kind. It reports false when obj
// lacks an id.
func entityRef(kind string, obj map[string]any) (Ref, bool) {
	ref := Ref{Kind: kind}
	ref.Name, _ = obj["name"].(string)
	ref.Status, _ = obj["status"].(string)
	if kind == "trace" || kind == "session" {
		ref.ID, _ = obj["id"].(string)
		return ref, ref.ID != ""
	}
	ref.TraceID, _ = obj["trace_id"].(string)
	if kind == "run" {
		ref.ID, _ = obj["id"].(string)
		return ref, ref.ID != "" && ref.TraceID != ""
	}
	if ref.Name == "" {
		// A timeline event has the name of its span.
		ref.Name, _ = obj["span_name"].(string)
	}
	ref.ID, _ = obj["span_id"].(string)
	return ref, ref.ID != "" && ref.TraceID != ""
}

// CutRefName returns name cut to the length of the name of a Ref.
func CutRefName(name string) string {
	if len(name) > maxRefName {
		return strings.ToValidUTF8(name[:maxRefName], "") + "…"
	}
	return name
}

// Refs returns the entities that result, a result of the tool, names by id: the tool's
// Entities, the engine run of each trace, and every object with a trace_id and a
// span_id. It does not look inside an untrusted envelope, so a payload cannot add one. The
// ids that flatten keeps beside the text of an entity do count.
func (t *Tool) Refs(result json.RawMessage) ([]Ref, error) {
	dec := json.NewDecoder(bytes.NewReader(result))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("decode the result of %s: %w", t.Name, err)
	}
	var refs []Ref
	seen := map[Ref]bool{}
	add := func(ref Ref) {
		ref.Name = CutRefName(ref.Name)
		key := Ref{Kind: ref.Kind, TraceID: ref.TraceID, ID: ref.ID}
		if !seen[key] {
			seen[key] = true
			refs = append(refs, ref)
		}
	}
	for _, e := range t.Entities {
		visit(root, e.Path, func(v any) any {
			obj, _ := v.(map[string]any)
			ref, ok := entityRef(e.Kind, obj)
			if !ok {
				return v
			}
			add(ref)
			if e.Kind != "trace" {
				return v
			}
			if engine, ok := obj["engine"].(map[string]any); ok {
				if run, ok := engineRunRef(ref.ID, engine); ok {
					add(run)
				}
			}
			if id, _ := obj["run_id"].(string); id != "" {
				add(Ref{Kind: "run", TraceID: ref.ID, ID: id, Name: ref.Name})
			}
			return v
		})
	}
	walkSpans(root, add)
	return refs, nil
}

func engineRunRef(traceID string, engine map[string]any) (Ref, bool) {
	ref := Ref{Kind: "run", TraceID: traceID}
	ref.ID, _ = engine["run_id"].(string)
	ref.Name, _ = engine["definition_name"].(string)
	ref.Status, _ = engine["status"].(string)
	return ref, ref.ID != ""
}

func walkSpans(v any, add func(Ref)) {
	switch x := v.(type) {
	case map[string]any:
		if x["untrusted"] == true && x["source"] != flatSource {
			return
		}
		if ref, ok := entityRef("span", x); ok {
			add(ref)
		}
		for _, k := range slices.Sorted(maps.Keys(x)) {
			walkSpans(x[k], add)
		}
	case []any:
		for _, item := range x {
			walkSpans(item, add)
		}
	}
}
