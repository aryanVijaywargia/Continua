package journal_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// A value of up to 16 KiB is stored inline, a larger one once by the SHA-256 of its
// bytes. Both read back whole.
func TestPayloads(t *testing.T) {
	t.Parallel()
	// text is a JSON string of n bytes, its quotes included.
	text := func(n int) string { return `"` + strings.Repeat("x", n-2) + `"` }
	tests := []struct {
		name  string
		value string
		// want is the stored value; empty means value.
		want       string
		wantInline bool
		wantErr    string
	}{
		{name: "compacts the value", value: "{ \"a\": [1, 2] }\n", want: `{"a":[1,2]}`, wantInline: true},
		{name: "null", value: "null", wantInline: true},
		{name: "16 KiB is inline", value: text(journal.InlineLimit), wantInline: true},
		{name: "one byte more is stored by hash", value: text(journal.InlineLimit + 1)},
		{name: "8 MiB is stored by hash", value: text(journal.MaxPayloadBytes)},
		{name: "one byte more is refused", value: text(journal.MaxPayloadBytes + 1), wantErr: journal.ErrPayloadTooLarge.Error()},
		{name: "not JSON", value: `{"a":`, wantErr: "payload is not JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			if tt.want == "" {
				tt.want = tt.value
			}
			var ref journal.PayloadRef
			put := func(tx *journal.Tx) (err error) {
				ref, err = tx.PutPayload(ctx, json.RawMessage(tt.value))
				return err
			}
			err := f.j.WithTx(ctx, put)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, tt.wantErr == journal.ErrPayloadTooLarge.Error(), errors.Is(err, journal.ErrPayloadTooLarge))
				return
			}
			require.NoError(t, err)
			// A value that is stored already is not stored again.
			require.NoError(t, f.j.WithTx(ctx, put))

			assert.Equal(t, int64(len(tt.want)), ref.Size)
			assert.Equal(t, tt.wantInline, ref.SHA256 == "")
			var stored int
			require.NoError(t, f.db.ReadDB().QueryRowContext(ctx, "SELECT count(*) FROM engine_payloads").Scan(&stored))
			if tt.wantInline {
				assert.Zero(t, stored)
				assert.Equal(t, tt.want, string(ref.Value))
			} else {
				assert.Equal(t, 1, stored)
				body, err := f.j.Payload(ctx, ref.SHA256)
				require.NoError(t, err)
				assert.Equal(t, tt.want, string(body))
			}
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				value, err := tx.Value(ctx, ref)
				require.NoError(t, err)
				assert.Equal(t, tt.want, string(value))
			})
		})
	}
}
