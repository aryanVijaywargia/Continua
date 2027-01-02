package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
)

// Policy is one version of the workspace policy document. The highest version is the
// active one.
type Policy struct {
	Version   int64
	Doc       json.RawMessage
	CreatedAt time.Time
}

// PutPolicy stores doc as the next policy version, which makes it the active one.
func (t *Tx) PutPolicy(ctx context.Context, doc json.RawMessage) (Policy, error) {
	row, err := t.q.InsertPolicy(ctx, enginesqlite.InsertPolicyParams{Doc: string(doc), CreatedAt: t.now.UnixMicro()})
	if err != nil {
		return Policy{}, fmt.Errorf("store the policy: %w", err)
	}
	return policyFromRow(row), nil
}

// ActivePolicy returns the active policy version, or ErrNotFound when none is stored.
func (r reader) ActivePolicy(ctx context.Context) (Policy, error) {
	row, err := r.q.GetActivePolicy(ctx)
	if err != nil {
		return Policy{}, rowErr(err, "active policy")
	}
	return policyFromRow(row), nil
}

// Policy returns one version of the policy, or ErrNotFound.
func (r reader) Policy(ctx context.Context, version int64) (Policy, error) {
	row, err := r.q.GetPolicy(ctx, version)
	if err != nil {
		return Policy{}, rowErr(err, fmt.Sprintf("policy version %d", version))
	}
	return policyFromRow(row), nil
}

// ActivePolicy returns the active policy version, or ErrNotFound when none is stored.
func (s *Store) ActivePolicy(ctx context.Context) (Policy, error) {
	return read(ctx, s, fmt.Errorf("active policy: %w", ErrNotFound), func(r reader) (Policy, error) {
		return r.ActivePolicy(ctx)
	})
}

// Policy returns one version of the policy, or ErrNotFound.
func (s *Store) Policy(ctx context.Context, version int64) (Policy, error) {
	return read(ctx, s, fmt.Errorf("policy version %d: %w", version, ErrNotFound), func(r reader) (Policy, error) {
		return r.Policy(ctx, version)
	})
}

func policyFromRow(row enginesqlite.EnginePolicy) Policy {
	return Policy{Version: row.Version, Doc: json.RawMessage(row.Doc), CreatedAt: fromMicros(row.CreatedAt)}
}
