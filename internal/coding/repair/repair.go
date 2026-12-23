// Package repair lets the user's own coding agent repair skills. The agent works in copies, in a folder of Continua
// that is gone afterwards. What it changed waits in the store until the user saves it (coding.DB.SaveRepair).
package repair

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
	"github.com/continua-ai/continua/internal/coding/helper"
)

var (
	// ErrRunning reports that one of the skills is in another repair, which works or waits for the user.
	ErrRunning = errors.New("one of these skills is in a repair already")
	// ErrNothing reports that none of the skills has a fault that an agent can repair.
	ErrNothing = errors.New("none of these skills has something to repair")
	// ErrTooMany reports that enough agents work already.
	ErrTooMany = errors.New("three repairs are running already")
)

const (
	// aliveEvery is how often a server says that its agent works, and deadAfter when another one stops to believe it.
	aliveEvery = 10 * time.Second
	deadAfter  = time.Minute
)

// maxRunning is how many agents work at the same time: each one uses the same limit.
const maxRunning = 3

// Agent is the one that does the work, a helper.Claude.
type Agent interface {
	Status(ctx context.Context) (helper.Status, error)
	Run(ctx context.Context, task *helper.Task) (says string, err error)
}

// Service runs the repairs of a server.
type Service struct {
	section *coding.Service
	agent   Agent
	// alive and dead are aliveEvery and deadAfter, and shorter in a test.
	alive, dead time.Duration

	mu sync.Mutex
	// running has the repairs of this process by their id.
	running map[string]*run
	closed  bool
	ended   sync.WaitGroup
}

type run struct {
	skills []string
	stop   context.CancelFunc
}

// New returns the repairs for the skills in this section.
func New(section *coding.Service, agent Agent) *Service {
	return &Service{section: section, agent: agent, alive: aliveEvery, dead: deadAfter, running: map[string]*run{}}
}

// List returns the repairs that work, wait or are saved, and the others of the last day, without their files.
func (s *Service) List(ctx context.Context) (repairs []coding.Repair, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list(ctx)
}

func (s *Service) list(ctx context.Context) (repairs []coding.Repair, err error) {
	err = s.section.View(func(db *coding.DB) error {
		repairs, err = db.Repairs(ctx, time.Now().Add(-24*time.Hour))
		isOfOther := func(r coding.Repair) bool { return r.State == coding.RepairWorking && s.running[r.ID()] == nil } //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		if err != nil || !slices.ContainsFunc(repairs, isOfOther) {
			return err
		}
		// Another server can work on it. When it does not say so any more, it ended while the agent worked.
		if err := db.StopDeadRepairs(ctx, s.dead); err != nil {
			return err
		}
		repairs, err = db.Repairs(ctx, time.Now().Add(-24*time.Hour))
		return err
	})
	return repairs, err
}

// Start lets the agent repair these skills in the background. targets are from answers.RepairTargets.
func (s *Service) Start(ctx context.Context, kind string, targets []answers.RepairTarget) (*coding.Repair, error) {
	if len(targets) == 0 {
		return nil, ErrNothing
	}
	status, err := s.agent.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.State != helper.Ready {
		return nil, helper.ErrNotReady
	}
	var skills []string
	for i := range targets {
		if !slices.Contains(skills, targets[i].Skill) {
			skills = append(skills, targets[i].Skill)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, context.Canceled
	}
	repairs, err := s.list(ctx)
	if err != nil {
		return nil, err
	}
	for i := range repairs {
		r := &repairs[i]
		isOpen := r.State == coding.RepairWorking || r.State == coding.RepairReady
		if isOpen && slices.ContainsFunc(r.Skills, func(name string) bool { return slices.Contains(skills, name) }) {
			return nil, ErrRunning
		}
	}
	if len(s.running) >= maxRunning {
		return nil, ErrTooMany
	}
	folder, err := s.newFolder()
	if err != nil {
		return nil, err
	}
	copies, err := copySkills(targets, folder)
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(folder))
	}
	var repair *coding.Repair
	err = s.section.View(func(db *coding.DB) error {
		id, err := db.StartRepair(ctx, kind, skills, status.Agent)
		if err == nil {
			repair, err = db.Repair(ctx, id)
		}
		return err
	})
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(folder))
	}
	working, stop := context.WithCancel(context.WithoutCancel(ctx)) // It goes on after the request.
	s.running[repair.ID()] = &run{skills: skills, stop: stop}
	s.ended.Add(1)
	go func() {
		defer s.ended.Done()
		defer stop()
		go s.keepAlive(working, repair.ID(), stop)
		s.work(working, repair.ID(), folder, copies)
	}()
	return repair, nil
}

