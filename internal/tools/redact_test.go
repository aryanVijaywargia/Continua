package tools_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
)

// apiKey has a word of its placeholder in it.
const apiKey = "sk-proj-SECRET-Cd34Ef56Gh78Ij90Kl12"

// callRedacted is call with redaction on and, as over /v1/mcp, a new redactor.
func (w *world) callRedacted(t *testing.T, name string, args map[string]any) map[string]any {
	t.Helper()
	raw, err := tools.NewDispatcher(w.router, tools.Redact(redact.New().Redact)).
		Call(context.Background(), w.project.ID, name, mustJSON(t, args))
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal(raw, &result))
	return result
}

// seedSecrets writes n traces whose fields hide apiKey, each with the visible word that
// keeps its turn in every field: "even" or "odd".
func (w *world) seedSecrets(t *testing.T, n int) {
	t.Helper()
	batch := &ingest.IngestRequest{BatchKey: "secrets"}
	for i := range n {
		word := []string{"even", "odd"}[i%2]
		id := word + " " + apiKey + " " + string(rune('A'+i/26)) + string(rune('a'+i%26))
		text := word + " call with " + apiKey
		start := t0.Add(time.Duration(i) * time.Second)
		batch.Traces = append(batch.Traces, ingest.TraceInput{
			TraceID: id, SessionID: &id, Name: &text, UserID: &text, Environment: &text, Release: &text, Tags: []string{text}, StartTime: &start,
		})
		batch.Spans = append(batch.Spans, ingest.SpanInput{
			TraceID: id, SpanID: id, Name: text, Model: &text, Provider: &text, StatusMessage: &text, StartTime: start,
		})
	}
	w.seed(t, w.project.ID, batch)
}

// No search tells whether a secret holds a text: a right guess gets the answer of a wrong
// one, in full, so also the same total and cursor.
func TestCall_RedactedSearchAnswersNoGuess(t *testing.T) {
	w := newWorld(t)
	w.seedSecrets(t, 4)
	contains := func(field string) func(string) map[string]any {
		return func(guess string) map[string]any {
			return map[string]any{"query": "call", "filters": []any{map[string]any{"field": field, "op": "contains", "value": guess}}}
		}
	}
	query := func(guess string) map[string]any { return map[string]any{"query": guess} }
	q := func(guess string) map[string]any { return map[string]any{"q": guess} }
	searches := map[string][]func(string) map[string]any{
		"list_traces": {q}, "list_sessions": {q}, "search_traces": {query}, "search_spans": {query},
	}
	for _, field := range []string{"name", "user_id", "environment", "release", "model", "provider"} {
		searches["search_traces"] = append(searches["search_traces"], contains(field))
		searches["search_spans"] = append(searches["search_spans"], contains(field))
	}
	searches["search_spans"] = append(searches["search_spans"], contains("trace_name"))
	searches["search_traces"] = append(searches["search_traces"], func(guess string) map[string]any {
		args := contains("name")(guess)
		delete(args, "query")
		return args
	})

	// Parts of the secret, with and without the text before it.
	guesses := []string{"sk-p", "sk-proj", "proj", "secret", "Cd34E", "CD34EF56GH78IJ90KL12", "with sk", "with sk-proj", "call proj"}
	for name, builds := range searches {
		for i, build := range builds {
			miss := w.callRedacted(t, name, build("wrongguess"))
			assert.NotEqual(t, miss, w.callRedacted(t, name, build("odd")), "%s %d finds no visible text", name, i)
			for _, guess := range guesses {
				assert.Equal(t, miss, w.callRedacted(t, name, build(guess)), "%s %d: %q", name, i, guess)
			}
		}
	}
	found := w.callRedacted(t, "find_in_trace", map[string]any{
		"id": testutil.TraceByExternalID(t, w.store, w.project.ID, "even "+apiKey+" Aa").ID, "pattern": "sk-|Cd34|90Kl",
	})
	assert.Empty(t, found["matches"])
}

