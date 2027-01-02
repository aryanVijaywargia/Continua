package journal

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
)

const (
	// InlineLimit is the size, in bytes, up to which a payload reference holds its value
	// inline. A larger value is stored once, by its hash, in engine_payloads.
	InlineLimit = 16 << 10
	// maxInlineDepth is how deep the lists and objects of an inline value can nest. SQLite's
	// JSON functions, which the CHECKs and the indexes of the *_ref columns and of undo_spec
	// use, refuse JSON of more than 1000 levels. The rest is for the JSON around the value.
	maxInlineDepth = 500
	// MaxPayloadBytes is the largest value that the journal stores (design 6.1).
	MaxPayloadBytes = 8 << 20
	// previewBytes is how much of a larger value PrepareTruncated keeps.
	previewBytes = 1 << 20
	// payloadBatch is the most payloads that one transaction of DeleteUnreferencedPayloads
	// checks.
	payloadBatch = 100
)

// ErrPayloadTooLarge reports a value over MaxPayloadBytes.
var ErrPayloadTooLarge = errors.New("journal: payload too large")

// ErrPayloadDamaged reports a stored payload whose bytes do not match its hash.
var ErrPayloadDamaged = errors.New("journal: payload damaged")

// PayloadRef is a full, untruncated JSON value of the journal: an argument, a result or
// a run output. It holds a value of up to InlineLimit bytes in Value; a larger one, or one
// that nests deeper than maxInlineDepth, is stored by SHA256. Its JSON is the contract's
// PayloadRef, and a *_ref column holds it. A span keeps only a truncated copy of the value
// (pkg/truncation).
type PayloadRef struct {
	// Value is the value when it is inline.
	Value json.RawMessage `json:"value,omitempty"`
	// SHA256 is the SHA-256 of the value's bytes, in lowercase hex, when it is stored by
	// hash.
	SHA256 string `json:"sha256,omitempty"`
	// Size is the size of the value's JSON bytes.
	Size int64 `json:"size_bytes"`
	// Truncated is true when the value stands for a larger one (PrepareTruncated).
	Truncated bool `json:"truncated,omitempty"`
}

// PreparedPayload is a value that PreparePayload compacted and hashed.
type PreparedPayload struct {
	ref  PayloadRef
	body json.RawMessage
	// original is the size of the value before PrepareTruncated cut it.
	original int64
}

// Value returns the compacted value.
func (p *PreparedPayload) Value() json.RawMessage {
	return p.body
}

// SHA256 returns the hash of a value that the journal stores by hash, or "".
func (p *PreparedPayload) SHA256() string {
	return p.ref.SHA256
}

// PreparePayload compacts and hashes value for PutPayload. It uses no transaction: a
// caller prepares a large value before WithTx, so the file's one writer does not wait for
// the hash.
func PreparePayload(value json.RawMessage) (*PreparedPayload, error) {
	body, err := compactJSON(value)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxPayloadBytes {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrPayloadTooLarge, len(body), MaxPayloadBytes)
	}
	return prepared(body), nil
}

// PrepareTruncated is PreparePayload for a value that must not be refused: the result of
// a call that ran. In place of a value over MaxPayloadBytes it prepares an object with
// the marker _truncated, the size of the value and the start of its JSON text.
func PrepareTruncated(value json.RawMessage) (*PreparedPayload, error) {
	body, err := compactJSON(value)
	if err != nil {
		return nil, err
	}
	if len(body) <= MaxPayloadBytes {
		return prepared(body), nil
	}
	original := int64(len(body))
	var marker bytes.Buffer
	enc := json.NewEncoder(&marker)
	// Escaped HTML would make the preview up to six times as long.
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Truncated bool   `json:"_truncated"`
		Original  int64  `json:"original_size_bytes"`
		Preview   string `json:"preview"`
	}{true, original, strings.ToValidUTF8(string(body[:previewBytes]), "")}); err != nil {
		return nil, fmt.Errorf("truncate a payload: %w", err)
	}
	p := prepared(bytes.TrimSpace(marker.Bytes()))
	p.ref.Truncated = true
	p.original = original
	return p, nil
}

