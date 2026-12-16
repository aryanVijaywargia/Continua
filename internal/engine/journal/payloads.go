package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
)

const (
	// InlineLimit is the size, in bytes, up to which a payload reference holds its value
	// inline. A larger value is stored once, by its hash, in engine_payloads.
	InlineLimit = 16 << 10
	// MaxPayloadBytes is the largest value that the journal stores (design 6.1).
	MaxPayloadBytes = 8 << 20
)

// ErrPayloadTooLarge reports a value over MaxPayloadBytes.
var ErrPayloadTooLarge = errors.New("journal: payload too large")

// PayloadRef is a full, untruncated JSON value of the journal: an argument, a result or
// a run output. It holds a value of up to InlineLimit bytes in Value; a larger one is
// stored by SHA256. Its JSON is the contract's PayloadRef, and a *_ref column holds it.
// A span keeps only a truncated copy of the value (pkg/truncation).
type PayloadRef struct {
	// Value is the value when it is inline.
	Value json.RawMessage `json:"value,omitempty"`
	// SHA256 is the SHA-256 of the value's bytes, in lowercase hex, when it is stored by
	// hash.
	SHA256 string `json:"sha256,omitempty"`
	// Size is the size of the value's JSON bytes.
	Size int64 `json:"size_bytes"`
}

// PreparedPayload is a value that PreparePayload compacted and hashed.
type PreparedPayload struct {
	ref PayloadRef
	// body is the value's bytes when it is stored by hash.
	body []byte
}

// PreparePayload compacts and hashes value for PutPayload. It uses no transaction: a
// caller prepares a large value before WithTx, so the file's one writer does not wait for
// the hash.
func PreparePayload(value json.RawMessage) (PreparedPayload, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, value); err != nil {
		return PreparedPayload{}, fmt.Errorf("payload is not JSON: %w", err)
	}
	body := compact.Bytes()
	size := int64(len(body))
	switch {
	case size > MaxPayloadBytes:
		return PreparedPayload{}, fmt.Errorf("%w: %d bytes, the limit is %d", ErrPayloadTooLarge, size, MaxPayloadBytes)
	case size <= InlineLimit:
		return PreparedPayload{ref: PayloadRef{Value: body, Size: size}}, nil
	}
	sum := sha256.Sum256(body)
	return PreparedPayload{ref: PayloadRef{SHA256: hex.EncodeToString(sum[:]), Size: size}, body: body}, nil
}

// PutPayload stores p and returns its reference: inline up to InlineLimit bytes, else by
// SHA-256 in engine_payloads. A value that is stored already is not stored again, so a
// fork or a replay that serves a recorded value costs nothing.
func (t *Tx) PutPayload(ctx context.Context, p PreparedPayload) (PayloadRef, error) {
	if p.ref.SHA256 == "" {
		return p.ref, nil
	}
	if err := t.q.PutPayload(ctx, enginesqlite.PutPayloadParams{
		Sha256: p.ref.SHA256, SizeBytes: p.ref.Size, Body: p.body, CreatedAt: t.now.UnixMicro(),
	}); err != nil {
		return PayloadRef{}, fmt.Errorf("store payload %s: %w", p.ref.SHA256, err)
	}
	return p.ref, nil
}

// Payload returns the bytes of the payload whose SHA-256, in lowercase hex, is hash.
func (r reader) Payload(ctx context.Context, hash string) (json.RawMessage, error) {
	body, err := r.q.GetPayload(ctx, hash)
	if err != nil {
		return nil, rowErr(err, "payload "+hash)
	}
	return body, nil
}

// Value returns the value that ref names, from the reference or from engine_payloads.
func (r reader) Value(ctx context.Context, ref PayloadRef) (json.RawMessage, error) {
	if ref.SHA256 == "" {
		return ref.Value, nil
	}
	return r.Payload(ctx, ref.SHA256)
}

// Payload returns the bytes of the payload whose SHA-256, in lowercase hex, is hash.
func (s *Store) Payload(ctx context.Context, hash string) (json.RawMessage, error) {
	return read(ctx, s, fmt.Errorf("payload %s: %w", hash, ErrNotFound), func(r reader) (json.RawMessage, error) {
		return r.Payload(ctx, hash)
	})
}
