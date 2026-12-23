package antigravity

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/readtest"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteAntigravity(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(filepath.Join(dir, "gemini")))
}
