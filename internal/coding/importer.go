package coding

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
)

const (
	// roundEvery is the time between two looks at the live files, and at the folders for
	// new ones. fullEvery is the time between two looks at every file.
	roundEvery = 2 * time.Second
	fullEvery  = time.Minute
	// restShare and longestRest are how long a session rests after an import: so many times as long as
	// the import took, because each one counts the whole session again, and a long session at work
	// gets new lines all the time.
	restShare   = 50
	longestRest = 30 * time.Second
	// waitForResult is how long after the last change of its file a command can get a result.
	waitForResult = 24 * time.Hour
	// expireEvery is the time between two removals of the text that got too old.
	expireEvery = 24 * time.Hour
)

// Progress says how far the importer is.
type Progress struct {
	// FilesTotal counts the history files, FilesDone those that are read to their end, and
	// FilesFailed those that could not be read at the last try.
	FilesTotal, FilesDone, FilesFailed int
	// FailedOf has FilesFailed by agent.
	FailedOf  map[agentlog.Agent]int
	StartedAt time.Time
	// FinishedAt is when all files were read for the first time, or zero.
	FinishedAt time.Time
	// LastReadAt is when the importer last compared the store with the files.
	LastReadAt time.Time
}

// importer reads the history files into the DB, and goes on with what the agents add. It
// reads one file at a time, the main files before those of the subagents, the newest first.
type importer struct {
	db        *DB
	histories []agentlog.History
	// ask is true to read only what the user allowed, which another process can change.
	ask bool
	// guest is true in a process that is no server. The variables of an agent can name other
	// folders of histories there, so a file that it does not find is not gone.
	guest bool
	// projects has the id of the project of each file whose agent the user did not allow, by its
	// key.
	projects map[string]string
	// listErr and waiting are of the last look: what could not be listed, and how many files have
	// to be looked at again, because another process reads them too.
	listErr error
	waiting int
	// round is the time between two looks at the live files.
	round time.Duration

	// counted is true once the totals are those of this version of Continua.
	counted bool
	// expiredAt is when the importer last removed the text that got too old.
	expiredAt time.Time
	// done has the size and the time of each file at its last import, by its key, also when
	// that failed.
	done map[string]fileState
	// rests has until when the files of a session rest that were read before, by its MainKey.
	// It is nil in an importer that only reads what is there now.
	rests map[string]time.Time
	// left has the keys of the files that a round had no time for. They do not rest again, because the
	// main file of a session at work is always the first one.
	left map[string]bool
	// running has the commands without a result, by the key of their file and their SourceID.
	// The stored text can be hidden, masked or cut.
	running map[[2]string]runningCommand

	mu       sync.Mutex
	progress Progress
	// idle is true while the user allows nothing.
	idle bool
}

type fileState struct {
	size    int64
	modTime time.Time
	// name, startedBy and task are those of a subagent. The agent can write them after the file.
	name, startedBy, task string
	agent                 agentlog.Agent
	// session is the MainKey of the session of a subagent.
	session string
	failed  bool
}

func stateOf(file *agentlog.File) fileState {
	state := fileState{size: file.Size, modTime: file.ModTime, agent: file.Source.Agent}
	if subagent := file.Source.Subagent; subagent != nil {
		state.name, state.startedBy, state.task = subagent.Name, subagent.StartedBy, subagent.Task
		state.session = file.Source.MainKey
	}
	return state
}

// work is a file that changed, with the history that reads it.
type work struct {
	agentlog.File
	history agentlog.History
}

func newImporter(db *DB, histories []agentlog.History) *importer {
	return &importer{db: db, histories: histories, round: roundEvery, done: map[string]fileState{}, left: map[string]bool{}, running: map[[2]string]runningCommand{}}
}

func (im *importer) state() Progress {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.progress
}

