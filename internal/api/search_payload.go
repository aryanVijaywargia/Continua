package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/store"
)

// payloadBudget is how long a search of payload text indexes unread spans before it
// searches.
const payloadBudget = 2 * time.Second

var errPayloadMode = errors.New("in_payloads takes the keyword mode only")

// preparePayloadSearch brings the payload index of the search's project up to date for
// payloadBudget, and sets the form of the text that the search finds. It returns the
// coverage of the index. The index holds redacted text when the project redacts, or when
// the answer is redacted, so neither its matches nor its order tell a hidden value.
func (s *Server) preparePayloadSearch(ctx context.Context, search *store.SpanSearch) (float64, error) {
	payloads, ok := s.store.(store.PayloadStore)
	if !ok {
		return 0, store.ErrNoPayloadStore
	}
	conditions, err := search.Validate()
	if err != nil {
		return 0, err
	}
	redacted := redact.FromContext(ctx) != nil
	if redacted {
		// The checks of the search go before the catch-up, which may take payloadBudget.
		if _, err := newRedactedSearch(search.Query, conditions); err != nil {
			return 0, err
		}
	}
	if !redacted && s.aiService != nil {
		if redacted, err = s.aiService().Redacts(ctx, search.Scope.ProjectID()); err != nil {
			return 0, err
		}
	}
	search.PayloadsRedacted = redacted
	coverage, err := payloads.IndexPayloads(ctx, search.Scope.ProjectID(), redacted, payloadCleaner(redacted), payloadBudget)
	if err != nil {
		return 0, fmt.Errorf("index the payload text: %w", err)
	}
	return coverage, nil
}

// payloadCleaner returns the function that makes the indexed text of a payload: one that
// redacts it and puts spaces in place of each placeholder, so that "email" does not find
// [EMAIL_1], or nil.
func payloadCleaner(redacted bool) func(string) string {
	if !redacted {
		return nil
	}
	return func(text string) string {
		b := []byte(redact.New().Redact(text))
		for _, at := range redact.FindPlaceholders(string(b)) {
			for i := at[0]; i < at[1]; i++ {
				b[i] = ' '
			}
		}
		return string(b)
	}
}

// setPayloadSnippets gives each match the part of its payload text that has a word of the
// query, in the form that the search found.
func (s *Server) setPayloadSnippets(ctx context.Context, search *store.SpanSearch, matches []store.SpanMatch) error {
	clean := redact.FromContext(ctx)
	if clean == nil && search.PayloadsRedacted {
		clean = redact.New().Redact
	}
	words := queryWords(search.Query)
	for i := range matches {
		payload, err := s.store.GetSpanPayload(ctx, search.Scope, matches[i].TraceID, matches[i].ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read the payload of a span: %w", err)
		}
		input, output := string(payload.Input), string(payload.Output)
		matches[i].Snippet = snippet(words, store.PayloadText(clean, &input, &output))
	}
	return nil
}
