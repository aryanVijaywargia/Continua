package coding

import (
	"context"
	"log/slog"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/codex"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/config"
)

// Module provides the section of a server that keeps its data in SQLite, and runs it.
var Module = fx.Module("coding", fx.Provide(newModuleService), fx.Invoke(func(*Service) {}))

// LocalHistories returns the histories that the agents of this user write.
func LocalHistories() (histories []agentlog.History) {
	if folder, err := claudecode.DefaultFolder(); err != nil {
		slog.Warn("coding_no_history", "err", err) // The rest of the server works without a home folder.
	} else {
		histories = append(histories, claudecode.NewHistory(folder))
	}
	if folder, err := codex.DefaultFolder(); err != nil {
		slog.Warn("coding_no_history", "err", err)
	} else {
		histories = append(histories, codex.NewHistory(folder))
	}
	return histories
}

// newModuleService opens the file at once and not in the start hook, as the platform's store does:
// Fx gives all start hooks 15 s, and a migration of a large file takes longer.
func newModuleService(lc fx.Lifecycle, cfg *config.Config) *Service {
	s := NewService(cfg.Database.CodingFile(), LocalHistories()...)
	if places, err := agentsetup.DefaultPlaces(); err != nil {
		slog.Warn("coding_no_setup", "err", err)
	} else {
		s.SetPlaces(&places)
	}
	s.Open(context.Background())
	lc.Append(fx.StartStopHook(s.Start, s.Close))
	return s
}
