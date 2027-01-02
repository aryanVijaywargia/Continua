package policy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// ChangedError reports a new document that was made from a version that is not active any
// more. Nothing was stored.
type ChangedError struct{ Base, Active int64 }

func (e *ChangedError) Error() string {
	return fmt.Sprintf("the document was made from policy version %d, but version %d is active: nothing was stored", e.Base, e.Active)
}

// reader is the journal, or a transaction on it.
type reader interface {
	ActivePolicy(context.Context) (journal.Policy, error)
}

// Active returns the active version. Without a stored one, it is version 0 with the built-in
// document.
func Active(ctx context.Context, reads reader) (journal.Policy, error) {
	active, err := reads.ActivePolicy(ctx)
	if errors.Is(err, journal.ErrNotFound) {
		return journal.Policy{Doc: json.RawMessage(builtInDocument)}, nil
	}
	return active, err
}

// Put stores the document as the next version, which makes it active, when base is the active
// version. Else it fails with a ChangedError. When the active version has the same document, it
// returns that version and stores nothing, with any base: a request that is sent twice makes one
// version. Earlier versions stay, because runs keep the version that they started with.
func Put(ctx context.Context, engine *supervisor.Supervisor, base int64, d *Document) (journal.Policy, error) {
	var doc bytes.Buffer
	if err := json.Compact(&doc, d.raw); err != nil {
		return journal.Policy{}, fmt.Errorf("compact the policy: %w", err)
	}
	var stored journal.Policy
	err := engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		active, err := Active(ctx, tx)
		if err != nil {
			return err
		}
		if active.Version > 0 && sameJSON(active.Doc, doc.Bytes()) {
			stored = active
			return nil
		}
		if active.Version != base {
			return &ChangedError{Base: base, Active: active.Version}
		}
		stored, err = tx.PutPolicy(ctx, doc.Bytes())
		return err
	})
	return stored, err
}

// sameJSON reports whether two JSON texts differ at most in spaces, escapes and the order of
// the keys.
func sameJSON(a, b json.RawMessage) bool {
	var values [2]any
	for i, text := range []json.RawMessage{a, b} {
		var err error
		if values[i], err = decode(text); err != nil {
			return false
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}

// decode decodes one JSON value and keeps the digits of its numbers.
func decode(text json.RawMessage) (v any, err error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	err = decoder.Decode(&v)
	return v, err
}
