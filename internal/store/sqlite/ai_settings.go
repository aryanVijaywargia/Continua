package sqlite

import (
	"context"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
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
	return s.writeTx(ctx, func(tx *Tx) error {
		for key, value := range values {
			var err error
			if value == "" {
				err = tx.q.DeleteAISetting(ctx, key)
			} else {
				err = tx.q.PutAISetting(ctx, platformsqlite.PutAISettingParams{Key: key, Value: value, Now: tx.now})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}
