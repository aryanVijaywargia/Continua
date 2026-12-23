package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/continua-ai/continua/internal/agentlog/antigravity"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/codex"
	"github.com/continua-ai/continua/internal/agentlog/cursor"
	"github.com/continua-ai/continua/internal/agentlog/grok"
	"github.com/continua-ai/continua/internal/agentlog/opencode"
	"github.com/continua-ai/continua/internal/agentlog/pi"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/config"
)

// runCodingDemo writes made-up session histories to a temporary folder and reads them as the
// server reads real ones. It gives no consent, so the server still reads nothing.
func runCodingDemo(ctx context.Context, out io.Writer) (err error) {
	if err := applyLogLevel(slog.LevelWarn); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	path := cfg.Database.CodingFile()
	if path == "" {
		return errors.New("the coding agents section needs SQLite: unset DATABASE_URL")
	}
	dir, err := os.MkdirTemp("", "continua-demo-")
	if err != nil {
		return fmt.Errorf("make a folder for the sample sessions: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	options := samplekit.Options{End: time.Now()}
	if _, err := samplekit.Write(dir, options); err != nil {
		return err
	}
	if _, err := samplekit.WriteCodex(dir, options); err != nil {
		return err
	}
	for _, write := range []func(string, samplekit.Options) error{samplekit.WriteOpenCode, samplekit.WriteAntigravity, samplekit.WritePi, samplekit.WriteGrok, samplekit.WriteCursor} {
		if err := write(dir, options); err != nil {
			return err
		}
	}

	announceMigration(ctx, out, path, codingFile)
	db, err := coding.Open(ctx, path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	progress, err := db.ReadOnce(ctx,
		claudecode.NewHistory(filepath.Join(dir, "claude", "projects")),
		codex.NewHistory(filepath.Join(dir, "codex")),
		opencode.NewHistory(opencode.Places{Data: filepath.Join(dir, "opencode"), Config: filepath.Join(dir, "opencode-config")}),
		antigravity.NewHistory(filepath.Join(dir, "gemini")),
		pi.NewHistory(filepath.Join(dir, "pi")),
		grok.NewHistory(filepath.Join(dir, "grok", "sessions")),
		cursor.NewHistory(filepath.Join(dir, "cursor", "projects")),
	)
	if err != nil {
		return err
	}
	if progress.FilesFailed != 0 {
		return fmt.Errorf("%d of %d sample files could not be read", progress.FilesFailed, progress.FilesTotal)
	}
	fmt.Fprintf(out, "Read %d files with made-up sessions into %s.\n", progress.FilesDone, path)
	fmt.Fprintf(out, "Restart the server (`continua`) and open %s/agents\n", serverURL(cfg.Server.Host, cfg.Server.Port))
	return nil
}
