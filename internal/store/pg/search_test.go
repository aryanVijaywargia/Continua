package pg_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// The Postgres store has no index of payload text, and says so (#624).
func TestSearchSpansInPayloadsIsUnsupported(t *testing.T) {
	s := pg.New(testutil.TestDB(t))
	projectID := testutil.CreateProject(t, s).ID
	_, err := s.SearchSpans(context.Background(), store.SpanSearch{
		Scope: store.BoundScope(projectID), Query: "refund", Limit: 10, InPayloads: true,
	})
	require.ErrorIs(t, err, store.ErrNoPayloadStore)
	_, isPayloadStore := any(s).(store.PayloadStore)
	assert.False(t, isPayloadStore)
}
