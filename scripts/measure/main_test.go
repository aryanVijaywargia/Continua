//go:build unix

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

func TestParseCPUTime(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		value string
		want  time.Duration
	}{
		{value: "0:00.33", want: 330 * time.Millisecond},
		{value: "12:03.50", want: 12*time.Minute + 3500*time.Millisecond},
		{value: "1:02:03", want: time.Hour + 2*time.Minute + 3*time.Second},
	}

	for _, tc := range testCases {
		t.Run(tc.value, func(t *testing.T) {
			t.Parallel()
			got, err := parseCPUTime(tc.value)
			require.NoError(t, err)
			assert.InDelta(t, tc.want, got, float64(time.Millisecond))
		})
	}
}

func TestParseSize(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]int64{"512K": 512 << 10, "25.5M": 51 << 19, "1G": 1 << 30, "4096": 4096} {
		got, err := parseSize(value)
		require.NoError(t, err)
		assert.Equal(t, want, got, value)
	}
}

// The embedding stub answers as the OpenAI client of the server reads it: one vector of
// each text, the same for the same text.
func TestEmbedServer(t *testing.T) {
	t.Parallel()
	stub := newEmbedServer()
	t.Cleanup(stub.Close)
	embedder, err := llm.NewEmbedder(&llm.Config{Provider: "openai", BaseURL: stub.URL + "/v1", Model: "stub-embed", APIKey: "not-a-real-key"})
	require.NoError(t, err)
	got, err := embedder.Embed(context.Background(), []string{"plan", "search", "plan"}, false)
	require.NoError(t, err)
	require.Len(t, got.Vectors, 3)
	assert.Len(t, got.Vectors[0], embedDimensions)
	assert.Equal(t, got.Vectors[0], got.Vectors[2])
	assert.NotEqual(t, got.Vectors[0], got.Vectors[1])
	assert.Equal(t, int64(1), stub.requests.Load())
}
