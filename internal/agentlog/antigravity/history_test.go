package antigravity

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/readtest"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteAntigravity(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(filepath.Join(dir, "gemini")))
}

// A protobuf message has no field for a count of 0.
func TestCountsOf_ZeroIsNotThere(t *testing.T) {
	t.Parallel()
	row := func(counts ...byte) []byte {
		about := append([]byte{4<<3 | 2, byte(len(counts))}, counts...)
		return append([]byte{1<<3 | 2, byte(len(about))}, about...)
	}
	assert.Equal(t, agentlog.Tokens{Input: 90}, countsOf(row(2<<3, 90)).tokens, "a request without an answer")
	assert.Equal(t, agentlog.Tokens{Input: 90, CacheRead: 7, Output: 5}, countsOf(row(2<<3, 90, 3<<3, 5, 5<<3, 7)).tokens)
	assert.Equal(t, agentlog.Tokens{}, countsOf([]byte("another format")).tokens)
}
