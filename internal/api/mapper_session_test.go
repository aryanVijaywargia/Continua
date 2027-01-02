package api

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestSessionToAPI_IncludesExternalID(t *testing.T) {
	now := time.Now().UTC()
	name := "checkout session"
	userID := "user-123"

	session := store.Session{
		ID:         uuid.New(),
		ProjectID:  uuid.New(),
		ExternalID: "checkout-flow-42",
		Name:       &name,
		UserID:     &userID,
		Metadata:   []byte(`{"key":"value"}`),
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	apiSession := sessionToAPI(&session)

	assert.Equal(t, session.ID, apiSession.Id)
	assert.Equal(t, session.ExternalID, apiSession.ExternalId)
	require.NotNil(t, apiSession.Name)
	assert.Equal(t, name, *apiSession.Name)
	require.NotNil(t, apiSession.UserId)
	assert.Equal(t, userID, *apiSession.UserId)
	require.NotNil(t, apiSession.Metadata)
	assert.Equal(t, "value", (*apiSession.Metadata)["key"])
}

func TestSessionWithCountToAPI_IncludesTraceCountAndExternalID(t *testing.T) {
	session := store.Session{
		ID:         uuid.New(),
		ProjectID:  uuid.New(),
		ExternalID: "checkout-flow-42",
		CreatedAt:  time.Now().UTC(),
	}

	apiSession := sessionWithCountToAPI(&session, 7)

	assert.Equal(t, session.ExternalID, apiSession.ExternalId)
	require.NotNil(t, apiSession.TraceCount)
	assert.Equal(t, 7, *apiSession.TraceCount)
}

// A narrative without a stored cost reports 0, as it did when the store returned NUMERIC.
func TestSessionNarrativeToAPI_MapsCosts(t *testing.T) {
	summary := store.SessionNarrativeSummary{TotalCostUsd: testutil.Ptr(1.5)}
	assert.InDelta(t, 1.5, sessionNarrativeSummaryToAPI(&summary).TotalCostUsd, 0)
	summary.TotalCostUsd = nil
	assert.Zero(t, sessionNarrativeSummaryToAPI(&summary).TotalCostUsd)

	trace := store.SessionNarrativeTrace{TotalCostUsd: testutil.Ptr(0.25)}
	assert.Equal(t, testutil.Ptr(float32(0.25)), sessionNarrativeTraceToAPI(&trace).TotalCostUsd)
	trace.TotalCostUsd = nil
	assert.Equal(t, testutil.Ptr(float32(0)), sessionNarrativeTraceToAPI(&trace).TotalCostUsd)
}
