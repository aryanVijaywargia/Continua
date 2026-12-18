package shim

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The name of a program can look like the fields after it.
func TestParseStat(t *testing.T) {
	t.Parallel()
	const rest = " 41 41 41 0 -1 4194304 1 2 3 4 5 6 7 8 20 0 1 0 123456 9 10"
	p, err := parseStat([]byte("42 (my) S 1 (tool) T" + rest))
	require.NoError(t, err)
	assert.Equal(t, process{parent: 41, start: 1234560, stopped: true}, p)
	for _, stat := range []string{"", "42 (tool) S 41", "42 (tool) S x" + rest[3:]} {
		_, err := parseStat([]byte(stat))
		assert.Error(t, err, stat)
	}
}
