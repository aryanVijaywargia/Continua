package store_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
)

func TestNormalizeProjectName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "plain name", raw: "my-agent", want: "my-agent"},
		{name: "surrounding space is trimmed", raw: " \t my agent \n", want: "my agent"},
		{name: "limit counts characters, not bytes", raw: strings.Repeat("é", store.MaxProjectNameLength), want: strings.Repeat("é", store.MaxProjectNameLength)},
		{name: "empty", raw: "", wantErr: true},
		{name: "only space", raw: " \t ", wantErr: true},
		{name: "over the limit", raw: strings.Repeat("é", store.MaxProjectNameLength+1), wantErr: true},
		{name: "invalid UTF-8", raw: "agent\xff", wantErr: true},
		{name: "NUL", raw: "a\x00b", wantErr: true},
		{name: "tab", raw: "a\tb", wantErr: true},
		{name: "newline", raw: "a\nb", wantErr: true},
		{name: "DEL", raw: "a\x7fb", wantErr: true},
		{name: "C1 control", raw: "a\u0085b", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := store.NormalizeProjectName(tt.raw)
			if tt.wantErr {
				require.ErrorIs(t, err, store.ErrInvalidProjectName)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