// run imports until ctx ends.
func (im *importer) run(ctx context.Context) {
	im.mu.Lock()
	im.progress = Progress{StartedAt: time.Now().UTC()}
	im.mu.Unlock()
	im.rests = map[string]time.Time{}
	timer := time.NewTimer(0)
	defer timer.Stop()
	var lastFull time.Time
	searched, lastErr := false, ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		started := time.Now()
		full := started.Sub(lastFull) >= fullEvery
		if full {
			lastFull = started
		}
		more, err := im.once(ctx, full, started.Add(im.round))
		if ctx.Err() != nil {
			return
		}
		if err == nil || errors.Is(err, ErrNoConsent) {
			lastErr = ""
		} else if err = withoutPath(err); err.Error() != lastErr { // Not again every round.
			lastErr = err.Error()
			slog.Error("coding_import_failed", "err", err)
		}
		if more {
			timer.Reset(0)
			continue
		}
		if !searched && err == nil {
			// The first page that somebody opens does not have to wait for it.
			searched = true
			im.db.SearchLater()
		}
		timer.Reset(im.round)
	}
}

// once lists the files and imports those that changed. It stops at the deadline and reports
// that there are more: the next call finds new activity first and then goes on.
func (im *importer) once(ctx context.Context, full bool, deadline time.Time) (more bool, err error) {
	if full {
		// After a failed rebuild, text that must be gone is still in the file.
		if err := im.db.finishRemoval(ctx); err != nil {
			return false, err
		}
	}
	if !im.counted {
		// Not when the file opens: the start of the server would wait for it.
		if err := im.db.updateTotals(ctx); err != nil {
			return false, err
		}
		im.counted = true
	}
	allowed := &Permission{}
	if im.ask {
		if allowed, err = im.db.Permission(ctx); err != nil {
			return false, err
		}
		im.mu.Lock()
		im.idle = allowed.none()
		im.mu.Unlock()
		if allowed.none() {
			if !im.guest { // What is stored still gets too old. A guest lets go of the file at once.
				err = im.daily(ctx, allowed)
			}
			return false, cmp.Or(err, ErrNoConsent)
		}
	}
	if full || im.projects == nil {
		im.projects = map[string]string{} // A folder can be a part of another project now.
	}
	im.listErr, im.waiting = nil, 0
	deleted, err := im.db.Deleted(ctx)
	if err != nil {
		return false, err
	}
	var todo []work
	var listErrs error
	var leftOut []agentlog.Source
	total := 0
	listed := map[string]bool{}
	for _, history := range im.histories {
		if im.ask && !slices.Contains(allowed.Agents, history.Agent()) && len(allowed.Projects[history.Agent()]) == 0 {
			continue
		}
		files, listErr := history.Files(full)
		files = slices.DeleteFunc(files, func(file agentlog.File) bool {
			isDeleted := deleted.Has(&file.Source)
			if isDeleted && !deleted[file.Source.Key] {
				leftOut = append(leftOut, file.Source)
			}
			return isDeleted
		})
		listErrs = errors.Join(listErrs, listErr)
		if full && listErr == nil && !im.guest {
			if err := im.db.markMissing(ctx, history.Agent(), files); err != nil {
				return false, err
			}
		}
		if im.ask && !slices.Contains(allowed.Agents, history.Agent()) {
			mains := map[string]*agentlog.File{}
			all := slices.Clone(files) // DeleteFunc moves the others.
			for i := range all {
				if all[i].Source.Subagent == nil {
					mains[all[i].Source.Key] = &all[i]
				}
			}
			files = slices.DeleteFunc(files, func(file agentlog.File) bool {
				project := im.projectOf(history, cmp.Or(mains[file.Source.MainKey], &file))
				im.projects[file.Source.Key] = project
				return !allowed.Covers(history.Agent(), project)
			})
		}
		total += len(files)
		for i := range files {
			file := &files[i]
			if full {
				listed[file.Source.Key] = true
			}
			file.ModTime = file.ModTime.Truncate(time.Microsecond) // As it is stored.
			changed, err := im.changed(ctx, history, file, full)
			if err != nil {
				return false, err
			}
			if changed && !im.rest(file) {
				todo = append(todo, work{*file, history})
			}
		}
	}
	im.listErr = listErrs
	if err := im.db.rememberDeleted(ctx, deleted, leftOut); err != nil {
		return false, err
	}
	if full && listErrs == nil {
		maps.DeleteFunc(im.done, func(key string, _ fileState) bool { return !listed[key] })
		maps.DeleteFunc(im.rests, func(_ string, until time.Time) bool { return time.Now().After(until) })
		maps.DeleteFunc(im.running, func(id [2]string, _ runningCommand) bool { return !awaitsResults(im.done[id[0]].modTime) })
	}
	slices.SortStableFunc(todo, func(a, b work) int {
		return cmp.Or(cmp.Compare(flag(a.Source.Subagent != nil), flag(b.Source.Subagent != nil)), b.ModTime.Compare(a.ModTime))
	})
	for i := range todo {
		im.report(total, len(todo)-i)
		if i > 0 && time.Now().After(deadline) { // Each call gets on, also when the look took long.
			for j := range todo[i:] {
				im.left[todo[i+j].Source.Key] = true
			}
			return true, listErrs
		}
		delete(im.left, todo[i].Source.Key)
		state, started := stateOf(&todo[i].File), time.Now()
		err := im.importSafely(ctx, todo[i].history, &todo[i].File)
		im.restAfter(&todo[i].File, time.Since(started))
		if err != nil {
			if ctx.Err() != nil {
				return false, err
			}
			if errors.Is(err, ErrNoConsent) {
				return true, listErrs // The next call asks what it still may read.
			}
			if errors.Is(err, ErrMoved) || errors.Is(err, errRewritten) {
				im.waiting++
			}
			if errors.Is(err, ErrMoved) || errors.Is(err, ErrDeleted) || errors.Is(err, errRewritten) {
				continue // The next round looks again.
			}
			state.failed = true
			// The path is private text, and the log is a file that people share.
			slog.Warn("coding_file_failed", "file", todo[i].Source.Key, "err", withoutPath(err))
		}
		im.done[todo[i].Source.Key] = state
	}
	im.report(total, im.waiting)
	if err := im.daily(ctx, allowed); err != nil {
		return false, errors.Join(listErrs, err)
	}
	return false, listErrs
}

