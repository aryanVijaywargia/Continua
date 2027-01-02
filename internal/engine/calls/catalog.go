package calls

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// PutToolCatalog stores an MCP server's tools/list result, any JSON value, as the
// snapshot of the project's run for this server. It replaces an earlier one. The run can
// have ended: a replay of it needs the catalog (#590).
func PutToolCatalog(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, server string, catalog json.RawMessage,
) error {
	return engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		run, err := projectRun(ctx, tx, projectID, runID)
		if err != nil {
			return err
		}
		catalogs, err := tx.ToolCatalogs(ctx, &run)
		if errors.Is(err, journal.ErrPayloadDamaged) {
			// Each shim of the run sends its catalog when it lists the tools. None can restore the
			// other ones.
			catalogs = map[string]json.RawMessage{}
		} else if err != nil {
			return err
		}
		catalogs[server] = catalog
		var all bytes.Buffer
		enc := json.NewEncoder(&all)
		enc.SetEscapeHTML(false) // keeps the size of the catalog
		if err := enc.Encode(catalogs); err != nil {
			return fmt.Errorf("encode the tool catalogs of run %s: %w", runID, err)
		}
		prepared, err := journal.PreparePayload(all.Bytes())
		if err != nil {
			return err
		}
		ref, err := tx.PutPayload(ctx, prepared)
		if err != nil {
			return err
		}
		run.ToolCatalog = &ref
		_, err = tx.UpdateRun(ctx, &run)
		return err
	})
}

// ToolCatalog returns the snapshot of the project's run for an MCP server. With replay, it
// returns the one that the run answers tools/list with while it replays: the snapshot of its
// source run. A run that does not replay has none (journal.ErrNotFound).
func ToolCatalog(
	ctx context.Context, engine *supervisor.Supervisor, projectID, runID uuid.UUID, server string, replay bool,
) (json.RawMessage, error) {
	reads, err := engine.Journal(ctx)
	if err != nil {
		return nil, err
	}
	catalogs := reads.ToolCatalogs
	if replay {
		catalogs = reads.ReplayToolCatalogs
	}
	all, err := catalogs(ctx, projectID, runID)
	if err != nil {
		return nil, err
	}
	catalog, ok := all[server]
	if !ok {
		return nil, fmt.Errorf("tool catalog of server %q in run %s: %w", server, runID, journal.ErrNotFound)
	}
	return catalog, nil
}
