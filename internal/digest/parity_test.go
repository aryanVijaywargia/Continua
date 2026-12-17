package digest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Vitest test web/src/utils/digestParity.test.ts runs the same fixtures
// through the debugger's analyses.
func TestParity(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob("testdata/parity/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			var fixture struct {
				Input    Input           `json:"input"`
				Expected json.RawMessage `json:"expected"`
			}
			require.NoError(t, json.Unmarshal(data, &fixture))

			got, err := json.Marshal(analyze(&fixture.Input).analysis)
			require.NoError(t, err)
			assert.JSONEq(t, string(fixture.Expected), string(got))
		})
	}
}