// rest reports whether a file with something new has to wait, because its session was read just now.
func (im *importer) rest(file *agentlog.File) bool {
	state, read := im.done[file.Source.Key]
	return read && !state.failed && !im.left[file.Source.Key] && time.Now().Before(im.rests[file.Source.MainKey])
}

// restAfter lets a session rest after an import that took so long. The imports of its files add up.
func (im *importer) restAfter(file *agentlog.File, took time.Duration) {
	if im.rests == nil {
		return
	}
	key, now := file.Source.MainKey, time.Now()
	until := im.rests[key]
	if until.Before(now) {
		until = now
	}
	if until = until.Add(restShare * took); until.After(now.Add(longestRest)) {
		until = now.Add(longestRest)
	}
	im.rests[key] = until
}

// daily does what is enough once a day.
func (im *importer) daily(ctx context.Context, allowed *Permission) error {
	if time.Since(im.expiredAt) < expireEvery {
		return nil
	}
	im.expiredAt = time.Now()
	old, err := im.oldFolders(ctx, allowed)
	err = errors.Join(err, im.db.FindProjects(ctx, old), im.db.ExpireText(ctx))
	if err != nil {
		im.expiredAt = im.expiredAt.Add(fullEvery - expireEvery) // Not again in every round.
	}
	return err
}

// oldFolders returns the folders whose path went away with their old text, by their id, as far as a
// history file that the user lets Continua read still says it.
func (im *importer) oldFolders(ctx context.Context, allowed *Permission) (map[string]string, error) {
	if im.guest {
		return nil, nil
	}
	rows, err := im.db.q.ListFilesOfOldFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the files of old folders: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	rowOf := make(map[string]*codingsqlite.ListFilesOfOldFoldersRow, len(rows))
	for i := range rows {
		rowOf[rows[i].FileKey] = &rows[i]
	}
	old := map[string]string{}
	for _, history := range im.histories {
		if im.ask && !slices.Contains(allowed.Agents, history.Agent()) && len(allowed.Projects[history.Agent()]) == 0 {
			continue // To list the files opens them.
		}
		files, _ := history.Files(true) // Those that can be listed are enough.
		for i := range files {
			row := rowOf[files[i].Source.Key]
			if row == nil || old[row.Folder] != "" || im.ask && !allowed.Covers(history.Agent(), deref(row.Project)) {
				continue
			}
			in, err := history.Where(&files[i])
			if in = repositoryFolder(in); err == nil && repositoryID(in) == row.Folder {
				old[row.Folder] = in
			}
		}
	}
	return old, nil
}

