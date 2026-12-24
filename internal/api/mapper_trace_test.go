package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestTraceDetailToAPI_MapsSummaryAndDetailFields(t *testing.T) {
	start := time.Date(2026, 3, 12, 9, 30, 0, 0, time.UTC)
	end := start.Add(45 * time.Second)
	sessionID := uuid.New()
	name := "Debugger Trace"
	sessionExternalID := "conv-123"
	userID := "user@example.com"
	environment := "production"
	release := "v1.2.3"
	errorCount := int32(2)

	trace := store.Trace{
		ID:               uuid.New(),
		SessionID:        &sessionID,
		TraceID:          "trace-ext-123",
		Name:             &name,
		UserID:           &userID,
		Environment:      &environment,
		Release:          &release,
		Metadata:         []byte(`{"source":"sdk"}`),
		Status:           "completed",
		StartTime:        &start,
		EndTime:          &end,
		ErrorCount:       &errorCount,
		TotalTokensIn:    12,
		TotalTokensOut:   34,
		ServerReceivedAt: start.Add(-time.Second),
	}

	detail := traceDetailToAPI(&store.TraceRead{
		Trace:             trace,
		SessionExternalID: &sessionExternalID,
	})

	assert.Equal(t, trace.ID, detail.Id)
	assert.Equal(t, name, detail.Name)
	assert.Equal(t, TraceDetailStatusCOMPLETED, detail.Status)
	assert.Equal(t, start, detail.StartedAt)
	require.NotNil(t, detail.EndedAt)
	assert.Equal(t, end, *detail.EndedAt)
	require.NotNil(t, detail.SessionId)
	assert.Equal(t, sessionID, *detail.SessionId)
	require.NotNil(t, detail.SessionExternalId)
	assert.Equal(t, sessionExternalID, *detail.SessionExternalId)
	require.NotNil(t, detail.TotalTokensIn)
	assert.Equal(t, 12, *detail.TotalTokensIn)
	require.NotNil(t, detail.TotalTokensOut)
	assert.Equal(t, 34, *detail.TotalTokensOut)
	require.NotNil(t, detail.ErrorCount)
	assert.Equal(t, 2, *detail.ErrorCount)
	require.NotNil(t, detail.Metadata)
	assert.Equal(t, "sdk", (*detail.Metadata)["source"])
	require.NotNil(t, detail.TraceId)
	assert.Equal(t, "trace-ext-123", *detail.TraceId)
	require.NotNil(t, detail.UserId)
	assert.Equal(t, userID, *detail.UserId)
	require.NotNil(t, detail.Environment)
	assert.Equal(t, environment, *detail.Environment)
	require.NotNil(t, detail.Release)
	assert.Equal(t, release, *detail.Release)
}

func TestTraceDetailToAPI_TagsMapping(t *testing.T) {
	t.Run("omits empty tags", func(t *testing.T) {
		trace := store.Trace{
			ID:        uuid.New(),
			TraceID:   "trace-ext-empty-tags",
			Name:      testutil.StrPtr("Trace"),
			Status:    "running",
			StartTime: testutil.Ptr(time.Now().UTC()),
			Tags:      []string{},
		}

		detail := traceDetailToAPI(&store.TraceRead{Trace: trace})
		assert.Nil(t, detail.Tags)
	})

	t.Run("maps non-empty tags", func(t *testing.T) {
		trace := store.Trace{
			ID:        uuid.New(),
			TraceID:   "trace-ext-tags",
			Name:      testutil.StrPtr("Trace"),
			Status:    "running",
			StartTime: testutil.Ptr(time.Now().UTC()),
			Tags:      []string{"prod", "v2"},
		}

		detail := traceDetailToAPI(&store.TraceRead{Trace: trace})
		require.NotNil(t, detail.Tags)
		assert.Equal(t, []string{"prod", "v2"}, *detail.Tags)
	})
}

func TestTraceDetailToAPI_PreservesArbitraryJSON(t *testing.T) {
	testCases := []struct {
		name string
		json string
	}{
		{name: "false", json: `false`},
		{name: "zero", json: `0`},
		{name: "empty string", json: `""`},
		{name: "null", json: `null`},
		{name: "array", json: `[]`},
		{name: "object", json: `{}`},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			trace := store.Trace{
				ID:        uuid.New(),
				TraceID:   "trace-ext-json",
				Name:      testutil.StrPtr("Trace"),
				Status:    "completed",
				StartTime: testutil.Ptr(time.Now().UTC()),
				Input:     []byte(tc.json),
				Output:    []byte(tc.json),
			}

			detail := traceDetailToAPI(&store.TraceRead{Trace: trace})

			payload, err := json.Marshal(detail)
			require.NoError(t, err)

			var body map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(payload, &body))

			rawInput, ok := body["input"]
			require.True(t, ok, "input should be present for %s", tc.name)
			rawOutput, ok := body["output"]
			require.True(t, ok, "output should be present for %s", tc.name)

			assertJSONValue(t, rawInput, tc.json)
			assertJSONValue(t, rawOutput, tc.json)
		})
	}
}