// The other ways in which an answer could tell that a secret holds the query: a visible id
// that holds it by chance, words that stand apart in the visible text, and the order.
func TestCall_RedactedSearchHidesWhereItMatched(t *testing.T) {
	w := newWorld(t)
	seed := func(id, user, message string, start time.Time) string {
		w.seed(t, w.project.ID, &ingest.IngestRequest{
			BatchKey: id + user,
			Traces: []ingest.TraceInput{{
				TraceID: id, SessionID: &id, UserID: &user, StartTime: &start,
				SessionContext: ingest.SessionContextInput{Name: testutil.StrPtr("amazed corp"), UserID: &user},
			}},
			Spans: []ingest.SpanInput{{TraceID: id, SpanID: id, Name: "run", StatusMessage: &message, StartTime: start}},
		})
		return testutil.TraceByExternalID(t, w.store, w.project.ID, id).ID.String()
	}
	older := seed("older", "zed@example.com", "zed corp zed-corp@example.com zed@example.com", t0)
	seed("newer", "nobody", "zed corp", t0.Add(time.Second))
	part := older[24:27]
	seed("older", "x"+part+"y@example.com", "zed corp", t0)

	for name, args := range map[string][]string{
		"list_traces": {"q", "traces"}, "search_traces": {"query", "traces"}, "list_sessions": {"q", "sessions"}, "search_spans": {"query", "spans"},
	} {
		found := func(query string) []any {
			rows := []any{}
			for _, item := range w.callRedacted(t, name, map[string]any{args[0]: query})[args[1]].([]any) {
				row := item.(map[string]any)
				for _, id := range []string{"external_id", "span_id", "session_external_id"} {
					if row[id] != nil {
						rows = append(rows, row[id])
						break
					}
				}
			}
			return rows
		}
		assert.Equal(t, []any{"newer", "older"}, found("zed"), "%s is newest first", name)
		assert.NotEqual(t, []any{"older"}, found("zed-corp"), name)
		if args[1] == "traces" {
			assert.Empty(t, found(part), name)
			assert.Equal(t, []any{"older"}, found(older[24:]), name)
		}
	}
}

// One span must pass all the span filters of a trace search, with its visible text: a trace
// does not stay because one span shows the text and another one hides it and passes the rest.
func TestCall_RedactedSearchTestsAllFiltersOfOneSpan(t *testing.T) {
	w := newWorld(t)
	span := func(trace, id, kind, model string, provider *string) ingest.SpanInput {
		return ingest.SpanInput{TraceID: trace, SpanID: id, Name: "call", Type: &kind, Model: &model, Provider: provider, StartTime: t0}
	}
	acme := testutil.StrPtr("acme")
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "span filters", Traces: []ingest.TraceInput{{TraceID: "split"}, {TraceID: "whole"}}, Spans: []ingest.SpanInput{
		span("split", "shown", "tool", "zed-large", nil),
		span("split", "hidden", "llm", "zed@example.com", acme),
		span("whole", "both", "llm", "zed-large", acme),
	}})
	for name, filter := range map[string]map[string]any{
		"eq":     {"field": "kind", "op": "eq", "value": "llm"},
		"ne":     {"field": "kind", "op": "ne", "value": "tool"},
		"in":     {"field": "provider", "op": "in", "value": []string{"other", "acme"}},
		"exists": {"field": "provider", "op": "exists"},
	} {
		args := map[string]any{"filters": []any{filter, map[string]any{"field": "model", "op": "contains", "value": "zed"}}}
		assert.Len(t, w.call(t, "search_traces", args)["traces"], 2, name)
		found := w.callRedacted(t, "search_traces", args)["traces"].([]any)
		if assert.Len(t, found, 1, name) {
			assert.Equal(t, "whole", found[0].(map[string]any)["trace_id"], name)
		}
	}
	args := map[string]any{"filters": []any{
		map[string]any{"field": "provider", "op": "exists", "value": false}, map[string]any{"field": "model", "op": "contains", "value": "zed"},
	}}
	assert.Len(t, w.callRedacted(t, "search_traces", args)["traces"], 1)
}

// The cursors of the events show no id that the producer sent, and lead through all pages.
func TestCall_EventsCursorHasNoSpanID(t *testing.T) {
	w := newWorld(t)
	end := t0.Add(time.Second)
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "cursor", Traces: []ingest.TraceInput{{TraceID: "cursor"}}, Spans: []ingest.SpanInput{
		{TraceID: "cursor", SpanID: "a " + apiKey, Name: "a", StartTime: t0, EndTime: &end, Status: testutil.StrPtr("completed")},
		{TraceID: "cursor", SpanID: "b " + apiKey, Name: "b", StartTime: t0, EndTime: &end, Status: testutil.StrPtr("completed")},
	}})
	args := map[string]any{"id": testutil.TraceByExternalID(t, w.store, w.project.ID, "cursor").ID, "limit": 1}
	seen := map[any]bool{}
	for {
		page := w.callRedacted(t, "get_trace_events", args)
		for _, event := range page["events"].([]any) {
			item := event.(map[string]any)
			seen[fmt.Sprint(item["span_name"], item["event_type"])] = true
		}
		if page["next_cursor"] == nil {
			break
		}
		args["after"] = page["next_cursor"]
		cursor, err := base64.RawURLEncoding.DecodeString(page["next_cursor"].(string))
		require.NoError(t, err)
		assert.NotContains(t, string(cursor), apiKey)
	}
	assert.Len(t, seen, 4)
}

