package coding

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// ErrNoConsent reports that the user has not let Continua read the histories, so the file
// does not exist.
var ErrNoConsent = errors.New("coding: the user has not let Continua read the session histories")

// ErrInUse reports that another process has the file open, so it cannot be deleted, and
// ErrOutdated that an older Continua wrote it, and that no server of this one has opened it yet.
// ErrTooNew reports that a newer Continua wrote it.
var (
	ErrInUse    = sqlite.ErrInUse
	ErrOutdated = sqlite.ErrSchemaTooOld
	ErrTooNew   = sqlite.ErrSchemaTooNew
)

// Service is the coding agents section of a running server: the file while there is one,
// and the user's decisions about it.
type Service struct {
	path      string
	histories []agentlog.History
	// places is where the agents keep the setup of the user.
	places agentsetup.Places
	// round is the time between two looks at the live files.
	round time.Duration

	// mu orders the decisions, and guards the rest.
	mu sync.RWMutex
	// db is nil before the consent, after DeleteAll, and when the file cannot open.
	db      *DB
	openErr error
	// started is true from Start to Close.
	started bool
	// importer runs while the file is open. stopImporter ends it and waits for that.
	importer     *importer
	stopImporter func()
}

// NewService returns the section that keeps its file at path and reads these histories, as
// far as the user allows it. Start opens the file.
func NewService(path string, histories ...agentlog.History) *Service {
	return &Service{path: path, histories: histories, round: roundEvery}
}

// Open opens the file when the user gave the consent earlier, and brings it up to date, which can take
// minutes. A file that cannot open does not stop the server: the section shows Err.
func (s *Service) Open(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openExisting(ctx)
}

// Start goes on reading, and opens the file first when Open did not.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = true
	if s.db == nil && s.openErr == nil {
		s.openExisting(ctx)
	}
	s.read(ctx, nil)
}