// projectOf returns the id of the project in which the session of a file was. It looks only at where
// that was, and returns "" for a file that does not say it, which has to wait.
func (im *importer) projectOf(history agentlog.History, file *agentlog.File) string {
	if id := im.projects[file.Source.Key]; id != "" {
		return id
	}
	in, err := history.Where(file)
	if err != nil || in == "" {
		return ""
	}
	project, _ := im.db.folders.projectOf(repositoryFolder(in))
	if project == "" {
		return ""
	}
	im.projects[file.Source.Key] = repositoryID(project)
	return im.projects[file.Source.Key]
}

// store is DB.Import for a file that the user still lets Continua read: they can take that back
// while the file is read, also in another process.
func (im *importer) store(ctx context.Context, history agentlog.History, file *agentlog.File, fn func(*Update) error) error {
	return im.db.Import(ctx, &file.Source, func(u *Update) error {
		if im.ask {
			may, err := u.q.MayRead(ctx, codingsqlite.MayReadParams{Agent: string(history.Agent()), Project: im.projects[file.Source.Key]})
			if err != nil {
				return fmt.Errorf("read the consent: %w", err)
			}
			if may == 0 {
				return ErrNoConsent
			}
		}
		return fn(u)
	})
}

// waitForOther is how long ReadAllowed waits for another process that reads the same file.
const waitForOther = 200 * time.Millisecond

// ReadAllowed reads what is new in these histories, as far as the user lets Continua read them, for
// about this long. It reports whether there is more: the next call goes on. A server that reads at
// the same time does no harm. What cannot be listed is left out, because it can be of any project,
// and so no error names a file. It fails with ErrNoConsent when the user allows nothing any more.
func (db *DB) ReadAllowed(ctx context.Context, atMost time.Duration, histories ...agentlog.History) (progress Progress, more bool, err error) {
	im, deadline := newImporter(db, histories), time.Now().Add(atMost)
	im.ask, im.guest = true, true
	for full := true; ; full = false {
		more, err = im.once(ctx, full, deadline)
		if err != nil && err == im.listErr { //nolint:errorlint // It is that value, or another error.
			slog.Warn("coding_list_failed", "err", withoutPath(err))
			err = nil
		}
		if err != nil {
			return im.state(), more, withoutPath(err)
		}
		if im.waiting > 0 && !more {
			more = true
			select {
			case <-ctx.Done():
				return im.state(), more, ctx.Err()
			case <-time.After(waitForOther):
			}
		}
		if !more || time.Now().After(deadline) {
			return im.state(), more, nil
		}
	}
}

// ReadOnce reads what these histories have now, whether or not the user lets Continua read
// the agent. It is for made-up histories.
func (db *DB) ReadOnce(ctx context.Context, histories ...agentlog.History) (Progress, error) {
	im := newImporter(db, histories)
	// Not a full look: the real files of the agent are not in these histories, and are not gone.
	_, err := im.once(ctx, false, time.Now().Add(time.Hour))
	return im.state(), err
}

