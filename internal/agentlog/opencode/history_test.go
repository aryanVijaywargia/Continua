package opencode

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
	require.NoError(t, samplekit.WriteOpenCode(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(Places{
		Data: filepath.Join(dir, "opencode"), Config: filepath.Join(dir, "opencode-config"),
	}))
}
