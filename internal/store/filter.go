package store

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Filter is one condition of a trace or span search: Field Op Value, such as
// {status eq failed}. A search keeps the rows that pass all of its filters.
type Filter struct {
	Field FilterField
	Op    FilterOp
	// Value is a decoded JSON value: a string or a float64, a []any of them for OpIn, and
	// a bool or nil (true) for OpExists. A time is an RFC 3339 string and an id a UUID
	// string.
	Value any
}

// FilterField names what a Filter tests. Each field maps to one column expression in
// each store. FieldKind, FieldModel and FieldProvider test a span: a trace search keeps
// a trace when one of its spans passes all of the span filters. The other fields test
// the trace, in a span search the span's trace.
type FilterField string

// The filter fields. Their names are those of the API, not of the columns.
const (
	FieldStatus      FilterField = "status" // running, completed or failed, as the API reports a trace
	FieldName        FilterField = "name"
	FieldUserID      FilterField = "user_id"
	FieldSessionID   FilterField = "session_id" // the session's id, not its external id
	FieldEnvironment FilterField = "environment"
	FieldRelease     FilterField = "release"
	FieldTags        FilterField = "tags"
	FieldStartTime   FilterField = "start_time" // the start, or the time the server received the trace
	FieldDurationMs  FilterField = "duration_ms"
	FieldTotalCost   FilterField = "total_cost"
	FieldTokensIn    FilterField = "tokens_in"
	FieldTokensOut   FilterField = "tokens_out"
	FieldErrorCount  FilterField = "error_count"
	// FieldKind is the span's type (column spans.type) as the API reports it: SpanKind in
	// lower case.
	FieldKind                    FilterField = "kind"
	FieldModel                   FilterField = "model"
	FieldProvider                FilterField = "provider"
	FieldEngineRunID             FilterField = "engine_run_id"
	FieldEngineParentRunID       FilterField = "engine_parent_run_id"
	FieldEngineRootRunID         FilterField = "engine_root_run_id"
	FieldEngineInstanceKey       FilterField = "engine_instance_key"
	FieldEngineDefinitionName    FilterField = "engine_definition_name"
	FieldEngineDefinitionVersion FilterField = "engine_definition_version"
	FieldEngineRunStatus         FilterField = "engine_run_status"
	FieldEngineChildKey          FilterField = "engine_child_key"
	FieldEngineChildDepth        FilterField = "engine_child_depth"
	FieldEngineProjectionState   FilterField = "engine_projection_state"
)

// FilterOp is the comparison of a Filter. The ops a field takes depend on its type.
type FilterOp string

// The filter ops. ne keeps the rows where the field has no value; contains is a
// case-insensitive substring of a text field, and a member of tags; exists tests
// whether the field has a value.
const (
	OpEq       FilterOp = "eq"
	OpNe       FilterOp = "ne"
	OpIn       FilterOp = "in"
	OpGte      FilterOp = "gte"
	OpLte      FilterOp = "lte"
	OpContains FilterOp = "contains"
	OpExists   FilterOp = "exists"
)

// filterType is the type of a field's value. It decides the ops the field takes.
type filterType int

const (
	textFilter filterType = iota
	enumFilter
	idFilter
	intFilter
	numberFilter
	timeFilter
	tagsFilter
)

var filterOps = map[filterType][]FilterOp{
	textFilter:   {OpEq, OpNe, OpIn, OpContains, OpExists},
	enumFilter:   {OpEq, OpNe, OpIn},
	idFilter:     {OpEq, OpNe, OpIn, OpExists},
	intFilter:    {OpEq, OpNe, OpGte, OpLte},
	numberFilter: {OpEq, OpNe, OpGte, OpLte},
	timeFilter:   {OpGte, OpLte},
	tagsFilter:   {OpContains},
}

// filterSpec describes a field: the type of its value, whether it is a span's, whether
// only engine runs have it, and the values of an enum.
type filterSpec struct {
	typ    filterType
	span   bool
	engine bool
	values []string
}

var (
	engineRunStatuses = []string{
		"queued", "running", "waiting", "suspended", "quarantined", "completed", "failed", "cancelled", "terminated", "continued_as_new",
	}
	engineProjectionStates = []string{"up_to_date", "catching_up", "summary_only", "journal_expired"}
)

var filterSpecs = map[FilterField]filterSpec{
	FieldStatus:      {typ: enumFilter, values: []string{"running", "completed", "failed"}},
	FieldName:        {typ: textFilter},
	FieldUserID:      {typ: textFilter},
	FieldSessionID:   {typ: idFilter},
	FieldEnvironment: {typ: textFilter},
	FieldRelease:     {typ: textFilter},
	FieldTags:        {typ: tagsFilter},
	FieldStartTime:   {typ: timeFilter},
	FieldDurationMs:  {typ: intFilter},
	FieldTotalCost:   {typ: numberFilter},
	FieldTokensIn:    {typ: intFilter},
	FieldTokensOut:   {typ: intFilter},
	FieldErrorCount:  {typ: intFilter},
	FieldKind: {typ: enumFilter, span: true, values: []string{
		"llm", "tool", "chain", "agent", "retrieval", "embedding", "generation", "evaluator", "guardrail", "custom",
	}},
	FieldModel:    {typ: textFilter, span: true},
	FieldProvider: {typ: textFilter, span: true},

	FieldEngineRunID:             {typ: idFilter, engine: true},
	FieldEngineParentRunID:       {typ: idFilter, engine: true},
	FieldEngineRootRunID:         {typ: idFilter, engine: true},
	FieldEngineInstanceKey:       {typ: textFilter, engine: true},
	FieldEngineDefinitionName:    {typ: textFilter, engine: true},
	FieldEngineDefinitionVersion: {typ: textFilter, engine: true},
	FieldEngineRunStatus:         {typ: enumFilter, engine: true, values: engineRunStatuses},
	FieldEngineChildKey:          {typ: textFilter, engine: true},
	FieldEngineChildDepth:        {typ: intFilter, engine: true},
	FieldEngineProjectionState:   {typ: enumFilter, engine: true, values: engineProjectionStates},
}

