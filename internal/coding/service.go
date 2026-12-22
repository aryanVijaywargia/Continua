package coding

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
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
	path string

	// mu orders the decisions, and guards db and openErr.
	mu sync.Mutex
	// db is nil before the consent, after DeleteAll, and when the file cannot open.
	db      *DB
	openErr error
}

// NewService returns the section that keeps its file at path. Start opens the file.
func NewService(path string) *Service { return &Service{path: path} }

// Start opens the file when the user gave the consent earlier. A file that cannot open does
// not stop the server: the section shows Err.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	s.open(ctx)
}

func (s *Service) open(ctx context.Context) {
	s.db, s.openErr = Open(ctx, s.path)
	if s.openErr != nil {
		slog.Error("coding_open_failed", "path", s.path, "err", s.openErr)
	}
}

// Close closes the file.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.close()
}

func (s *Service) close() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Err returns why the file cannot open, or nil.
func (s *Service) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openErr
}

// View runs fn, which only reads, on the file. The file stays open until fn returns.
func (s *Service) View(fn func(*DB) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openErr != nil {
		return s.openErr
	}
	if s.db == nil {
		return ErrNoConsent
	}
	return fn(s.db)
}

// Consent records that the user lets Continua read the histories of these agents and of no
// others, and creates the file. The settings change before anything is read, so a user who
// hides the text first never has it stored.
func (s *Service) Consent(ctx context.Context, agents []agentlog.Agent, change SettingsChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		s.open(context.WithoutCancel(ctx)) // A file that is there without a consent would stay.
		if s.openErr != nil {
			return s.openErr
		}
	}
	return s.db.setConsents(ctx, agents, change, time.Now().UnixMicro())
}

// ChangeSettings changes the settings, as DB.ChangeSettings does.
func (s *Service) ChangeSettings(ctx context.Context, change SettingsChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return errors.Join(ErrNoConsent, s.openErr)
	}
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
		return fmt.Errorf("delete %s: %w", s.path, err)
	}
	s.openErr = nil
	return nil
}

// DeleteSession deletes one session, as DB.DeleteSession does.
func (s *Service) DeleteSession(ctx context.Context, id string) error {
	return s.View(func(db *DB) error { return db.DeleteSession(context.WithoutCancel(ctx), id) })
}
