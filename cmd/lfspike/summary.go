package main

import (
	"context"
	"net"

	"github.com/continua-ai/continua/engine/pkg/sqlitespike"
)

func listen(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }

// engineSummary checks the engine state in SQL: run counts by status and
// wait kind, history contiguity, order results, and file integrity.
func engineSummary(ctx context.Context, db *sqlitespike.DB, full bool) (map[string]any, error) {
	out := map[string]any{}
	byStatus := map[string]int{}
	rows, err := db.R.QueryContext(ctx, `SELECT i.definition_name || ':' || r.status ||
			COALESCE(':' || json_extract(r.waiting_for, '$.kind'), ''), COUNT(*)
		FROM engine_runs AS r JOIN engine_instances AS i ON i.id = r.instance_id GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return nil, err
		}
		byStatus[k] = n
	}
	rows.Close()
	out["runs"] = byStatus

	if !full {
		return out, nil
	}
	checks := map[string]string{
		// Every run's history is 1..n with no gap or duplicate.
		"history_gaps": `SELECT COUNT(*) FROM (SELECT run_id FROM engine_history GROUP BY run_id
			HAVING COUNT(*) != MAX(sequence_no) OR MIN(sequence_no) != 1)`,
		// Each completed order's result matches its input number.
		"bad_order_results": `SELECT COUNT(*) FROM engine_runs AS r JOIN engine_instances AS i ON i.id = r.instance_id
			WHERE i.definition_name = 'spike.order' AND r.status = 'completed'
			  AND (json_extract(r.result, '$.charged') != 'charge-' || substr(i.instance_key, 7)
			    OR json_extract(r.result, '$.shipped[1]') != 'label-' || substr(i.instance_key, 7))`,
		// An activity scheduled twice in one run would be a replay bug.
		"duplicate_schedules": `SELECT COUNT(*) FROM (SELECT run_id, json_extract(payload, '$.activity_key') AS k FROM engine_history
			WHERE event_type = 'activity.scheduled' GROUP BY run_id, k HAVING COUNT(*) > 1)`,
		"activity_reruns": `SELECT COUNT(*) FROM engine_activity_tasks WHERE attempt_count > 1`,
		"pending_inbox":   `SELECT COUNT(*) FROM engine_inbox WHERE status = 'pending'`,
		"history_rows":    `SELECT COUNT(*) FROM engine_history`,
	}
	for name, q := range checks {
		var n int
		if err := db.R.QueryRowContext(ctx, q).Scan(&n); err != nil {
			return nil, err
		}
		out[name] = n
	}
	var integrity string
	if err := db.R.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return nil, err
	}
	out["integrity"] = integrity
	return out, nil
}