// A search finds what its result shows, page by page: a row that matches only in a secret
// takes no place in a page, in a cursor or in a total.
func TestCall_RedactedSearchPages(t *testing.T) {
	w := newWorld(t)
	w.seedSecrets(t, 250) // More than the API reads at a time.
	for name, query := range map[string]string{"search_traces": "query", "search_spans": "query", "list_traces": "q", "list_sessions": "q"} {
		list := map[string]string{"search_traces": "traces", "search_spans": "spans", "list_traces": "traces", "list_sessions": "sessions"}[name]
		seen := map[any]bool{}
		args := map[string]any{query: "odd", "limit": 50}
		for page := 0; ; page++ {
			result := w.callRedacted(t, name, args)
			items := result[list].([]any)
			require.NotEmpty(t, items, "%s page %d", name, page)
			for _, item := range items {
				seen[item.(map[string]any)["id"]] = true
			}
			if query == "query" {
				if result["next_cursor"] == nil {
					break
				}
				args["cursor"] = result["next_cursor"]
				continue
			}
			if int(result["total"].(float64)) == len(seen) {
				break
			}
			args["offset"] = len(seen)
		}
		assert.Len(t, seen, 125, name)
	}
}

// A search for a whole secret or a whole email address says why it cannot find it.
func TestCall_RefusesASearchForARedactedValue(t *testing.T) {
	w := newWorld(t)
	filter := func(op string, value any) map[string]any {
		return map[string]any{"query": "call", "filters": []any{map[string]any{"field": "user_id", "op": op, "value": value}}}
	}
	tag := map[string]any{"query": "call", "filters": []any{map[string]any{"field": "tags", "op": "contains", "value": "ann@example.com"}}}
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"list_traces", map[string]any{"q": "ann@example.com"}},
		{"list_traces", map[string]any{"user_id": "ann@example.com"}},
		{"list_traces", map[string]any{"engine_instance_key": "ann@example.com"}},
		{"list_sessions", map[string]any{"q": apiKey}},
		{"list_sessions", map[string]any{"user_id": "ann@example.com"}},
		{"search_traces", map[string]any{"query": apiKey}},
		{"search_traces", filter("eq", "ann@example.com")},
		{"search_traces", filter("ne", "ann@example.com")},
		{"search_traces", filter("in", []string{"bob", "ann@example.com"})},
		{"search_traces", tag},
		{"search_spans", map[string]any{"query": apiKey}},
		{"search_spans", filter("eq", "ann@example.com")},
		{"search_spans", tag},
	} {
		_, err := tools.NewDispatcher(w.router, tools.Redact(redact.New().Redact)).
			Call(context.Background(), w.project.ID, tc.tool, mustJSON(t, tc.args))
		var answer *tools.ResponseError
		require.ErrorAs(t, err, &answer, "%s %v", tc.tool, tc.args)
		assert.Equal(t, 400, answer.Status)
		assert.Contains(t, string(answer.Body), "this project redacts them")

		w.call(t, tc.tool, tc.args)
	}
}

// The counts of an aggregation do not tell whether a hidden value holds a text.
func TestCall_RedactedAggregateTakesNoPartOfAText(t *testing.T) {
	w := newWorld(t)
	for _, entity := range []string{"traces", "spans"} {
		for _, tc := range []struct {
			filter map[string]any
			want   string
		}{
			{map[string]any{"field": "user_id", "op": "contains", "value": "zed"}, "contains for tags only"},
			{map[string]any{"field": "user_id", "op": "eq", "value": "zed@example.com"}, "this project redacts them"},
			{map[string]any{"field": "tags", "op": "contains", "value": "zed@example.com"}, "this project redacts them"},
			{map[string]any{"field": "tags", "op": "contains", "value": "zed"}, ""},
			{map[string]any{"field": "name", "op": "in", "value": []string{"plan"}}, ""},
		} {
			args := map[string]any{
				"entity": entity, "measures": []string{"count"}, "start_time_from": t0, "start_time_to": t0.Add(time.Hour),
				"filters": []any{tc.filter},
			}
			w.call(t, "aggregate", args)
			_, err := tools.NewDispatcher(w.router, tools.Redact(redact.New().Redact)).
				Call(context.Background(), w.project.ID, "aggregate", mustJSON(t, args))
			if tc.want == "" {
				assert.NoError(t, err)
				continue
			}
			assert.ErrorContains(t, err, tc.want)
		}
	}
}

