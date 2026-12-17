package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/store"
)

// The store searches the text as it is stored. For a request whose answer is redacted,
// that search would tell whether a secret holds the words of a query, one guess at a time.
// So a redactedSearch looks at each row that the store finds, and drops one that matches
// only in its redacted parts. The order of the rows would tell the same, so it is the order
// of a list without a query.

const (
	// A redacted search reads minRedactedBatch rows, then twice as many each time, up to
	// maxRedactedBatch: the store finds all the rows again for each batch.
	minRedactedBatch = 100
	maxRedactedBatch = 3200
	// maxSnippetTokens is the length of a snippet, in words, as the store cuts it.
	maxSnippetTokens = 12
)

// errRedactedValue refuses a search for a value that the answers never show. With it, a
// caller knows why nothing matches, and cannot test values that it guesses, such as phone
// numbers.
var errRedactedValue = errors.New("the search has a secret or personal data in it, such as a key or an email address, " +
	"and this project redacts them (the setting \"Redact secrets and PII\"): search for another text")

// errRedactedContains refuses an aggregation that tests a part of a text. Its counts would
// tell whether a redacted value holds that part, and it returns no rows to check.
var errRedactedContains = errors.New("this project redacts secrets and personal data (the setting \"Redact secrets and PII\"), " +
	"so an aggregation takes the op contains for tags only: use eq or in with whole values, or find the rows with a search")

// redactedSearch checks the rows of one search.
type redactedSearch struct {
	// redactor is not the one of the answer: a placeholder that only a dropped row used
	// would show as a gap in the numbers.
	redactor *redact.Redactor
	query    string
	// words are the tokens of each word of the query.
	words [][]string
	// byWords reports that the store also finds a row that has each of the words.
	byWords bool
	// contains are the conditions on a part of a text. Each of their values is a string.
	contains []store.Condition
	// onSpan are all the conditions that one span must pass.
	onSpan []store.Condition
}

// newRedactedSearch returns the check of a search with the query and the conditions. It
// fails with errRedactedValue when the query, a value of a condition or one of
// equal, the values that a field must equal, holds a value that redaction replaces. After
// that, a condition that compares whole values needs no check: a field with a redacted part
// equals no value that the caller may use.
func newRedactedSearch(query string, conditions []store.Condition, equal ...string) (*redactedSearch, error) {
	rs := &redactedSearch{redactor: redact.New(), query: strings.ToLower(strings.TrimSpace(query))}
	values := slices.Concat(equal, []string{query})
	for i := range conditions {
		c := &conditions[i]
		for _, value := range c.Values {
			if text, ok := value.(string); ok {
				values = append(values, text)
			}
		}
		if c.Op == store.OpContains && c.Field != store.FieldTags {
			rs.contains = append(rs.contains, *c)
		}
		if c.OnSpan {
			rs.onSpan = append(rs.onSpan, *c)
		}
	}
	if slices.ContainsFunc(values, func(value string) bool { return rs.redactor.Redact(value) != value }) {
		return nil, errRedactedValue
	}
	rs.words = queryWords(query)
	return rs, nil
}

// queryWords returns the tokens of each word of query.
func queryWords(query string) [][]string {
	var words [][]string
	for _, word := range strings.Fields(query) {
		if tokens := tokensOf(word); len(tokens) > 0 {
			texts := make([]string, len(tokens))
			for i := range tokens {
				texts[i] = tokens[i].text
			}
			words = append(words, texts)
		}
	}
	return words
}

// checksRows reports whether the search must check the rows that the store finds.
func (rs *redactedSearch) checksRows() bool {
	return rs.query != "" || len(rs.contains) > 0
}

// visibleRows returns the rows from offset that visible keeps, at most limit, and how many
// it kept before it stopped. The offset counts kept rows, so it tells nothing of the others.
func visibleRows[T any](
	ctx context.Context, limit, offset int32, fetch func(limit, offset int32) ([]T, error), visible func(*T) (bool, error),
) (page []T, kept int, err error) {
	at, size := int32(0), int32(minRedactedBatch)
	for {
		rows, err := fetch(size, at)
		if err != nil {
			return nil, 0, err
		}
		for i := range rows {
			ok, err := visible(&rows[i])
			if err := errors.Join(err, ctx.Err()); err != nil {
				return nil, 0, err
			}
			if !ok {
				continue
			}
			kept++
			if kept > int(offset) {
				page = append(page, rows[i])
			}
			if len(page) == int(limit) {
				return page, kept, nil
			}
		}
		if len(rows) < int(size) {
			return page, kept, nil
		}
		at, size = at+size, min(2*size, maxRedactedBatch)
	}
}

