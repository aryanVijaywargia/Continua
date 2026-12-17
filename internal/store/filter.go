package store

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The limits of a search. They keep a search fast, and its LIKE patterns below the
// 50,000 bytes that SQLite takes.
const (
	// MaxSearchText is the most characters that a query, or a text value of a Filter, has.
	MaxSearchText = 1000
	// MaxFilters is the most filters of a search.
	MaxFilters = 50
	// MaxFilterValues is the most values of an OpIn filter.
	MaxFilterValues = 500
)

// checkSearchText reports why a search does not take text. Postgres has no text with a
// NUL character, and FTS5 ends a query at one.
func checkSearchText(text string) error {
	if utf8.RuneCountInString(text) > MaxSearchText {
		return fmt.Errorf("has more than %d characters", MaxSearchText)
	}
	if strings.ContainsRune(text, 0) {
		return errors.New("has a NUL character")
	}
	return nil
}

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

// FilterField names what a Filter tests: a trace or a span.
//
//   - Only a span has FieldKind, FieldModel and FieldProvider. A trace search keeps a
//     trace when one of its spans passes all of the filters on them.
//   - A trace and a span both have FieldStatus, FieldName, FieldStartTime,
//     FieldDurationMs, FieldTotalCost, FieldTokensIn and FieldTokensOut. Each search
//     tests what it returns: the trace search the trace, and the span search the span.
//     In a span search, the name with the prefix "trace_" tests the span's trace, such
//     as "trace_status".
//   - Only a trace has the other fields. A span search tests the span's trace.
type FilterField string

// The filter fields. Their names are those of the API, not of the columns.
const (
	FieldStatus      FilterField = "status" // completed, failed, or running for every other status
	FieldName        FilterField = "name"
	FieldUserID      FilterField = "user_id"
	FieldSessionID   FilterField = "session_id" // the session's id, not its external id
	FieldEnvironment FilterField = "environment"
	FieldRelease     FilterField = "release"
	FieldTags        FilterField = "tags"
	FieldStartTime   FilterField = "start_time" // for a trace without a start, the time the server received it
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

// filterOwner tells what has a field.
type filterOwner int

const (
	traceOnly filterOwner = iota
	spanOnly
	traceAndSpan
)

// filterSpec describes a field: the type of its value, what has it, whether only engine
// runs have it, and the values of an enum.
type filterSpec struct {
	typ    filterType
	owner  filterOwner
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
	FieldStatus:      {typ: enumFilter, owner: traceAndSpan, values: []string{"running", "completed", "failed"}},
	FieldName:        {typ: textFilter, owner: traceAndSpan},
	FieldUserID:      {typ: textFilter},
	FieldSessionID:   {typ: idFilter},
	FieldEnvironment: {typ: textFilter},
	FieldRelease:     {typ: textFilter},
	FieldTags:        {typ: tagsFilter},
	FieldStartTime:   {typ: timeFilter, owner: traceAndSpan},
	FieldDurationMs:  {typ: intFilter, owner: traceAndSpan},
	FieldTotalCost:   {typ: numberFilter, owner: traceAndSpan},
	FieldTokensIn:    {typ: intFilter, owner: traceAndSpan},
	FieldTokensOut:   {typ: intFilter, owner: traceAndSpan},
	FieldErrorCount:  {typ: intFilter},
	FieldKind: {typ: enumFilter, owner: spanOnly, values: []string{
		"llm", "tool", "chain", "agent", "retrieval", "embedding", "generation", "evaluator", "guardrail", "custom",
	}},
	FieldModel:    {typ: textFilter, owner: spanOnly},
	FieldProvider: {typ: textFilter, owner: spanOnly},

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
// not take, or a value of another type than the field's; or a list of filters or values
// past its limit.
type FilterError struct {
	// Index is the filter's position in its list.
	Index int
	Err   error
}

func (e *FilterError) Error() string { return fmt.Sprintf("filters[%d]: %v", e.Index, e.Err) }

func (e *FilterError) Unwrap() error { return e.Err }

// Condition is a valid Filter, which a store turns into SQL.
type Condition struct {
	// Field has no "trace_" prefix: OnSpan tells whether the condition tests a span or a
	// trace.
	Field  FilterField
	OnSpan bool
	Op     FilterOp
	// Values holds the value of eq, ne, gte, lte and contains, and the values of in, each
	// of the field's Go type: a string (an enum's in lowercase), an int64, a float64, a
	// time.Time or a uuid.UUID. exists has none.
	Values []any
	// Set is the value of exists: true keeps the rows where the field has a value.
	Set bool
}

// OnEngineRun reports whether c tests a field that only engine runs have. A search with
// such a condition keeps engine runs only, also for ne and exists false.
func (c *Condition) OnEngineRun() bool { return filterSpecs[c.Field].engine }

// ValidateTraceFilters returns the conditions of the filters of a trace search. It fails
// with a *FilterError on the first filter it cannot take.
func ValidateTraceFilters(filters []Filter) ([]Condition, error) {
	return validateFilters(filters, func(name FilterField) (FilterField, bool) {
		return name, filterSpecs[name].owner == spanOnly
	})
}

// ValidateSpanFilters returns the conditions of the filters of a span search, as
// ValidateTraceFilters does for a trace search.
func ValidateSpanFilters(filters []Filter) ([]Condition, error) {
	return validateFilters(filters, func(name FilterField) (FilterField, bool) {
		base, isTrace := strings.CutPrefix(string(name), "trace_")
		if field := FilterField(base); isTrace && filterSpecs[field].owner == traceAndSpan {
			return field, false
		}
		return name, filterSpecs[name].owner != traceOnly
	})
}

// validateFilters returns the conditions of filters. resolve returns the field that a
// name stands for in the search, and whether it tests a span.
func validateFilters(filters []Filter, resolve func(FilterField) (field FilterField, onSpan bool)) ([]Condition, error) {
	if len(filters) > MaxFilters {
		return nil, &FilterError{Index: MaxFilters, Err: fmt.Errorf("a search takes at most %d filters", MaxFilters)}
	}
	conditions := make([]Condition, len(filters))
	for i := range filters {
		field, onSpan := resolve(filters[i].Field)
		condition, err := filters[i].condition(field)
		if err != nil {
			return nil, &FilterError{Index: i, Err: err}
		}
		condition.OnSpan = onSpan
		conditions[i] = condition
	}
	return conditions, nil
}

// condition returns the condition of f on field. Its errors name the field as f does.
func (f *Filter) condition(field FilterField) (Condition, error) {
	spec, ok := filterSpecs[field]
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

	condition := Condition{Field: field, Op: f.Op}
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
		if len(values) > MaxFilterValues {
			return Condition{}, fmt.Errorf("in takes at most %d values", MaxFilterValues)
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

// convert returns value as the Go type of the field that the filter names field.
func (spec *filterSpec) convert(field FilterField, value any) (any, error) {
	text, isText := value.(string)
	number, isNumber := value.(float64)
	switch spec.typ {
	case textFilter, tagsFilter:
		if !isText {
			return nil, fmt.Errorf("field %s takes a string", field)
		}
		if err := checkSearchText(text); err != nil {
			return nil, fmt.Errorf("the value of field %s %w", field, err)
		}
		return text, nil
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
