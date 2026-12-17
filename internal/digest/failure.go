package digest

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	errorPreviewMaxLength    = 120
	staleRuntimeThreshold    = 15 * time.Minute
	staleInactivityThreshold = 5 * time.Minute
	// abandonedCallMessage is the status message of the span of an engine step whose
	// call was abandoned before it went upstream (internal/engine/calls). The span
	// shows as failed, but nothing failed. Until #710 gives such a span its own status
	// or the attribute engine.call.abandoned=true, this exact text is the only mark.
	abandonedCallMessage = "The call did not go upstream."
)

type breadcrumbSegment struct {
	SpanID string `json:"span_id"`
	Name   string `json:"name"`
}

type failureAnalysis struct {
	PrimaryFailedSpanID string              `json:"primary_failed_span_id,omitempty"`
	FailedSpanCount     int                 `json:"failed_span_count"`
	ErrorEventCount     int                 `json:"error_event_count"`
	ErrorPreview        string              `json:"error_preview,omitempty"`
	FailureTimestamp    *time.Time          `json:"failure_timestamp,omitempty"`
	BreadcrumbPath      []breadcrumbSegment `json:"breadcrumb_path"`
	// InlineErrorPreviews holds the error preview of each failed span that has one,
	// by span id.
	InlineErrorPreviews map[string]string `json:"inline_error_previews"`
}

type staleTraceSignal struct {
	ShouldDisplay    bool       `json:"should_display"`
	LatestActivityAt *time.Time `json:"latest_activity_at,omitempty"`
	RuntimeMs        *int64     `json:"runtime_ms,omitempty"`
	InactivityMs     *int64     `json:"inactivity_ms,omitempty"`
}

func indexSpans(spans []Span) map[string]*Span {
	index := make(map[string]*Span, len(spans))
	for i := range spans {
		index[spans[i].SpanID] = &spans[i]
	}
	return index
}

func eventsBySpan(events []Event) map[string][]*Event {
	bySpan := make(map[string][]*Event)
	for i := range events {
		if events[i].SpanID != "" {
			bySpan[events[i].SpanID] = append(bySpan[events[i].SpanID], &events[i])
		}
	}
	return bySpan
}

// abandoned reports whether span is the span of an engine step whose call was
// abandoned.
func (in *Input) abandoned(span *Span) bool {
	return in.EngineRun && span.Status == statusFailed && span.ErrorMessage == abandonedCallMessage
}

// failed reports whether span failed. An abandoned call did not.
func (in *Input) failed(span *Span) bool {
	return span.Status == statusFailed && !in.abandoned(span)
}

// failedSpans returns the failed spans, the earliest failure first. Spans that
// tie keep their order in the input.
func failedSpans(in *Input) []*Span {
	var failed []*Span
	for i := range in.Spans {
		if in.failed(&in.Spans[i]) {
			failed = append(failed, &in.Spans[i])
		}
	}
	slices.SortStableFunc(failed, func(a, b *Span) int {
		if c := compareMissingLast(a.EndedAt, b.EndedAt); c != 0 {
			return c
		}
		return compareMissingLast(a.StartedAt, b.StartedAt)
	})
	return failed
}

func breadcrumbPath(span *Span, index map[string]*Span) []breadcrumbSegment {
	path := []breadcrumbSegment{}
	visited := make(map[string]bool)
	for current := span; current != nil && !visited[current.SpanID]; current = index[current.ParentSpanID] {
		path = append(path, breadcrumbSegment{SpanID: current.SpanID, Name: current.Name})
		visited[current.SpanID] = true
		if current.ParentSpanID == "" {
			break
		}
	}
	slices.Reverse(path)
	return path
}

// inlineErrorPreview is the first line of the span's error message or, when it has
// none, of its first error or exception event with a message.
func (in *Input) inlineErrorPreview(span *Span, events []*Event) string {
	if preview := errorPreview(in.redact(span.ErrorMessage)); preview != "" {
		return preview
	}
	for _, ev := range events {
		if ev.EventType != "error" && ev.EventType != "exception" {
			continue
		}
		if preview := errorPreview(in.redact(ev.Message)); preview != "" {
			return preview
		}
	}
	return ""
}

func analyzeFailures(in *Input, index map[string]*Span, bySpan map[string][]*Event) failureAnalysis {
	failed := failedSpans(in)
	analysis := failureAnalysis{
		FailedSpanCount:     len(failed),
		BreadcrumbPath:      []breadcrumbSegment{},
		InlineErrorPreviews: make(map[string]string),
	}
	for i := range in.Events {
		ev := &in.Events[i]
		ended := index[ev.SpanID]
		if isErrorEvent(ev) && (ev.EventType != "span_failed" || ended == nil || !in.abandoned(ended)) {
			analysis.ErrorEventCount++
		}
	}
	for _, span := range failed {
		if preview := in.inlineErrorPreview(span, bySpan[span.SpanID]); preview != "" {
			analysis.InlineErrorPreviews[span.SpanID] = preview
		}
	}
	if len(failed) == 0 {
		return analysis
	}

	primary := failed[0]
	analysis.PrimaryFailedSpanID = primary.SpanID
	analysis.ErrorPreview = analysis.InlineErrorPreviews[primary.SpanID]
	analysis.FailureTimestamp = primary.EndedAt
	analysis.BreadcrumbPath = breadcrumbPath(primary, index)
	return analysis
}

func evaluateStaleTrace(in *Input) staleTraceSignal {
	eventTimes := make([]*time.Time, len(in.Events))
	for i := range in.Events {
		eventTimes[i] = &in.Events[i].Timestamp
	}
	endTimes, startTimes := make([]*time.Time, len(in.Spans)), make([]*time.Time, len(in.Spans))
	for i := range in.Spans {
		endTimes[i], startTimes[i] = in.Spans[i].EndedAt, in.Spans[i].StartedAt
	}
	latest := cmp.Or(latestTime(eventTimes), latestTime(endTimes), latestTime(startTimes), in.TraceStartedAt)

	signal := staleTraceSignal{
		LatestActivityAt: latest,
		RuntimeMs:        elapsedMs(in.TraceStartedAt, in.Now),
		InactivityMs:     elapsedMs(latest, in.Now),
	}
	signal.ShouldDisplay = in.TraceStatus == statusRunning &&
		signal.RuntimeMs != nil && signal.InactivityMs != nil &&
		*signal.RuntimeMs >= staleRuntimeThreshold.Milliseconds() &&
		*signal.InactivityMs >= staleInactivityThreshold.Milliseconds()
	return signal
}

// errorPreview is the first non-empty line of value, cut to 120 UTF-16 units as
// the debugger cuts it.
func errorPreview(value string) string {
	for line := range strings.Lines(value) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		return shorten(line, errorPreviewMaxLength)
	}
	return ""
}

// shorten cuts text to maxLength UTF-16 units, the last three of them dots.
func shorten(text string, maxLength int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= maxLength {
		return text
	}
	return string(utf16.Decode(units[:maxLength-3])) + "..."
}

func compareMissingLast(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return cmp.Compare(a.UnixMilli(), b.UnixMilli())
	}
}

// latestTime returns the first of the latest times, or nil when every time is nil.
func latestTime(times []*time.Time) *time.Time {
	var latest *time.Time
	for _, t := range times {
		if t != nil && (latest == nil || t.UnixMilli() > latest.UnixMilli()) {
			latest = t
		}
	}
	return latest
}

func elapsedMs(since *time.Time, now time.Time) *int64 {
	if since == nil {
		return nil
	}
	elapsed := max(0, now.UnixMilli()-since.UnixMilli())
	return &elapsed
}