// changed reports whether a file has something that is not stored. One that failed is tried
// again when it changes and at each full look.
func (im *importer) changed(ctx context.Context, history agentlog.History, file *agentlog.File, full bool) (bool, error) {
	state, ok := im.done[file.Source.Key]
	if !ok {
		source, err := im.db.q.GetSource(ctx, file.Source.Key)
		if errors.Is(err, sql.ErrNoRows) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("read the position in a history file: %w", err)
		}
		// A stop can come between two parts of a file.
		if int(source.ReaderVersion) != history.ReaderVersion() || source.ReadOffset < source.FileSize && !folder.IsMade(history) {
			return true, nil
		}
		task, err := im.storedTask(ctx, source.ID, stateOf(file).task)
		if err != nil {
			return false, err
		}
		state = fileState{
			task: task,
			size: source.FileSize, modTime: time.UnixMicro(source.ModifiedAt),
			name: orEmpty(source.SubagentName), startedBy: orEmpty(source.StartedBy),
		}
		if file.Source.Subagent != nil {
			session, err := im.db.q.GetSession(ctx, source.Session)
			if err != nil {
				return false, fmt.Errorf("read the session of a subagent: %w", err)
			}
			state.session = session.MainKey
		}
		im.done[file.Source.Key] = state
	}
	if full && state.failed {
		return true, nil
	}
	now := stateOf(file)
	if state.session != now.session {
		elsewhere, err := im.belongsElsewhere(ctx, file)
		if elsewhere || err != nil {
			return elsewhere, err
		}
	}
	return state.size != now.size || !state.modTime.Equal(now.modTime) || state.name != now.name || state.startedBy != now.startedBy || state.task != now.task, nil
}

// belongsElsewhere reports whether the store has a subagent in a session that is not its own.
func (im *importer) belongsElsewhere(ctx context.Context, file *agentlog.File) (bool, error) {
	elsewhere, err := im.db.q.BelongsElsewhere(ctx, codingsqlite.BelongsElsewhereParams{FileKey: file.Source.Key, MainKey: file.Source.MainKey})
	if err != nil {
		return false, fmt.Errorf("look for the session of a subagent: %w", err)
	}
	return elsewhere != 0, nil
}

// storedTask returns the task that is stored for a subagent, or task itself when the store
// cannot tell them apart: it can have only the length of a text.
func (im *importer) storedTask(ctx context.Context, source int64, task string) (string, error) {
	if task == "" {
		return "", nil
	}
	text, err := im.db.q.GetText(ctx, codingsqlite.GetTextParams{Source: source, Role: string(agentlog.Task)})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the task of a subagent: %w", err)
	}
	if text.OriginalBytes != int64(len(task)) || text.Text != nil && text.Cut == 0 && text.Masked == 0 && *text.Text != task {
		return "", nil
	}
	return task, nil
}

func (im *importer) report(total, left int) {
	failed, failedOf := 0, map[agentlog.Agent]int{}
	for _, state := range im.done {
		if state.failed {
			failed++
			failedOf[state.agent]++
		}
	}
	now := time.Now().UTC()
	im.mu.Lock()
	defer im.mu.Unlock()
	im.progress.FilesTotal, im.progress.FilesDone, im.progress.FilesFailed = total, total-left, failed
	im.progress.FailedOf = failedOf
	im.progress.LastReadAt = now
	if left == 0 && im.progress.FinishedAt.IsZero() {
		im.progress.FinishedAt = now
	}
}

// withoutPath returns the cause of an error of the file system without the path in it.
func withoutPath(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return fmt.Errorf("%s: %w", pathErr.Op, pathErr.Err)
	}
	return err
}

// markMissing notes which files are gone. What was read of them stays.
func (db *DB) markMissing(ctx context.Context, agent agentlog.Agent, files []agentlog.File) error {
	sources, err := db.q.ListSources(ctx, string(agent))
	if err != nil {
		return fmt.Errorf("list the history files that were read: %w", err)
	}
	there := make(map[string]bool, len(files))
	for i := range files {
		there[files[i].Source.Key] = true
	}
	sources = slices.DeleteFunc(sources, func(s codingsqlite.ListSourcesRow) bool { return (s.Missing == 0) == there[s.FileKey] })
	if len(sources) == 0 {
		return nil
	}
	err = db.add(ctx, func(q *codingsqlite.Queries) error {
		for _, source := range sources {
			if err := q.SetMissing(ctx, codingsqlite.SetMissingParams{Missing: 1 - source.Missing, ID: source.ID}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("note which history files are gone: %w", err)
	}
	return nil
}

// errTextLost reports that the store does not have the text of a running command, which says
// what its result means.
var errTextLost = errors.New("coding: the text of a running command is not stored")

// importSafely is importFile for any content of a file: one that the reader cannot handle
// must not stop the server, and with it the reading of all others.
func (im *importer) importSafely(ctx context.Context, history agentlog.History, file *agentlog.File) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = panicked("the reader", cause)
		}
	}()
	err = im.importFile(ctx, history, file, false)
	if errors.Is(err, errTextLost) {
		return im.importFile(ctx, history, file, true)
	}
	return err
}

