package pg

import (
	"context"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// AISettings implements store.Store.
func (s *Store) AISettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.q.ListAISettings(ctx)
	if err != nil {
		return nil, err
	}
	settings := make(map[string]string, len(rows))
	for _, row := range rows {
		settings[row.Key] = row.Value
	}
	return settings, nil
}

// PutAISettings implements store.Store.
func (s *Store) PutAISettings(ctx context.Context, values map[string]string) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for key, value := range values {
		if value == "" {
			err = tx.q.DeleteAISetting(ctx, key)
		} else {
			err = tx.q.PutAISetting(ctx, platform.PutAISettingParams{Key: key, Value: value})
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
