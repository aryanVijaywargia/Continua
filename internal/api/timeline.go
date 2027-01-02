package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/store"
)

const (
	defaultTimelineLimit = int32(100)
	maxTimelineLimit     = int32(500)

	timelinePhaseStarted = iota
	timelinePhaseTerminal
)

var errInvalidTimelineCursor = errors.New("invalid timeline cursor")

type timelineEntry struct {
	event            TimelineEvent
	cursorTimestamp  time.Time
	explicitSequence *int32
	syntheticPhase   int
	// spanID is the internal id of the span of a synthetic event. A cursor shows it, and
	// the id that the producer sent can hold a secret.
	spanID uuid.UUID
}

// timelineCursor is the position of the last entry a page covered. A page resumes at the
// first entry after that position, so a cursor stays valid when the entry it was issued for
// changes type or disappears (#383).
type timelineCursor struct {
	CursorTimestamp string `json:"cts"`
	Source          string `json:"src"`
	Sequence        *int32 `json:"seq,omitempty"`
	Phase           int    `json:"ph,omitempty"`
	Key             string `json:"key"`
}

// timelinePosition is an entry's place in cursor order: cursor timestamp, then source, then
// the explicit event's sequence or the synthetic event's phase, then key. The key is the
// explicit event's id or the internal id of the synthetic event's span.
type timelinePosition struct {
	timestamp time.Time
	source    TimelineEventSource
	sequence  *int32
	phase     int
	key       string
}

type paginatedTimelineEntries struct {
	page       []timelineEntry
	hasMore    bool
	nextCursor *string
	pollCursor *string
}

func buildTimelineEntries(explicitEvents []store.SpanEvent, spans []store.SpanSummary) []timelineEntry {
	spanNames := make(map[string]string, len(spans))
	entries := make([]timelineEntry, 0, len(explicitEvents)+(len(spans)*2))

	for i := range spans {
		spanNames[spans[i].SpanID] = spans[i].Name
	}

	for i := range explicitEvents {
		var spanName *string
		if name, ok := spanNames[explicitEvents[i].SpanID]; ok {
			nameCopy := name
			spanName = &nameCopy
		}

		entries = append(entries, timelineEntry{
			event:            explicitTimelineEventToAPI(&explicitEvents[i], spanName),
			cursorTimestamp:  explicitEvents[i].CreatedAt,
			explicitSequence: explicitEvents[i].Sequence,
		})
	}

	for i := range spans {
		entries = append(entries, syntheticTimelineEntriesFromSpan(&spans[i])...)
	}

	return entries
}

func syntheticTimelineEntriesFromSpan(sp *store.SpanSummary) []timelineEntry {
	entries := make([]timelineEntry, 0, 2)

	if !sp.StartTime.IsZero() {
		entries = append(entries, timelineEntry{
			event:           syntheticTimelineEventToAPI(sp, TimelineEventTypeSpanStarted, sp.StartTime),
			cursorTimestamp: sp.CreatedAt,
			syntheticPhase:  timelinePhaseStarted,
			spanID:          sp.ID,
		})
	}

	if sp.EndTime == nil {
		return entries
	}

	// The terminal event sorts by the span's last write, not by its creation. A span that
	// was created before a poll cursor and ends after it then sorts after that cursor, so
	// the next poll returns it (#330).
	switch sp.Status {
	case "completed":
		entries = append(entries, timelineEntry{
			event:           syntheticTimelineEventToAPI(sp, TimelineEventTypeSpanCompleted, *sp.EndTime),
			cursorTimestamp: sp.UpdatedAt,
			syntheticPhase:  timelinePhaseTerminal,
			spanID:          sp.ID,
		})
	case "failed", "error":
		entries = append(entries, timelineEntry{
			event:           syntheticTimelineEventToAPI(sp, TimelineEventTypeSpanFailed, *sp.EndTime),
			cursorTimestamp: sp.UpdatedAt,
			syntheticPhase:  timelinePhaseTerminal,
			spanID:          sp.ID,
		})
	}

	return entries
}

func paginateTimelineEntries(entries []timelineEntry, after *string, limit int) (paginatedTimelineEntries, error) {
	cursorOrdered := append([]timelineEntry(nil), entries...)
	sortTimelineEntriesByCursor(cursorOrdered)

	startIndex := 0
	if after != nil {
		cursor, err := decodeTimelineCursor(*after)
		if err != nil {
			return paginatedTimelineEntries{}, errInvalidTimelineCursor
		}

		startIndex = sort.Search(len(cursorOrdered), func(i int) bool {
			return compareTimelinePositions(cursorOrdered[i].position(), cursor) > 0
		})
	}

	endIndex := startIndex + limit
	if endIndex > len(cursorOrdered) {
		endIndex = len(cursorOrdered)
	}

	pageCursorOrdered := append([]timelineEntry(nil), cursorOrdered[startIndex:endIndex]...)
	pageDisplayOrdered := append([]timelineEntry(nil), pageCursorOrdered...)
	sortTimelineEntriesByDisplay(pageDisplayOrdered)

	hasMore := endIndex < len(cursorOrdered)
	var nextCursor *string
	if hasMore && len(pageCursorOrdered) > 0 {
		cursor := encodeTimelineCursor(&pageCursorOrdered[len(pageCursorOrdered)-1])
		nextCursor = &cursor
	}

	return paginatedTimelineEntries{
		page:       pageDisplayOrdered,
		hasMore:    hasMore,
		nextCursor: nextCursor,
		pollCursor: timelinePollCursor(pageCursorOrdered, after),
	}, nil
}

