package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"time"

	"github.com/spf13/cobra"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/ingest"
)

// demoProjectName is the project that continua demo writes to.
const demoProjectName = "demo"

// demoBatches holds the sample traces, one ingest batch per file. Every batch has a
// fixed batch_key, so a second continua demo finds each batch already ingested and
// writes nothing. Each run moves the timestamps to its own time, so ingest answers a
// second run's batch with ingest.ErrBatchKeyConflict, not as a duplicate.
//
//go:embed demodata/*.json
var demoBatches embed.FS

func demoCmd() *cobra.Command {
	coding := false
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Load sample traces into the demo project",
		Long: `Load sample agent traces into the project named "demo", through the same ingest
path that the API uses. demo opens the database itself (the SQLite file in
$CONTINUA_HOME, or DATABASE_URL) and applies the migrations first, so the server does
not need to run. A second run adds nothing.

With --coding, demo loads made-up sessions of a coding agent into the coding agents section
instead (coding.db next to the SQLite file). It reads no session of yours. A server that
runs shows the section after a restart.

demo logs only warnings and errors unless LOG_LEVEL is set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if coding {
				return runCodingDemo(cmd.Context(), cmd.OutOrStdout())
			}
			return runDemo(cmd.Context(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().BoolVar(&coding, "coding", false, "load made-up sessions into the coding agents section")
	return cmd
}

func runDemo(ctx context.Context, out io.Writer) (err error) {
	if err := applyLogLevel(slog.LevelWarn); err != nil {
		return err
	}
	// demo serves no requests, so it needs no token for a non-loopback HOST.
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	batches, err := loadDemoBatches(time.Now())
	if err != nil {
		return err
	}

	st, closeStore, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeStore()) }()

	project, err := st.GetOrCreateProjectByName(ctx, demoProjectName)
	if err != nil {
		return fmt.Errorf("get or create the %q project: %w", demoProjectName, err)
	}
	service := ingest.NewService(st, ingest.NewProcessor(st))
	var added int32
	for _, batch := range batches {
		resp, err := service.Ingest(ctx, project.ID, batch)
		if errors.Is(err, ingest.ErrBatchKeyConflict) {
			slog.Info("demo_batch_already_loaded", "batch_key", batch.BatchKey)
			continue
		}
		if err != nil {
			return fmt.Errorf("ingest sample batch %s: %w", batch.BatchKey, err)
		}
		added += resp.TraceCount
	}

	if added == 0 {
		fmt.Fprintf(out, "The sample traces are already in project %q.\n", demoProjectName)
	} else {
		fmt.Fprintf(out, "Loaded %d sample traces into project %q.\n", added, demoProjectName)
	}
	fmt.Fprintf(out, "With the server running (`continua`) at its default URL, open %s/traces?project_id=%s\n",
		serverURL(cfg.Server.Host, cfg.Server.Port), project.ID)
	return nil
}

// loadDemoBatches reads the sample batches and moves all their timestamps by one
// offset, so the newest is now: the traces show as recent runs and keep their order
// and durations.
func loadDemoBatches(now time.Time) ([]*ingest.IngestRequest, error) {
	paths, err := fs.Glob(demoBatches, "demodata/*.json")
	if err != nil {
		return nil, fmt.Errorf("list the sample batches: %w", err)
	}
	batches := make([]*ingest.IngestRequest, 0, len(paths))
	for _, path := range paths {
		data, err := demoBatches.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read sample batch %s: %w", path, err)
		}
		var batch ingest.IngestRequest
		if err := json.Unmarshal(data, &batch); err != nil {
			return nil, fmt.Errorf("decode sample batch %s: %w", path, err)
		}
		batches = append(batches, &batch)
	}

	var latest time.Time
	forEachDemoTime(batches, func(t *time.Time) {
		if t.After(latest) {
			latest = *t
		}
	})
	offset := now.Sub(latest)
	forEachDemoTime(batches, func(t *time.Time) { *t = t.Add(offset) })
	return batches, nil
}

// forEachDemoTime calls fn with every timestamp that is set in batches.
func forEachDemoTime(batches []*ingest.IngestRequest, fn func(*time.Time)) {
	visit := func(times ...*time.Time) {
		for _, t := range times {
			if t != nil {
				fn(t)
			}
		}
	}
	for _, batch := range batches {
		for i := range batch.Traces {
			visit(batch.Traces[i].StartTime, batch.Traces[i].EndTime)
		}
		for i := range batch.Spans {
			visit(&batch.Spans[i].StartTime, batch.Spans[i].EndTime)
		}
		for i := range batch.Events {
			visit(batch.Events[i].EventTs)
		}
	}
}