// importFile stores what a file has after the stored position. A file that was written again,
// or that another version of the reader read, takes the place of what is stored in one
// transaction. Otherwise each batch commits, so the start of a long file shows early. With
// again it reads the file from its start in any case.
func (im *importer) importFile(ctx context.Context, history agentlog.History, file *agentlog.File, again bool) error {
	if file.Err != nil {
		return file.Err
	}
	db, key := im.db, file.Source.Key
	source, err := db.q.GetSource(ctx, key)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return fmt.Errorf("read the position in a history file: %w", err)
	}
	if !isNew && file.Source.Subagent != nil && !again {
		if again, err = im.belongsElsewhere(ctx, file); err != nil {
			return err
		}
	}
	position := positionOf(&source)
	f, err := folder.OpenOf(history, file.Path)
	if err != nil {
		return err
	}
	defer func() { f.Close() }()
	if !awaitsResults(file.ModTime) {
		// Not at the next full look: the first import reads all files before it, and these texts can be
		// a large part of an old file.
		defer maps.DeleteFunc(im.running, func(id [2]string, _ runningCommand) bool { return id[0] == key })
	}
	in, err := newInput(f, history.ReaderVersion())
	if err != nil {
		return err
	}
	goesOn := !isNew && !again && in.goOn(&position)
	if f.Packed() && !isNew && !goesOn { // It can only be read from its start to its end.
		start, ok := f.(io.Seeker)
		if ok { // It is in memory.
			_, err = start.Seek(0, io.SeekStart)
		} else {
			f.Close()
			f, err = folder.OpenOf(history, file.Path)
		}
		if err != nil {
			return err
		}
		if in, err = newInput(f, history.ReaderVersion()); err != nil {
			return err
		}
	}
	var state string
	var before agentlog.Stored
	if goesOn {
		state, before = position.ReaderState, stored{ctx: ctx, q: db.q, source: source.ID, key: key, running: im.running}
	}
	reader, err := history.NewReader(&file.Source, state, before)
	if err != nil {
		return err
	}
	// A stop between two parts of a compressed file would not show: its size says nothing about
	// the offsets.
	if (isNew || goesOn) && !f.Packed() {
		for !in.ended {
			part, err := in.next(ctx, reader)
			if err != nil {
				return err
			}
			// This can wait for a slow disk, and the transaction that asks again must not.
			db.folders.projectOf(repositoryFolder(part.batch.Folder))
			if err := im.store(ctx, history, file, part.apply); err != nil {
				return err
			}
			im.noteCommands(key, part.batch)
		}
		return nil
	}
	return im.store(ctx, history, file, func(u *Update) error {
		if !goesOn {
			if err := u.Reset(); err != nil {
				return err
			}
		}
		for !in.ended {
			part, err := in.next(ctx, reader)
			if err != nil {
				return err
			}
			if err := part.apply(u); err != nil {
				return err
			}
			im.noteCommands(key, part.batch)
		}
		return nil
	})
}

// awaitsResults reports whether a command in a file that changed last at this time can still get its
// result.
func awaitsResults(modTime time.Time) bool { return time.Since(modTime) <= waitForResult }

// runningCommand has the texts of a command. output is what it printed so far, or nil.
type runningCommand struct {
	text   string
	output *agentlog.Text
}