// searchTraces is store.ListTracesFiltered, as a redactedSearch when ctx has a redactor. The
// total is then only a lower bound: it is over the end of the page when more traces follow.
func (s *Server) searchTraces(ctx context.Context, filter *store.TraceFilter) (store.TraceSearchResult, error) {
	if redact.FromContext(ctx) == nil {
		return s.store.ListTracesFiltered(ctx, *filter)
	}
	conditions, err := filter.Validate()
	if err != nil {
		return store.TraceSearchResult{}, err
	}
	rs, err := newRedactedSearch(filter.Query, conditions, filter.UserID, filter.EngineInstanceKey,
		filter.EngineDefinitionName, filter.EngineDefinitionVersion, filter.EngineChildKey)
	if err != nil {
		return store.TraceSearchResult{}, err
	}
	if !rs.checksRows() {
		return s.store.ListTracesFiltered(ctx, *filter)
	}
	rs.byWords = s.store.SearchesPlainWords()
	fetch := func(limit, offset int32) ([]store.TraceRead, error) {
		batch := *filter
		batch.Limit, batch.Offset, batch.Unranked = limit, offset, true
		result, err := s.store.ListTracesFiltered(ctx, batch)
		return result.Traces, err
	}
	traces, kept, err := visibleRows(ctx, filter.Limit+1, filter.Offset, fetch, func(t *store.TraceRead) (bool, error) {
		return rs.showsTrace(ctx, s.store, filter.Scope, t)
	})
	return store.TraceSearchResult{Traces: traces[:min(len(traces), int(filter.Limit))], Total: int64(kept)}, err
}

func (rs *redactedSearch) showsTrace(ctx context.Context, s store.Store, scope store.Scope, t *store.TraceRead) (bool, error) {
	onSpan := false
	for i := range rs.contains {
		if rs.contains[i].OnSpan {
			onSpan = true
		} else if !rs.shows(traceFilterText(t, rs.contains[i].Field), &rs.contains[i]) {
			return false, nil
		}
	}
	row := []string{t.TraceID, deref(t.Name), deref(t.UserID), deref(t.SessionExternalID)}
	// The store reads the id for such a query only.
	onID := store.CanBePartOfID(rs.query) && strings.Contains(t.ID.String(), rs.query)
	queryShown := rs.query == "" || onID || rs.queryMatchesShown(row)
	if queryShown && !onSpan {
		return true, nil
	}

	spans, err := s.ListSpanSummariesByTrace(ctx, scope, t.ID)
	if err != nil {
		return false, err
	}
	if onSpan && !slices.ContainsFunc(spans, func(span store.SpanSummary) bool { return rs.spanPasses(&span) }) {
		return false, nil
	}
	if queryShown {
		return true, nil
	}
	rows := [][]string{row}
	for i := range spans {
		rows = append(rows, []string{spans[i].SpanID, spans[i].Name, deref(spans[i].StatusMessage)})
	}
	return rs.showsMatch(rows...), nil
}

// spanPasses reports whether span passes all the conditions of a trace search on one span,
// with a contains condition on the visible text.
func (rs *redactedSearch) spanPasses(span *store.SpanSummary) bool {
	kind := strings.ToLower(store.SpanKind(span.Type))
	for i := range rs.onSpan {
		c := &rs.onSpan[i]
		value := map[store.FilterField]*string{
			store.FieldKind: &kind, store.FieldModel: span.Model, store.FieldProvider: span.Provider,
		}[c.Field]
		isOneOf := value != nil && slices.Contains(c.Values, any(*value))
		var pass bool
		switch c.Op {
		case store.OpExists:
			pass = (value != nil) == c.Set
		case store.OpNe:
			pass = !isOneOf
		case store.OpContains:
			pass = rs.shows(deref(value), c)
		default: // eq and in
			pass = isOneOf
		}
		if !pass {
			return false
		}
	}
	return true
}

