package calls

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// TraceContext is the W3C trace context that a caller propagates.
type TraceContext struct {
	Traceparent string
	Baggage     string
}

// runBaggageKey is the W3C baggage entry that names the run of a call.
const runBaggageKey = "continua.run"

// traceparentPattern is version, trace id, parent span id and flags. A later version can
// have more fields after them.
var traceparentPattern = regexp.MustCompile(`^([0-9a-f]{2})-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}(-.*)?$`)

// parent returns the caller's trace and span. Both are nil without a valid traceparent:
// W3C tells a receiver to go on as if it got none.
func (tc *TraceContext) parent() (traceID, spanID *string) {
	if tc == nil {
		return nil, nil
	}
	m := traceparentPattern.FindStringSubmatch(tc.Traceparent)
	if len(m) == 0 || m[1] == "ff" || m[1] == "00" && m[4] != "" ||
		m[2] == strings.Repeat("0", 32) || m[3] == strings.Repeat("0", 16) {
		return nil, nil
	}
	return &m[2], &m[3]
}

// runID returns the run that the baggage names, or false.
func (tc *TraceContext) runID() (uuid.UUID, bool) {
	if tc == nil {
		return uuid.Nil, false
	}
	for member := range strings.SplitSeq(tc.Baggage, ",") {
		key, value, _ := strings.Cut(member, "=")
		if strings.TrimSpace(key) != runBaggageKey {
			continue
		}
		value, _, _ = strings.Cut(value, ";") // a member's properties
		id, err := uuid.Parse(strings.TrimSpace(value))
		return id, err == nil
	}
	return uuid.Nil, false
}

// RunHint is what tc says about the run of a call without a run id. The calls of one
// executor with the same hint join the same run, as long as it goes on. The hint is "" for
// the run that the executor is bound to.
func (tc *TraceContext) RunHint() string {
	if id, ok := tc.runID(); ok {
		return "run " + id.String()
	}
	if traceID, _ := tc.parent(); traceID != nil {
		return "trace " + *traceID
	}
	return ""
}

// newTraceID and newSpanID return ids in the form of OpenTelemetry's, which an exporter
// of the same trace uses.
func newTraceID() string { return randomHex(16) }
func newSpanID() string  { return randomHex(8) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}
