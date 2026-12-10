package sqlitespike

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestBusyHandlerGranularity: one connection holds the write lock for hold;
// another waits in BEGIN IMMEDIATE. The overshoot after release shows the
// busy handler's sleep step.
func TestBusyHandlerGranularity(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "busy.db")
	a := openTestDB(t, path)
	b := openTestDB(t, path)
	for _, hold := range []time.Duration{50 * time.Millisecond, 300 * time.Millisecond, 1200 * time.Millisecond} {
		tx, err := a.W.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		released := make(chan time.Time, 1)
		go func() {
			time.Sleep(hold)
			_ = tx.Rollback()
			released <- time.Now()
		}()
		start := time.Now()
		tx2, err := b.W.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := time.Now()
		_ = tx2.Rollback()
		rel := <-released
		t.Logf("hold %s: waited %s, overshoot after release %s", hold, got.Sub(start), got.Sub(rel))
	}
}