func sortTimelineEntriesByDisplay(entries []timelineEntry) {
	sortTimelineEntries(entries, compareTimelineEntriesByDisplay)
}

func sortTimelineEntriesByCursor(entries []timelineEntry) {
	sortTimelineEntries(entries, compareTimelineEntriesByCursor)
}

func sortTimelineEntries(entries []timelineEntry, compare func(a, b *timelineEntry) int) {
	sort.SliceStable(entries, func(i, j int) bool {
		return compare(&entries[i], &entries[j]) < 0
	})
}

func compareTimelineEntriesByDisplay(a, b *timelineEntry) int {
	if cmp := compareTimes(a.event.Timestamp, b.event.Timestamp); cmp != 0 {
		return cmp
	}
	if cmp := compareTimelineSources(a.event.Source, b.event.Source); cmp != 0 {
		return cmp
	}

	switch {
	case a.event.Source == Explicit && b.event.Source == Explicit:
		if cmp := compareNullableInt32(a.explicitSequence, b.explicitSequence); cmp != 0 {
			return cmp
		}
	case a.event.Source == Synthetic && b.event.Source == Synthetic:
		if cmp := compareInts(a.syntheticPhase, b.syntheticPhase); cmp != 0 {
			return cmp
		}
	}

	return compareStrings(a.event.Id, b.event.Id)
}

func compareTimelineEntriesByCursor(a, b *timelineEntry) int {
	return compareTimelinePositions(a.position(), b.position())
}

func (e *timelineEntry) position() timelinePosition {
	if e.event.Source == Explicit {
		return timelinePosition{
			timestamp: e.cursorTimestamp,
			source:    Explicit,
			sequence:  e.explicitSequence,
			key:       e.event.Id,
		}
	}
	return timelinePosition{
		timestamp: e.cursorTimestamp,
		source:    Synthetic,
		phase:     e.syntheticPhase,
		key:       e.spanID.String(),
	}
}

func compareTimelinePositions(a, b timelinePosition) int {
	if cmp := compareTimes(a.timestamp, b.timestamp); cmp != 0 {
		return cmp
	}
	if cmp := compareTimelineSources(a.source, b.source); cmp != 0 {
		return cmp
	}
	if cmp := compareNullableInt32(a.sequence, b.sequence); cmp != 0 {
		return cmp
	}
	if cmp := compareInts(a.phase, b.phase); cmp != 0 {
		return cmp
	}
	return compareStrings(a.key, b.key)
}

func compareTimelineSources(a, b TimelineEventSource) int {
	return compareInts(timelineSourceRank(a), timelineSourceRank(b))
}

func timelineSourceRank(source TimelineEventSource) int {
	if source == Explicit {
		return 0
	}
	return 1
}

func compareNullableInt32(a, b *int32) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	default:
		return compareInts(int(*a), int(*b))
	}
}

func compareTimes(a, b time.Time) int {
	switch {
	case a.Before(b):
		return -1
	case a.After(b):
		return 1
	default:
		return 0
	}
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func timelinePollCursor(pageCursorOrdered []timelineEntry, after *string) *string {
	if len(pageCursorOrdered) > 0 {
		cursor := encodeTimelineCursor(&pageCursorOrdered[len(pageCursorOrdered)-1])
		return &cursor
	}
	if after == nil || *after == "" {
		return nil
	}

	cursor := *after
	return &cursor
}

func encodeTimelineCursor(entry *timelineEntry) string {
	position := entry.position()
	payload, _ := json.Marshal(timelineCursor{
		CursorTimestamp: position.timestamp.UTC().Format(time.RFC3339Nano),
		Source:          string(position.source),
		Sequence:        position.sequence,
		Phase:           position.phase,
		Key:             position.key,
	})

	return base64.RawURLEncoding.EncodeToString(payload)
}

func decodeTimelineCursor(raw string) (timelinePosition, error) {
	if raw == "" {
		return timelinePosition{}, errInvalidTimelineCursor
	}

	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return timelinePosition{}, errInvalidTimelineCursor
	}

	var cursor timelineCursor
	if err := json.Unmarshal(decoded, &cursor); err != nil {
		return timelinePosition{}, errInvalidTimelineCursor
	}

	if cursor.Key == "" {
		return timelinePosition{}, errInvalidTimelineCursor
	}
	if cursor.Source != string(Explicit) && cursor.Source != string(Synthetic) {
		return timelinePosition{}, errInvalidTimelineCursor
	}
	timestamp, err := time.Parse(time.RFC3339Nano, cursor.CursorTimestamp)
	if err != nil {
		return timelinePosition{}, errInvalidTimelineCursor
	}

	return timelinePosition{
		timestamp: timestamp,
		source:    TimelineEventSource(cursor.Source),
		sequence:  cursor.Sequence,
		phase:     cursor.Phase,
		key:       cursor.Key,
	}, nil
}