func compactJSON(value json.RawMessage) (json.RawMessage, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, value); err != nil {
		return nil, fmt.Errorf("payload is not JSON: %w", err)
	}
	return compact.Bytes(), nil
}

// prepared hashes a compact value that is within the limit.
func prepared(body json.RawMessage) *PreparedPayload {
	size := int64(len(body))
	p := &PreparedPayload{ref: PayloadRef{Size: size}, body: body, original: size}
	if size <= InlineLimit && !NestsDeeper(body, maxInlineDepth) {
		p.ref.Value = body
		return p
	}
	p.ref.SHA256 = hashOf(body)
	return p
}

// hashOf returns the SHA-256 of body in lowercase hex.
func hashOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// NestsDeeper reports whether the lists and objects of the JSON nest deeper than limit.
func NestsDeeper(body json.RawMessage, limit int) bool {
	depth, inString := 0, false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case inString && c == '\\':
			i++ // the escaped character can be a quote
		case c == '"':
			inString = !inString
		case inString:
		case c == '[' || c == '{':
			depth++
			if depth > limit {
				return true
			}
		case c == ']' || c == '}':
			depth--
		}
	}
	return false
}

// PutPayload stores p and returns its reference: inline, or by SHA-256 in engine_payloads. A
// value that is stored already is not stored again, so a fork or a replay that serves a recorded
// value costs nothing.
func (t *Tx) PutPayload(ctx context.Context, p *PreparedPayload) (PayloadRef, error) {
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

// DeleteUnreferencedPayloads deletes the payloads that no run, step or gate references,
// and returns how many it deleted. It checks them in the order of their hashes, at most
// payloadBatch in each transaction, so that the journal's other writes wait only for a
// few index lookups. A payload that a write adds behind the checked hashes waits for the
// next call. On a file without the engine tables it deletes nothing and creates no table.
//
// Each transaction reads the references and deletes in one step, so it keeps a payload
// that another write puts and references in its own transaction. A write that stores a
// reference must therefore put the payload in that transaction (PutPayload), also in a
// fork or a replay.
func (s *Store) DeleteUnreferencedPayloads(ctx context.Context) (deleted int64, err error) {
	exists, err := s.schemaExists(ctx)
	if !exists {
		return 0, err
	}
	for after, last := "", false; !last; {
		var n int64
		err := s.WithTx(ctx, func(ctx context.Context, tx *Tx) error {
			page, err := tx.q.PayloadPage(ctx, enginesqlite.PayloadPageParams{After: after, Batch: payloadBatch})
			if err != nil || len(page) == 0 {
				last = true
				return err
			}
			through := page[len(page)-1]
			n, err = tx.q.DeleteUnreferencedPayloads(ctx, enginesqlite.DeleteUnreferencedPayloadsParams{
				After: after, Through: through,
			})
			after, last = through, len(page) < payloadBatch
			return err
		})
		if err != nil {
			return deleted, fmt.Errorf("delete the unreferenced payloads: %w", err)
		}
		deleted += n
	}
	return deleted, nil
}

// Payload returns the bytes of the payload whose SHA-256, in lowercase hex, is hash. It
// checks them, so that a damaged file gives ErrPayloadDamaged and never a wrong value.
func (r reader) Payload(ctx context.Context, hash string) (json.RawMessage, error) {
	body, err := r.q.GetPayload(ctx, hash)
	if err != nil {
		return nil, rowErr(err, "payload "+hash)
	}
	if hashOf(body) != hash {
		return nil, fmt.Errorf("%w: the bytes of %s do not match it", ErrPayloadDamaged, hash)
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

// Value returns the value that ref names, from the reference or from engine_payloads.
func (s *Store) Value(ctx context.Context, ref PayloadRef) (json.RawMessage, error) {
	if ref.SHA256 == "" {
		return ref.Value, nil
	}
	return s.Payload(ctx, ref.SHA256)
}
