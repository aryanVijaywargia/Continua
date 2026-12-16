// Package digest builds agent-sized views of one trace. Its analyses are a Go port
// of the debugger's: web/src/utils/failureAnalysis.ts, retrySafety.ts and
// waitStallAnalysis.ts. Given the spans and timeline events that the API returns,
// both give the same findings; the Go and Vitest parity tests run the fixtures in
// testdata/parity through each side.
package digest

import (
	"cmp"
	"slices"
	"time"
)

const (
	maxRootCauseCandidates = 5
	maxFailingSpans        = 10
)

// Input is what the trace detail page gives its analyses.
type Input struct {
	// TraceStatus is RUNNING, COMPLETED or FAILED.
	TraceStatus    string     `json:"trace_status"`
	TraceStartedAt *time.Time `json:"trace_started_at,omitempty"`
	// EngineWaitKind is the kind of the wait that the trace's waiting engine run
	// declares, or "" when there is none.
	EngineWaitKind string    `json:"engine_wait_kind,omitempty"`
	Now            time.Time `json:"now"`
	Spans          []Span    `json:"spans"`
	Events         []Event   `json:"events"`
}

// Digest is the outline of one trace.
type Digest struct {
	FailedSpanCount int
	ErrorEventCount int
	// Failure is the earliest failed span, or nil when no span failed.
	Failure             *Failure
	RootCauseCandidates []SpanFinding
	FailingSpans        []SpanFinding
	// RetrySafety is nil unless the trace failed.
	RetrySafety *RetrySafety
	// WaitStall is nil unless the trace is running.
	WaitStall   *WaitStall
	SlowestPath []SpanFinding
}

// Failure is the earliest failed span and its ancestors, from the root down.
type Failure struct {
	Span       SpanFinding
	FailedAt   *time.Time
	Breadcrumb []SpanFinding
}

// RetrySafety is the retry-safety assessment of a failed trace.
type RetrySafety struct {
	RetrySafetyAssessment
	Explanation string
	Span        *SpanFinding
}

// WaitStall is the wait assessment of a running trace.
type WaitStall struct {
	WaitStallAssessment
	// WaitKind is the kind of a declared wait, or "".
	WaitKind string
	Span     *SpanFinding
}

// SpanFinding is a span in the digest with what the analyses say about it.
type SpanFinding struct {
	Span *Span
	// Duration is nil when the span has no duration yet.
	Duration     *time.Duration
	ErrorPreview string
	// RetrySafety is the retry-safety classification of a failed span in a failed
	// trace, or "".
	RetrySafety string
}

// analysis is the findings of every analysis, as a parity fixture expects them.
type analysis struct {
	Failure     failureAnalysis      `json:"failure"`
	Stale       staleTraceSignal     `json:"stale"`
	RetrySafety retrySafetyAnalysis  `json:"retry_safety"`
	WaitStall   *WaitStallAssessment `json:"wait_stall,omitempty"`
	OpenWaits   []string             `json:"open_waits"`
}

type analyzer struct {
	in    *Input
	index map[string]*Span
	waits []*openWait
	analysis
}

func analyze(in *Input) *analyzer {
	index := indexSpans(in.Spans)
	bySpan := eventsBySpan(in.Events)
	a := &analyzer{in: in, index: index, waits: openWaits(in.Events)}
	a.Failure = analyzeFailures(in, index, bySpan)
	a.Stale = evaluateStaleTrace(in)
	a.RetrySafety = analyzeRetrySafety(in.Spans, bySpan)
	a.WaitStall = classifyRunningTrace(in, index, a.waits, a.Stale)
	a.OpenWaits = make([]string, len(a.waits))
	for i, wait := range a.waits {
		a.OpenWaits[i] = wait.event.ID
	}
	return a
}