// Groups with the same count come in the order of ingest, also at the limit: the order of
// their names would compare a hidden name with a visible one.
func TestCall_RedactedAggregateOrder(t *testing.T) {
	w := newWorld(t)
	for _, name := range []string{"b", apiKey, "a", "ann@example.com", "z"} {
		w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: name, Traces: []ingest.TraceInput{{
			TraceID: name, Name: testutil.Ptr(name), StartTime: testutil.Ptr(t0.Add(24 * time.Hour)),
		}}})
	}
	names := func(limit int) []any {
		groups := w.callRedacted(t, "aggregate", map[string]any{
			"entity": "traces", "measures": []string{"count"}, "group_by": []string{"name"}, "limit": limit,
			"start_time_from": t0.Add(24 * time.Hour), "start_time_to": t0.Add(25 * time.Hour),
		})["groups"].([]any)
		names := make([]any, 0, len(groups))
		for _, group := range groups {
			names = append(names, group.(map[string]any)["name"])
		}
		return names
	}
	if all := names(10); os.Getenv("CONTINUA_TEST_STORE") != "postgres" { // Postgres makes random ids.
		assert.Equal(t, []any{"b", "[SECRET_1]", "a", "[EMAIL_1]", "z"}, all)
		assert.Equal(t, all[:2], names(2))
	}
}

// With redaction, a search marks the words that it found in the redacted text, and still
// finds what only the index of the store matches in a row without secrets.
func TestCall_RedactedSnippet(t *testing.T) {
	w := newWorld(t)
	span := func(id, name, message string) ingest.SpanInput {
		return ingest.SpanInput{TraceID: "t-baseline", SpanID: id, Name: name, StatusMessage: &message, StartTime: t0}
	}
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "snippets", Spans: []ingest.SpanInput{
		span("a", "charge", "one two three four five six Timeout_error for secret "+apiKey+", then ann@example.com said no to it"),
		span("b", "charge", "ReadTimeoutX"),
		span("c", "Retries", "fine"),
	}})
	texts := func(query string) []any {
		spans := w.callRedacted(t, "search_spans", map[string]any{"query": query})["spans"].([]any)
		texts := make([]any, 0, len(spans))
		for _, item := range spans {
			snippet, _ := item.(map[string]any)["snippet"].(map[string]any)
			texts = append(texts, snippet["text"])
		}
		return texts
	}
	assert.ElementsMatch(t, []any{
		"…three four five six «Timeout»_error for secret [SECRET_1], then [EMAIL_1] said…", nil,
	}, texts("timeout"))
	assert.Equal(t, []any{"…six Timeout_error for «secret» [SECRET_1], then [EMAIL_1] said no to it"}, texts("secret"))
	assert.Equal(t, []any{"«Retries»"}, texts("retries"))
}

// The offset of a match is the offset of get_span, though each call numbers the
// placeholders anew, and the windows of a text give it once.
func TestCall_RedactedOffsets(t *testing.T) {
	w := newWorld(t)
	var text strings.Builder
	for i := range 120 {
		text.WriteString("user" + strings.Repeat("a", i) + "@example.com ")
	}
	text.WriteString("MARK")
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "offsets", Spans: []ingest.SpanInput{{
		TraceID: "t-baseline", SpanID: "s-mails", Name: "bob@example.com", StatusMessage: testutil.StrPtr("eve@example.com"), StartTime: t0,
		Input: "carl@example.com", Output: text.String(),
	}}})
	matches := w.callRedacted(t, "find_in_trace", map[string]any{"id": w.baseline.ID, "pattern": "MARK"})["matches"].([]any)
	require.Len(t, matches, 1)
	match := matches[0].(map[string]any)
	args := map[string]any{"id": w.baseline.ID, "span_uuid": match["span_uuid"], "json_path": "output", "offset": match["offset"]}
	window := func() (text string, next any) {
		result := w.callRedacted(t, "get_span", args)
		return result["text"].(map[string]any)["text"].(string), result["next_offset"]
	}
	read, _ := window()
	assert.Equal(t, "MARK", read)

	args["offset"] = 0
	whole, _ := window()
	assert.True(t, strings.HasSuffix(whole, "[EMAIL_120] [EMAIL_121] MARK"), whole)
	args["max_chars"] = 7
	var all strings.Builder
	for args["offset"] != nil {
		read, args["offset"] = window()
		all.WriteString(read)
	}
	assert.Equal(t, whole, all.String())
}