// keepAlive says that the agent works until ctx ends, and stops it when the user did so in another server.
func (s *Service) keepAlive(ctx context.Context, id string, stop func()) {
	tick := time.NewTicker(s.alive)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		isAlive := true
		err := s.section.View(func(db *coding.DB) (err error) {
			isAlive, err = db.RepairIsAlive(ctx, id)
			return err
		})
		if err != nil && ctx.Err() == nil {
			slog.Warn("coding_repair_not_noted", "id", id, "err", err)
		} else if !isAlive {
			stop()
			return
		}
	}
}

// newFolder makes a folder for one run. Its path has no link in it, because the rules of the agent compare paths.
func (s *Service) newFolder() (string, error) {
	parent := filepath.Join(s.section.Folder(), coding.RepairsFolder)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("make a folder for the repair: %w", err)
	}
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("make a folder for the repair: %w", err)
	}
	if parent, err = filepath.Abs(parent); err != nil {
		return "", err
	}
	forgetOld(parent)
	folder, err := os.MkdirTemp(parent, "r-")
	if err != nil {
		return "", fmt.Errorf("make a folder for the repair: %w", err)
	}
	return folder, nil
}

// forgetOld deletes the copies of a server that ended while its agent worked.
func forgetOld(parent string) {
	entries, _ := os.ReadDir(parent)
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil && strings.HasPrefix(entry.Name(), "r-") && time.Since(info.ModTime()) > 2*time.Hour {
			if err := os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				slog.Warn("coding_repair_folder_stays", "path", entry.Name(), "err", err)
			}
		}
	}
}

// work runs the agent and stores what became of it.
func (s *Service) work(ctx context.Context, id, folder string, copies []skillCopy) {
	end := s.run(ctx, folder, copies)
	if err := os.RemoveAll(folder); err != nil {
		slog.Warn("coding_repair_folder_stays", "path", folder, "err", err)
	}
	// The id leaves the running ones only when its row says how it ended.
	s.mu.Lock()
	defer s.mu.Unlock()
	defer delete(s.running, id)
	err := s.section.View(func(db *coding.DB) error { return db.EndRepair(context.WithoutCancel(ctx), id, end) })
	if err != nil && !errors.Is(err, coding.ErrNoConsent) { // Else the user deleted everything in between.
		slog.Error("coding_repair_not_stored", "id", id, "err", err)
	}
}

func (s *Service) run(ctx context.Context, folder string, copies []skillCopy) *coding.Repair {
	task := &helper.Task{Folder: folder, Prompt: promptFor(copies)}
	for i := range copies {
		for _, project := range copies[i].Read {
			if place, err := filepath.EvalSymlinks(project); err == nil && !slices.Contains(task.Read, place) {
				task.Read = append(task.Read, place)
			}
		}
	}
	says, err := s.agent.Run(ctx, task)
	end := &coding.Repair{State: coding.RepairReady, Says: shownPaths(says, copies)}
	for i := range copies {
		if err != nil {
			break
		}
		var files []coding.RepairFile
		files, err = copies[i].changed()
		end.Files = append(end.Files, files...)
	}
	if err == nil && len(end.Files) > maxChanged {
		err = helper.Problem(fmt.Sprintf("The agent changed %d files, which is too much for a repair, so Continua took nothing of it.", len(end.Files)))
	}
	var problem helper.Problem
	var quoted *helper.Quoted
	switch {
	case ctx.Err() != nil:
		return &coding.Repair{State: coding.RepairStopped}
	case errors.As(err, &quoted):
		return &coding.Repair{State: coding.RepairFailed, Problem: string(quoted.Problem), Quote: quoted.Words}
	case errors.As(err, &problem):
		return &coding.Repair{State: coding.RepairFailed, Problem: string(problem)}
	case errors.Is(err, helper.ErrNotReady):
		return &coding.Repair{State: coding.RepairFailed, Problem: "The agent is not signed in any more."}
	case err != nil:
		slog.Error("coding_repair_failed", "err", err)
		return &coding.Repair{State: coding.RepairFailed, Problem: "Continua had an error during the work of the agent."}
	case len(end.Files) == 0:
		end.State = coding.RepairFailed
	}
	return end
}

// Stop ends the work of the agent. Its row says so at once.
func (s *Service) Stop(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.section.View(func(db *coding.DB) error { return db.StopRepair(ctx, id) }); err != nil {
		return err
	}
	if running := s.running[id]; running != nil {
		running.stop()
	}
	return nil
}

// StopAll ends the work of all agents and waits for that, before the user's data goes.
func (s *Service) StopAll() {
	s.mu.Lock()
	for _, running := range s.running {
		running.stop()
	}
	s.mu.Unlock()
	s.ended.Wait()
}

// Close is StopAll for the end of the server.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.StopAll()
}
