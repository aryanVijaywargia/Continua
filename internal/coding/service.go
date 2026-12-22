package coding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// ErrNoConsent reports that the user has not let Continua read the histories, so the file
// does not exist.
var ErrNoConsent = errors.New("coding: the user has not let Continua read the session histories")

// Service is the coding agents section of a running server: the file while there is one,
// and the user's decisions about it.
type Service struct {
	path      string
	histories []agentlog.History
	// round is the time between two looks at the live files.
	round time.Duration

	// mu orders the decisions, and guards the rest.
	mu sync.RWMutex
	// db is nil before the consent, after DeleteAll, and when the file cannot open.
	db      *DB
	openErr error
	// importer runs while the user lets Continua read an agent. stopImporter ends it and
	// waits for that.
	importer     *importer
	stopImporter func()
}

// NewService returns the section that keeps its file at path and reads these histories, as
// far as the user allows it. Start opens the file.
func NewService(path string, histories ...agentlog.History) *Service {
	return &Service{path: path, histories: histories, round: roundEvery}
}

// Start opens the file when the user gave the consent earlier, and goes on reading. A file that cannot open does
// not stop the server: the section shows Err.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	s.open(ctx)
	s.read(ctx, nil)
}

func (s *Service) open(ctx context.Context) {
	s.db, s.openErr = Open(ctx, s.path)
	if s.openErr != nil {
		slog.Error("coding_open_failed", "path", s.path, "err", s.openErr)
	}
}

// read starts the importer for the agents that the user lets Continua read. It goes on after
// the last one, or nil.
func (s *Service) read(ctx context.Context, last *importer) {
	if s.db == nil {
		return
	}
	agents, err := s.db.Consents(ctx)
	if err != nil {
		slog.Error("coding_import_failed", "err", err)
		return
	}
	var histories []agentlog.History
	for _, history := range s.histories {
		if slices.Contains(agents, history.Agent()) {
			histories = append(histories, history)
		}
	}
	if len(histories) == 0 {
		return
	}
	// The importer outlives the request that started it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ended := make(chan struct{})
	s.importer = newImporter(s.db, histories)
	s.importer.round = s.round
	if last != nil {
		s.importer.running = last.running
	}
	s.stopImporter = func() {
		cancel()
		<-ended
	}
	go func(im *importer) {
		defer close(ended)
		im.run(ctx)
	}(s.importer)
}

// pause stops the importer, so that nothing is written while the user's decision takes
// effect. It returns the importer that ran, or nil.
func (s *Service) pause() *importer {
	last := s.importer
	if last != nil {
		s.stopImporter()
		s.importer, s.stopImporter = nil, nil
	}
	return last
}

// missing says why there is no open file.
func (s *Service) missing() error { return cmp.Or(s.openErr, ErrNoConsent) }

// View runs fn on the open file, which stays open and keeps its settings until fn returns. It
// fails with ErrNoConsent while there is no file. fn must not call the Service.
func (s *Service) View(fn func(*DB) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return s.missing()
	}
	return fn(s.db)
}

// Histories returns the histories that the section can read, whether or not the user allows
// it.
func (s *Service) Histories() []agentlog.History { return s.histories }

// Progress says how far the importer is, or reports false when none runs.
func (s *Service) Progress() (Progress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.importer == nil {
		return Progress{}, false
	}
	return s.importer.state(), true
}

// Close stops reading and closes the file.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.close()
}

func (s *Service) close() error {
	s.pause()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Err returns why the file cannot open, or nil.
func (s *Service) Err() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.openErr
}

// Consent records that the user lets Continua read the histories of these agents and of no
// others, and creates the file. The settings change before anything is read, so a user who
// hides the text first never has it stored.
func (s *Service) Consent(ctx context.Context, agents []agentlog.Agent, change SettingsChange) error {
	ctx = context.WithoutCancel(ctx) // A new file without a consent must not stay.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		s.open(ctx)
		if s.openErr != nil {
			return s.openErr
		}
	}
	defer s.read(ctx, s.pause())
	return s.db.setConsents(ctx, agents, change, time.Now().UnixMicro())
}

// ChangeSettings changes the settings, as DB.ChangeSettings does.
func (s *Service) ChangeSettings(ctx context.Context, change SettingsChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return s.missing()
	}
	defer s.read(context.WithoutCancel(ctx), s.pause())
	return s.db.ChangeSettings(ctx, change)
}

// DeleteAll deletes the file with its side files, and the consent, which is in it. The
// histories of the agents stay. It also deletes a file that cannot open.
func (s *Service) DeleteAll(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx) // A half-deleted file must not stay closed.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.close(); err != nil {
		return fmt.Errorf("close %s: %w", s.path, err)
	}
	if err := sqlite.Delete(ctx, s.path); err != nil {
		s.open(ctx) // Another process has it open.
		s.read(ctx, nil)
		return fmt.Errorf("delete %s: %w", s.path, err)
	}
	s.openErr = nil
	return nil
}

// DeleteSession deletes one session, as DB.DeleteSession does.
func (s *Service) DeleteSession(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx) // The text must not stay in the file.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return s.missing()
	}
	s.pause()
	defer s.read(ctx)
	return s.db.DeleteSession(ctx, id)
}