func (s *Service) openExisting(ctx context.Context) {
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

// read starts the importer, which asks in each round what the user lets Continua read. It goes on
// after the last one, or nil.
func (s *Service) read(ctx context.Context, last *importer) {
	if s.db == nil {
		return
	}
	// The importer outlives the request that started it.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ended := make(chan struct{})
	s.importer = newImporter(s.db, s.histories)
	s.importer.ask, s.importer.round = true, s.round
	if allowed, err := s.db.Permission(ctx); err == nil {
		s.importer.idle = allowed.none()
	}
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

// pause stops the importer and the search for findings, so that nothing is written while the user's
// decision takes effect, and nobody reads when the file is rebuilt. It returns the importer that ran,
// or nil.
func (s *Service) pause() *importer {
	last := s.importer
	if last != nil {
		s.stopImporter()
		s.importer, s.stopImporter = nil, nil
	}
	if s.db != nil {
		s.db.stopSearching()
	}
	return last
}

// missing says why there is no open file.
func (s *Service) missing() error { return cmp.Or(s.openErr, ErrNoConsent) }

// View runs fn on the open file, which stays open and keeps its settings until fn returns. It
// fails with ErrNoConsent while there is no file. fn must not call the Service.
func (s *Service) View(fn func(*DB) error) error {
	s.adopt()
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return s.missing()
	}
	return fn(s.db)
}

// adopt opens the file when another process created it since Start: the first check-up that an agent
// starts does that.
func (s *Service) adopt() {
	s.mu.RLock()
	wait := !s.started || s.db != nil || s.openErr != nil
	s.mu.RUnlock()
	if wait {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Stat(s.path); err != nil || !s.started || s.db != nil {
		return
	}
	ctx := context.Background() // The file stays open after the request that found it.
	s.open(ctx)
	s.read(ctx, nil)
}

// Folder is the folder of Continua, with the store and the skill tests.
func (s *Service) Folder() string { return filepath.Dir(s.path) }

// SetPlaces says where the agents keep the setup of the user. Without it there is none.
func (s *Service) SetPlaces(places *agentsetup.Places) { s.places = *places }

// Places returns where the agents keep the setup of the user.
func (s *Service) Places() *agentsetup.Places { return &s.places }

// Histories returns the histories that the section can read, whether or not the user allows
// it.
func (s *Service) Histories() []agentlog.History { return s.histories }

// Progress says how far the importer is, or reports false when it has nothing to read.
func (s *Service) Progress() (Progress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.importer == nil {
		return Progress{}, false
	}
	s.importer.mu.Lock()
	defer s.importer.mu.Unlock()
	return s.importer.progress, !s.importer.idle
}

// Close stops reading and closes the file.
func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = false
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

// AllowProject records that the user lets Continua read the sessions of all agents in a project,
// which ProjectFolder returned, creates the file and starts to read. It takes nothing back.
func (s *Service) AllowProject(ctx context.Context, project string) error {
	ctx = context.WithoutCancel(ctx) // A new file without a consent must not stay.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		s.open(ctx)
		if s.openErr != nil {
			return s.openErr
		}
	}
	agents := make([]agentlog.Agent, len(s.histories))
	for i, history := range s.histories {
		agents[i] = history.Agent()
	}
	defer s.read(ctx, s.pause())
	return s.db.allowProject(ctx, agents, project, time.Now().UnixMicro())
}

// AllowProject is Service.AllowProject for a program that is no server.
func AllowProject(ctx context.Context, path, project string, histories ...agentlog.History) error {
	s := NewService(path, histories...)
	return errors.Join(s.AllowProject(ctx, project), s.Close())
}

// ForbidProject takes back what AllowProject did for the project with this id. What was read stays.
func (s *Service) ForbidProject(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return s.missing()
	}
	defer s.read(context.WithoutCancel(ctx), s.pause())
	return s.db.forbidProject(ctx, id)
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

// waitForReader is how long DeleteAll waits for another process, whose reading ends when the consent
// is gone.
const waitForReader = 3 * time.Second

// DeleteAll deletes the file with its side files, and the consent, which is in it. The
// histories of the agents stay, and so do the skill tests, without their results. It also deletes a file that
// cannot open. While another process has it open, it fails with ErrInUse, and nothing more is read. While a skill test
// runs, it does nothing and fails with skilltest.ErrBusy.
func (s *Service) DeleteAll(ctx context.Context) error {
	ctx = context.WithoutCancel(ctx) // A half-deleted file must not stay closed.
	s.mu.Lock()
	defer s.mu.Unlock()
	tests, err := skillsuite.HoldAll(filepath.Dir(s.path))
	if err != nil {
		return err
	}
	defer tests.Release()
	s.pause()
	if s.db != nil {
		if err := s.db.forbidAll(ctx); err != nil {
			slog.Warn("coding_consent_stays", "err", err) // The file can be damaged, and goes anyway.
		}
	}
	if err := s.close(); err != nil {
		return fmt.Errorf("close %s: %w", s.path, err)
	}
	err = sqlite.Delete(ctx, s.path)
	for end := time.Now().Add(waitForReader); errors.Is(err, ErrInUse) && time.Now().Before(end); err = sqlite.Delete(ctx, s.path) {
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		s.open(ctx) // Another process has it open.
		s.read(ctx, nil)
		return fmt.Errorf("delete %s: %w", s.path, err)
	}
	s.openErr = nil
	return errors.Join(tests.Forget(), os.RemoveAll(filepath.Join(s.Folder(), RepairsFolder)))
}

// DeleteSession deletes one session, as DB.DeleteSession does.
func (s *Service) DeleteSession(ctx context.Context, id string) error {
	ctx = context.WithoutCancel(ctx) // The text must not stay in the file.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return s.missing()
	}
	defer s.read(ctx, s.pause())
	return s.db.DeleteSession(ctx, id)
}
