//go:build darwin || linux

package proc_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

func TestGone(t *testing.T) {
	t.Parallel()
	self, err := proc.Read(os.Getpid())
	require.NoError(t, err)
	assert.False(t, proc.Gone(os.Getpid(), self.Start))
	assert.True(t, proc.Gone(os.Getpid(), self.Start+1), "another process with the pid")
	assert.True(t, proc.Gone(1<<30, self.Start), "no such process")
}