// searchSpans is store.SearchSpans, as a redactedSearch when ctx has a redactor.
func (s *Server) searchSpans(ctx context.Context, search *store.SpanSearch) ([]store.SpanMatch, error) {
	clean := redact.FromContext(ctx)
	if clean == nil {
		return s.store.SearchSpans(ctx, *search)
	}
	conditions, err := search.Validate()
	if err != nil {
		return nil, err
	}
	rs, err := newRedactedSearch(search.Query, conditions)
	if err != nil {
		return nil, err
	}
	rs.byWords = s.store.SearchesPlainWords()
	fetch := func(limit, offset int32) ([]store.SpanMatch, error) {
		batch := *search
		// The payload index holds redacted text only, so its rank tells nothing hidden.
		batch.Limit, batch.Offset, batch.Unranked = limit, offset, !search.InPayloads
		return s.store.SearchSpans(ctx, batch)
	}
	traces := map[uuid.UUID]*store.TraceRead{}
	matches, _, err := visibleRows(ctx, search.Limit, search.Offset, fetch, func(m *store.SpanMatch) (bool, error) {
		for i := range rs.contains {
			c := &rs.contains[i]
			text := spanFilterText(m.Name, m.Model, m.Provider, c.Field)
			if !c.OnSpan {
				if traces[m.TraceID] == nil {
					trace, err := s.store.GetTrace(ctx, search.Scope, m.TraceID)
					if err != nil {
						return false, err
					}
					traces[m.TraceID] = &trace
				}
				text = traceFilterText(traces[m.TraceID], c.Field)
			}
			if !rs.shows(text, c) {
				return false, nil
			}
		}
		return search.InPayloads || rs.showsMatch([]string{m.SpanID, m.Name, deref(m.StatusMessage)}), nil
	})
	for i := range matches {
		if !search.InPayloads {
			matches[i].Snippet = snippet(rs.words, clean(matches[i].Name), clean(deref(matches[i].StatusMessage)), clean(matches[i].SpanID))
		}
	}
	return matches, err
}