// noteCommands keeps the texts of the commands that have no result yet.
func (im *importer) noteCommands(key string, batch *agentlog.Batch) {
	texts := make(map[int64]string, len(batch.Commands))
	for i := range batch.Commands {
		texts[batch.Commands[i].Seq] = batch.Commands[i].Text
	}
	outputs := map[int64]*agentlog.Text{}
	for i := range batch.Texts {
		if text := &batch.Texts[i]; text.Role == agentlog.Output {
			outputs[text.N] = text
		}
	}
	for i := range batch.Steps {
		step := &batch.Steps[i]
		if !step.Command {
			continue
		}
		id := [2]string{key, step.SourceID}
		// The program that ran a command can end before it, and then nothing says how it went.
		if !step.End.IsZero() && step.Mark != agentlog.NoResult {
			delete(im.running, id)
			continue
		}
		command := im.running[id]
		if text, ok := texts[step.Seq]; ok {
			command.text = text
		}
		if output := outputs[step.Seq]; output != nil {
			command.output = output
		}
		im.running[id] = command
	}
}

// stored implements agentlog.Stored for one file.
type stored struct {
	ctx    context.Context
	q      *codingsqlite.Queries
	source int64
	// key and running are as in importer.running.
	key     string
	running map[[2]string]runningCommand
}

func (s stored) Step(sourceID string) (step *agentlog.Step, command string, err error) {
	row, err := s.q.GetStep(s.ctx, codingsqlite.GetStepParams{SourceID: sourceID, Source: s.source})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read a step: %w", err)
	}
	step = &agentlog.Step{
		Seq: row.Seq, Request: int(row.Request), SourceID: sourceID, Kind: agentlog.Kind(row.Kind), Name: row.Name,
		Message: row.MessageKey, Start: time.UnixMicro(row.StartedAt).UTC(), Command: row.IsCommand == 1,
		Tokens: agentlog.Tokens{
			Input: row.InputTokens, CacheWrite: row.CacheWriteTokens, CacheRead: row.CacheReadTokens, Output: row.OutputTokens,
		},
		Mark: agentlog.Mark(orEmpty(row.Mark)), StartedSubagent: orEmpty(row.StartedSubagent), Skill: orEmpty(row.Skill),
		CacheWriteLong: row.CacheWriteLongTokens, Fast: row.Fast == 1,
	}
	if row.EndedAt != nil {
		step.End = time.UnixMicro(*row.EndedAt).UTC()
	}
	if command, ok := s.running[[2]string{s.key, sourceID}]; ok {
		return step, command.text, nil
	}
	if row.Command == nil && row.IsCommand == 1 && (step.End.IsZero() || step.Mark == agentlog.NoResult) {
		return nil, "", errTextLost
	}
	return step, orEmpty(row.Command), nil
}

func (s stored) Output(sourceID string) (output string, size int64, err error) {
	if output := s.running[[2]string{s.key, sourceID}].output; output != nil {
		return output.Text, cmp.Or(output.Size, int64(len(output.Text))), nil
	}
	row, err := s.q.GetOutput(s.ctx, codingsqlite.GetOutputParams{SourceID: sourceID, Source: s.source})
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read the output of a step: %w", err)
	}
	if row.Text == nil || row.Masked > 0 { // Without its secrets it has another length.
		return "", 0, errTextLost
	}
	return *row.Text, row.OriginalBytes, nil
}

func (s stored) HasRequest(recordID string) (bool, error) {
	found, err := s.q.HasRequest(s.ctx, codingsqlite.HasRequestParams{RecordID: recordID, Source: s.source})
	if err != nil {
		return false, fmt.Errorf("look for a request: %w", err)
	}
	return found != 0, nil
}

func (s stored) HasListed(extension agentlog.Extension) (bool, error) {
	found, err := s.q.HasListed(s.ctx, codingsqlite.HasListedParams{Source: s.source, Kind: string(extension.Kind), Name: extension.Name})
	if err != nil {
		return false, fmt.Errorf("look for a skill or a server: %w", err)
	}
	return found != 0, nil
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// panicked is the error for what stopped a part of the program.
func panicked(part string, cause any) error {
	if bug, ok := cause.(runtime.Error); ok { // Other values can have text of the user.
		return fmt.Errorf("%s panicked: %w", part, bug)
	}
	return fmt.Errorf("%s panicked", part)
}