// Build analyzes a trace and returns its outline.
func Build(in *Input) *Digest {
	a := analyze(in)
	failed := failedSpans(in.Spans)
	candidates := rootCauseCandidates(failed)
	d := &Digest{
		FailedSpanCount:     a.Failure.FailedSpanCount,
		ErrorEventCount:     a.Failure.ErrorEventCount,
		RootCauseCandidates: a.findings(candidates[:min(len(candidates), maxRootCauseCandidates)]),
		FailingSpans:        a.findings(failed[:min(len(failed), maxFailingSpans)]),
		SlowestPath:         a.findings(a.slowestPath()),
	}
	if len(failed) > 0 {
		breadcrumb := make([]*Span, len(a.Failure.BreadcrumbPath))
		for i, segment := range a.Failure.BreadcrumbPath {
			breadcrumb[i] = a.index[segment.SpanID]
		}
		d.Failure = &Failure{
			Span:       a.finding(failed[0]),
			FailedAt:   a.Failure.FailureTimestamp,
			Breadcrumb: a.findings(breadcrumb),
		}
	}
	if in.TraceStatus == statusFailed {
		d.RetrySafety = &RetrySafety{
			RetrySafetyAssessment: a.RetrySafety.Trace,
			Explanation:           retryReasonExplanations[a.RetrySafety.Trace.Reason],
			Span:                  a.findingByID(a.RetrySafety.Trace.DecisiveSpanID),
		}
	}
	if a.WaitStall != nil {
		d.WaitStall = &WaitStall{
			WaitStallAssessment: *a.WaitStall,
			WaitKind:            a.declaredWaitKind(),
			Span:                a.findingByID(a.WaitStall.DecisiveSpanID),
		}
	}
	return d
}

func (a *analyzer) declaredWaitKind() string {
	if len(a.waits) > 0 {
		return a.waits[len(a.waits)-1].kind
	}
	return a.in.EngineWaitKind
}

func (a *analyzer) findings(spans []*Span) []SpanFinding {
	findings := make([]SpanFinding, len(spans))
	for i, span := range spans {
		findings[i] = a.finding(span)
	}
	return findings
}

func (a *analyzer) findingByID(spanID string) *SpanFinding {
	span, ok := a.index[spanID]
	if !ok {
		return nil
	}
	finding := a.finding(span)
	return &finding
}

func (a *analyzer) finding(span *Span) SpanFinding {
	finding := SpanFinding{
		Span:         span,
		Duration:     a.duration(span),
		ErrorPreview: a.Failure.InlineErrorPreviews[span.SpanID],
	}
	if a.in.TraceStatus == statusFailed {
		finding.RetrySafety = a.RetrySafety.Spans[span.SpanID].Classification
	}
	return finding
}

// rootCauseCandidates returns the failed spans with no failed child: the failure
// started in them, not in a span they called.
func rootCauseCandidates(failed []*Span) []*Span {
	failedParents := make(map[string]bool, len(failed))
	for _, span := range failed {
		failedParents[span.ParentSpanID] = true
	}
	var candidates []*Span
	for _, span := range failed {
		if !failedParents[span.SpanID] {
			candidates = append(candidates, span)
		}
	}
	return candidates
}

// slowestPath returns the slowest root span, then its slowest child, and so on
// down. A span whose parent is not in the trace is a root. Of equal durations, the
// first span wins.
func (a *analyzer) slowestPath() []*Span {
	children := make(map[string][]*Span)
	for i := range a.in.Spans {
		span := &a.in.Spans[i]
		parent := span.ParentSpanID
		if a.index[parent] == nil {
			parent = ""
		}
		children[parent] = append(children[parent], span)
	}

	var path []*Span
	for siblings := children[""]; len(siblings) > 0; siblings = children[path[len(path)-1].SpanID] {
		path = append(path, slices.MaxFunc(siblings, func(x, y *Span) int {
			return cmp.Compare(derefDuration(a.duration(x)), derefDuration(a.duration(y)))
		}))
	}
	return path
}

// duration is the time the span took, or has taken so far in a running trace. It is
// nil for a span that did not start, or that a finished trace left open.
func (a *analyzer) duration(span *Span) *time.Duration {
	var took time.Duration
	switch {
	case span.LatencyMs != nil:
		took = time.Duration(*span.LatencyMs) * time.Millisecond
	case span.StartedAt == nil:
		return nil
	case span.EndedAt != nil:
		took = span.EndedAt.Sub(*span.StartedAt)
	case a.in.TraceStatus == statusRunning:
		took = a.in.Now.Sub(*span.StartedAt)
	default:
		return nil
	}
	return &took
}

func derefDuration(d *time.Duration) time.Duration {
	if d == nil {
		return 0
	}
	return *d
}