// The span read returns the kind of each ingest span type, not CUSTOM for five of
// them (#382).
func TestSpanToAPI_ReturnsTheSpanKind(t *testing.T) {
	for spanType, want := range map[string]SpanKind{"embedding": SpanKindEMBEDDING, "default": SpanKindCUSTOM} {
		assert.Equal(t, want, spanToAPI(&store.SpanSummary{Type: spanType}).Kind, spanType)
	}
}

func TestSpanToAPI_MapsLLMContextAndTruncationFields(t *testing.T) {
	t.Run("maps truncated payload metadata", func(t *testing.T) {
		inputReason := "size_limit"
		outputReason := "size_limit"
		model := "gpt-4o"
		provider := "openai"
		inputTruncated := true
		outputTruncated := true
		inputSize := int64(524288)
		outputSize := int64(1048576)

		span := store.SpanSummary{
			ID:                      uuid.New(),
			TraceID:                 uuid.New(),
			SpanID:                  "span-1",
			Name:                    "LLM Span",
			Type:                    "llm",
			Status:                  "completed",
			StartTime:               time.Now().UTC(),
			Model:                   &model,
			Provider:                &provider,
			InputTruncated:          &inputTruncated,
			InputOriginalSizeBytes:  &inputSize,
			InputTruncationReason:   &inputReason,
			OutputTruncated:         &outputTruncated,
			OutputOriginalSizeBytes: &outputSize,
			OutputTruncationReason:  &outputReason,
		}

		apiSpan := spanToAPI(&span)

		require.NotNil(t, apiSpan.Model)
		assert.Equal(t, model, *apiSpan.Model)
		require.NotNil(t, apiSpan.Provider)
		assert.Equal(t, provider, *apiSpan.Provider)
		require.NotNil(t, apiSpan.InputTruncated)
		assert.True(t, *apiSpan.InputTruncated)
		require.NotNil(t, apiSpan.InputOriginalSizeBytes)
		assert.Equal(t, inputSize, *apiSpan.InputOriginalSizeBytes)
		require.NotNil(t, apiSpan.InputTruncationReason)
		assert.Equal(t, inputReason, *apiSpan.InputTruncationReason)
		require.NotNil(t, apiSpan.OutputTruncated)
		assert.True(t, *apiSpan.OutputTruncated)
		require.NotNil(t, apiSpan.OutputOriginalSizeBytes)
		assert.Equal(t, outputSize, *apiSpan.OutputOriginalSizeBytes)
		require.NotNil(t, apiSpan.OutputTruncationReason)
		assert.Equal(t, outputReason, *apiSpan.OutputTruncationReason)
	})

	t.Run("preserves false truncation booleans", func(t *testing.T) {
		inputTruncated := false
		outputTruncated := false

		span := store.SpanSummary{
			ID:              uuid.New(),
			TraceID:         uuid.New(),
			SpanID:          "span-2",
			Name:            "LLM Span",
			Type:            "llm",
			Status:          "completed",
			StartTime:       time.Now().UTC(),
			InputTruncated:  &inputTruncated,
			OutputTruncated: &outputTruncated,
		}

		apiSpan := spanToAPI(&span)

		require.NotNil(t, apiSpan.InputTruncated)
		assert.False(t, *apiSpan.InputTruncated)
		require.NotNil(t, apiSpan.OutputTruncated)
		assert.False(t, *apiSpan.OutputTruncated)
		assert.Nil(t, apiSpan.InputOriginalSizeBytes)
		assert.Nil(t, apiSpan.InputTruncationReason)
		assert.Nil(t, apiSpan.OutputOriginalSizeBytes)
		assert.Nil(t, apiSpan.OutputTruncationReason)
	})
}

func assertJSONValue(t *testing.T, actual interface{}, expectedJSON string) {
	t.Helper()

	actualBytes, err := json.Marshal(actual)
	require.NoError(t, err)

	var actualValue interface{}
	require.NoError(t, json.Unmarshal(actualBytes, &actualValue))

	var expectedValue interface{}
	require.NoError(t, json.Unmarshal([]byte(expectedJSON), &expectedValue))

	assert.Equal(t, expectedValue, actualValue)
}

// A Postgres database can hold traces of the deleted Go engine (#445). Their run is not in
// the journal, so a link to it would only give an error.
func TestTraceDetailToAPI_RunIDIsForJournalRuns(t *testing.T) {
	runID := uuid.New()
	trace := &store.TraceRead{}
	trace.EngineRunID = &runID
	assert.Equal(t, &runID, traceDetailToAPI(trace).RunId)
	assert.Equal(t, &runID, digestTraceToAPI(trace).RunId)

	definition := "checkout"
	trace.EngineDefinitionName = &definition
	assert.Nil(t, traceDetailToAPI(trace).RunId)
	assert.Nil(t, digestTraceToAPI(trace).RunId)
}