// searchSessions is store.ListSessionsFiltered, as a redactedSearch when ctx has a redactor,
// with the total of searchTraces.
func (s *Server) searchSessions(ctx context.Context, filter *store.SessionFilter) (store.SessionSearchResult, error) {
	if redact.FromContext(ctx) == nil {
		return s.store.ListSessionsFiltered(ctx, *filter)
	}
	rs, err := newRedactedSearch(filter.Query, nil, filter.UserID)
	if err != nil {
		return store.SessionSearchResult{}, err
	}
	if !rs.checksRows() {
		return s.store.ListSessionsFiltered(ctx, *filter)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	fetch := func(limit, offset int32) ([]store.SessionWithCount, error) {
		batch := *filter
		batch.Limit, batch.Offset, batch.Unranked = limit, offset, true
		result, err := s.store.ListSessionsFiltered(ctx, batch)
		return result.Sessions, err
	}
	sessions, kept, err := visibleRows(ctx, filter.Limit+1, filter.Offset, fetch, func(session *store.SessionWithCount) (bool, error) {
		return rs.showsMatch([]string{session.ID.String(), session.ExternalID, deref(session.Name), deref(session.UserID)}), nil
	})
	return store.SessionSearchResult{Sessions: sessions[:min(len(sessions), int(filter.Limit))], Total: int64(kept)}, err
}

// aggregate is store.Aggregate, with the checks of newRedactedSearch when ctx has a
// redactor. The order of two groups then does not compare a redacted name with another one.
func (s *Server) aggregate(ctx context.Context, query *store.Aggregation) ([]store.AggregateGroup, error) {
	if redact.FromContext(ctx) != nil {
		conditions, err := query.Validate()
		if err != nil {
			return nil, err
		}
		rs, err := newRedactedSearch("", conditions)
		if err != nil {
			return nil, err
		}
		if len(rs.contains) > 0 {
			return nil, errRedactedContains
		}
		query.TiesByID = true
	}
	return s.store.Aggregate(ctx, query)
}

// showsMatch reports whether the text that the answer shows explains why the query matched
// the rows: one of them matches without its redacted parts, or none has such a part. The
// store also matches in ways that queryMatches does not know, such as word stems, so a row
// with a redacted part that matches in such a way is dropped too.
func (rs *redactedSearch) showsMatch(rows ...[]string) bool {
	return slices.ContainsFunc(rows, rs.queryMatchesShown) || !slices.ContainsFunc(rows, func(row []string) bool {
		return slices.ContainsFunc(row, func(text string) bool { return rs.hide(text) != text })
	})
}

// queryMatchesShown reports whether the query matches row without its redacted parts. Most
// rows do not match at all, and need no redaction.
func (rs *redactedSearch) queryMatchesShown(row []string) bool {
	if !rs.queryMatches(row) {
		return false
	}
	shown := make([]string, len(row))
	for i, text := range row {
		shown[i] = rs.hide(text)
	}
	return rs.queryMatches(shown)
}

// queryMatches reports whether a text of row contains the query or, with byWords, the texts
// together have each of its words.
func (rs *redactedSearch) queryMatches(row []string) bool {
	tokens := make([][]token, len(row))
	for i, text := range row {
		if strings.Contains(strings.ToLower(text), rs.query) {
			return true
		}
		tokens[i] = tokensOf(text)
	}
	return rs.byWords && len(rs.words) > 0 && !slices.ContainsFunc(rs.words, func(word []string) bool {
		return !slices.ContainsFunc(tokens, func(tokens []token) bool { return len(findWord(tokens, word)) > 0 })
	})
}

// shows reports whether text without its redacted parts meets c, a contains condition.
func (rs *redactedSearch) shows(text string, c *store.Condition) bool {
	return strings.Contains(strings.ToLower(rs.hide(text)), strings.ToLower(c.Values[0].(string)))
}

// hide returns text with NUL characters, which no query has, in place of its redacted parts.
func (rs *redactedSearch) hide(text string) string {
	return blankPlaceholders(rs.redactor.Redact(text))
}

// blankPlaceholders puts a NUL character in place of each byte of a placeholder in text, so
// the positions stay.
func blankPlaceholders(text string) string {
	b := []byte(text)
	for _, at := range redact.FindPlaceholders(text) {
		clear(b[at[0]:at[1]])
	}
	return string(b)
}

// snippet returns the part of the first text that has one of words, with each such word
// between « and », or nil when none has one. No placeholder of redaction is a match.
func snippet(words [][]string, texts ...string) *string {
	for _, text := range texts {
		tokens := tokensOf(blankPlaceholders(text))
		marked := make([]bool, len(tokens))
		for _, word := range words {
			for _, start := range findWord(tokens, word) {
				for i := range word {
					marked[start+i] = true
				}
			}
		}
		first := slices.Index(marked, true)
		if first < 0 {
			continue
		}
		from := max(0, min(first-maxSnippetTokens/3, len(tokens)-maxSnippetTokens))
		to := min(len(tokens), from+maxSnippetTokens)
		var out strings.Builder
		at := 0
		if from > 0 {
			out.WriteString("…")
			at = tokens[from].from
		}
		for i := from; i < to; i++ {
			if marked[i] {
				out.WriteString(text[at:tokens[i].from] + "«" + text[tokens[i].from:tokens[i].to] + "»")
				at = tokens[i].to
			}
		}
		if to < len(tokens) {
			out.WriteString(text[at:tokens[to-1].to] + "…")
		} else {
			out.WriteString(text[at:])
		}
		snippet := out.String()
		return &snippet
	}
	return nil
}

// token is a word of a text, in lower case, and its position in the text.
type token struct {
	text     string
	from, to int
}

// tokensOf splits text at punctuation, symbols and spaces, as the keyword index does. A NUL
// character of blankPlaceholders is part of a token.
func tokensOf(text string) []token {
	var tokens []token
	from := -1
	end := func(to int) {
		if from >= 0 {
			tokens = append(tokens, token{text: strings.ToLower(text[from:to]), from: from, to: to})
			from = -1
		}
	}
	for i, r := range text {
		switch {
		case r != 0 && !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r):
			end(i)
		case from < 0:
			from = i
		}
	}
	end(len(text))
	return tokens
}

// findWord returns the indexes in tokens where the tokens of word follow each other.
func findWord(tokens []token, word []string) []int {
	var found []int
	for i := 0; i+len(word) <= len(tokens); i++ {
		if slices.EqualFunc(tokens[i:i+len(word)], word, func(t token, text string) bool { return t.text == text }) {
			found = append(found, i)
		}
	}
	return found
}

// traceFilterText returns the text of a field of t that a contains filter reads.
func traceFilterText(t *store.TraceRead, field store.FilterField) string {
	return deref(map[store.FilterField]*string{
		store.FieldName:                    t.Name,
		store.FieldUserID:                  t.UserID,
		store.FieldEnvironment:             t.Environment,
		store.FieldRelease:                 t.Release,
		store.FieldEngineInstanceKey:       t.EngineInstanceKey,
		store.FieldEngineDefinitionName:    t.EngineDefinitionName,
		store.FieldEngineDefinitionVersion: t.EngineDefinitionVersion,
		store.FieldEngineChildKey:          t.EngineChildKey,
	}[field])
}

// spanFilterText returns the text of a field of a span that a contains filter reads.
func spanFilterText(name string, model, provider *string, field store.FilterField) string {
	return deref(map[store.FilterField]*string{
		store.FieldName: &name, store.FieldModel: model, store.FieldProvider: provider,
	}[field])
}