// FilterError reports a Filter that names an unknown field, an op that its field does
// not take, or a value of another type than the field's.
type FilterError struct {
	// Index is the filter's position in its list.
	Index int
	Err   error
}

func (e *FilterError) Error() string { return fmt.Sprintf("filters[%d]: %v", e.Index, e.Err) }

func (e *FilterError) Unwrap() error { return e.Err }

// Condition is a Filter that ValidateFilters accepted, which a store turns into SQL.
type Condition struct {
	Field FilterField
	Op    FilterOp
	// Values holds the value of eq, ne, gte, lte and contains, and the values of in, each
	// of the field's Go type: a string (an enum's in lowercase), an int64, a float64, a
	// time.Time or a uuid.UUID. exists has none.
	Values []any
	// Set is the value of exists: true keeps the rows where the field has a value.
	Set bool
}

// OnSpan reports whether c tests a span rather than a trace.
func (c *Condition) OnSpan() bool { return filterSpecs[c.Field].span }

// OnEngineRun reports whether c tests a field that only engine runs have. A search with
// such a condition keeps engine runs only, also for ne and exists false.
func (c *Condition) OnEngineRun() bool { return filterSpecs[c.Field].engine }

// ValidateFilters returns the conditions of filters. It fails with a *FilterError on
// the first filter it cannot take.
func ValidateFilters(filters []Filter) ([]Condition, error) {
	conditions := make([]Condition, len(filters))
	for i := range filters {
		condition, err := filters[i].condition()
		if err != nil {
			return nil, &FilterError{Index: i, Err: err}
		}
		conditions[i] = condition
	}
	return conditions, nil
}

func (f *Filter) condition() (Condition, error) {
	spec, ok := filterSpecs[f.Field]
	if !ok {
		return Condition{}, fmt.Errorf("unknown field %q", f.Field)
	}
	ops := filterOps[spec.typ]
	if !slices.Contains(ops, f.Op) {
		names := make([]string, len(ops))
		for i, op := range ops {
			names[i] = string(op)
		}
		return Condition{}, fmt.Errorf("field %s takes the ops %s, not %q", f.Field, strings.Join(names, ", "), f.Op)
	}

	condition := Condition{Field: f.Field, Op: f.Op}
	switch f.Op {
	case OpExists:
		condition.Set = true
		if f.Value != nil {
			if condition.Set, ok = f.Value.(bool); !ok {
				return Condition{}, errors.New("exists takes true or false")
			}
		}
	case OpIn:
		values, ok := f.Value.([]any)
		if !ok || len(values) == 0 {
			return Condition{}, errors.New("in takes a non-empty list")
		}
		for _, value := range values {
			converted, err := spec.convert(f.Field, value)
			if err != nil {
				return Condition{}, err
			}
			condition.Values = append(condition.Values, converted)
		}
	default:
		converted, err := spec.convert(f.Field, f.Value)
		if err != nil {
			return Condition{}, err
		}
		condition.Values = []any{converted}
	}
	return condition, nil
}

// convert returns value as the Go type of field.
func (spec *filterSpec) convert(field FilterField, value any) (any, error) {
	text, isText := value.(string)
	number, isNumber := value.(float64)
	switch spec.typ {
	case textFilter, tagsFilter:
		if isText {
			return text, nil
		}
		return nil, fmt.Errorf("field %s takes a string", field)
	case enumFilter:
		if text = strings.ToLower(text); isText && slices.Contains(spec.values, text) {
			return text, nil
		}
		return nil, fmt.Errorf("field %s takes one of %s", field, strings.Join(spec.values, ", "))
	case idFilter:
		if id, err := uuid.Parse(text); isText && err == nil {
			return id, nil
		}
		return nil, fmt.Errorf("field %s takes a UUID", field)
	case intFilter:
		// 2^63 is the first float64 past the int64 range.
		if isNumber && number == math.Trunc(number) && math.Abs(number) < 1<<63 {
			return int64(number), nil
		}
		return nil, fmt.Errorf("field %s takes a whole number", field)
	case numberFilter:
		if isNumber {
			return number, nil
		}
		return nil, fmt.Errorf("field %s takes a number", field)
	default: // timeFilter
		if at, err := time.Parse(time.RFC3339Nano, text); isText && err == nil {
			return at, nil
		}
		return nil, fmt.Errorf("field %s takes an RFC 3339 time", field)
	}
}