// The windows of a text give it once at each cap of the result.
func TestCall_CappedWindowsHoldTheWholeText(t *testing.T) {
	w := newWorld(t)
	var text strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&text, "w%03d \"é\" user%d@example.com ", i, i)
	}
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "caps", Spans: []ingest.SpanInput{{
		TraceID: "t-baseline", SpanID: "s-caps", Name: "long", StartTime: t0, Output: text.String(),
	}}})
	found := w.call(t, "find_in_trace", map[string]any{"id": w.baseline.ID, "pattern": "w000"})["matches"].([]any)
	for _, redacted := range []bool{true, false} {
		want := text.String()
		if redacted {
			want = redact.New().Redact(want)
		}
		for _, limit := range []int{8000, 2000, 1024} {
			args := map[string]any{
				"id": w.baseline.ID, "span_uuid": found[0].(map[string]any)["span_uuid"], "json_path": "output", "offset": 0, "max_chars": 4000,
			}
			var read strings.Builder
			for args["offset"] != nil {
				options := []tools.Option{tools.CapResults(limit)}
				if redacted {
					options = append(options, tools.Redact(redact.New().Redact))
				}
				raw, err := tools.NewDispatcher(w.router, options...).Call(context.Background(), w.project.ID, "get_span", mustJSON(t, args))
				require.NoError(t, err)
				require.LessOrEqual(t, len(raw), limit)
				var result map[string]any
				require.NoError(t, json.Unmarshal(raw, &result))
				read.WriteString(strings.TrimSuffix(result["text"].(map[string]any)["text"].(string), "…[cut]"))
				args["offset"] = result["next_offset"]
			}
			assert.Equal(t, want, read.String(), "cap %d", limit)
		}
	}
}

// A value that only its key shows to be a secret stays one when json_path or a match
// leaves the key out.
func TestCall_RedactsByAKeyOutsideTheCut(t *testing.T) {
	w := newWorld(t)
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "keys", Spans: []ingest.SpanInput{{
		TraceID: "t-baseline", SpanID: "s-keys", Name: "login", StartTime: t0,
		Input: map[string]any{"auth": map[string]any{"password": "hunter2secret", "tokens": []string{"ya29a0AfH6SMB"}}},
	}}})
	find := map[string]any{"id": w.baseline.ID, "pattern": "hunter2|ya29"}
	assert.Len(t, w.call(t, "find_in_trace", find)["matches"], 2)
	assert.Empty(t, w.callRedacted(t, "find_in_trace", find)["matches"])

	find["pattern"] = "password"
	spanUUID := w.callRedacted(t, "find_in_trace", find)["matches"].([]any)[0].(map[string]any)["span_uuid"]
	for _, path := range []string{"input.auth.password", "input.auth.tokens"} {
		got := w.callRedacted(t, "get_span", map[string]any{"id": w.baseline.ID, "span_uuid": spanUUID, "json_path": path})
		assert.Regexp(t, `^(\[\s*")?\[SECRET_\d\]("\s*\])?$`, got["text"].(map[string]any)["text"], path)
	}
}

// A payload that is one number has no quotes for a placeholder, and its result is still
// valid JSON.
func TestCall_RedactsAPayloadThatIsANumber(t *testing.T) {
	w := newWorld(t)
	w.seed(t, w.project.ID, &ingest.IngestRequest{BatchKey: "number", Spans: []ingest.SpanInput{{
		TraceID: "t-baseline", SpanID: "s-number", Name: "pay", StartTime: t0, Output: 4111111111111111,
	}}})
	matches := w.callRedacted(t, "find_in_trace", map[string]any{"id": w.baseline.ID, "pattern": "CARD_1"})["matches"].([]any)
	require.Len(t, matches, 1)
	got := w.callRedacted(t, "get_span", map[string]any{
		"id": w.baseline.ID, "span_uuid": matches[0].(map[string]any)["span_uuid"], "json_path": "output",
	})
	assert.Equal(t, "[CARD_1]", got["text"].(map[string]any)["text"])
}
