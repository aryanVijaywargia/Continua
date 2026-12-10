//go:build unix

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
