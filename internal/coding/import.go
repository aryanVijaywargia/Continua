package coding

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
)

// ErrMoved reports that another process has read the history file further meanwhile.
var ErrMoved = errors.New("coding: another process reads this history file")

// ErrDeleted reports that the user deleted the session of this history file.
var ErrDeleted = errors.New("coding: the user deleted this session")

// Position is how far the reader is in a history file.
type Position struct {
	// Offset is the end of the last line that was read.
	Offset int64
	// Fingerprint is of the bytes at the start and before Offset, Size and ModTime are of
	// the whole file: together they show new lines and a file that was written again.
	Fingerprint string
	Size        int64
	ModTime     time.Time
	// ReaderVersion is the version of the reader that read the file, and ReaderState what
	// it needs to go on. The state has no private text.
	ReaderVersion int
	ReaderState   string
}

// Position reads where the reader is in the file with this key. It is zero for a new file.
func (db *DB) Position(ctx context.Context, key string) (Position, error) {
	source, err := db.q.GetSource(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return Position{}, nil
	}
	if err != nil {
		return Position{}, fmt.Errorf("read the position in a history file: %w", err)
	}
	return positionOf(&source), nil
}

func positionOf(source *codingsqlite.Source) Position {
	return Position{
		Offset: source.ReadOffset, Fingerprint: source.Fingerprint, Size: source.FileSize,
		ModTime: time.UnixMicro(source.ModifiedAt), ReaderVersion: int(source.ReaderVersion),
		ReaderState: source.ReaderState,
	}
}

// Update is a write transaction that changes what is stored of one history file.
type Update struct {
	ctx  context.Context
	q    *codingsqlite.Queries
	hide bool
	// expired is the time before which text is too old to store. It is zero to store all.
	expired time.Time
	from    *agentlog.Source
	folders *folders
	source  codingsqlite.Source
	session codingsqlite.Session

	// messages has the rows of the messages that this Update has looked up.
	messages map[string]int64
	// added has the keys of new messages, the earliest at addedFrom.
	added     []string
	addedFrom int64
	// affected has the sessions that shared a message which this Update removed.
	affected []int64
	removed  bool
	// moved is true when the file went to another session.
	moved bool
	// addressed is set when a project got the address of its repository, so that it can have copies.
	addressed bool
	// wasStored is true when the file was stored before, and again when it is stored from its start
	// then.
	again, wasStored bool
}

// Import fails with ErrDeleted for a file of a session that the user deleted. Otherwise it
// runs fn in one transaction that changes what is stored of source, and then computes
// the owners and the totals of the sessions that this touches.
func (db *DB) Import(ctx context.Context, source *agentlog.Source, fn func(*Update) error) error {
	var removed, addressed bool
	err := db.add(ctx, func(q *codingsqlite.Queries) error {
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return fmt.Errorf("read the settings: %w", err)
		}
		for _, key := range append([]string{source.Key}, source.Parents...) {
			deleted, err := q.IsDeleted(ctx, codingsqlite.IsDeletedParams{MainKey: source.MainKey, FileKey: key})
			if err != nil {
				return fmt.Errorf("look for a deleted session: %w", err)
			}
			if deleted != 0 {
				return ErrDeleted
			}
		}
		u := &Update{
			ctx: ctx, q: q, hide: settings.HideText == 1, expired: expiry(settings.KeepTextDays, time.Now()),
			from: source, folders: db.folders, messages: map[string]int64{},
		}
		if err := u.open(); err != nil {
			return fmt.Errorf("open a history file: %w", err)
		}
		if err := fn(u); err != nil {
			return err
		}
		if err := u.finish(); err != nil {
			return fmt.Errorf("compute the totals: %w", err)
		}
		removed, addressed = u.again || u.moved, u.addressed
		return nil
	})
	if removed {
		db.found.drop() // A step can get the id of one that is gone.
	}
	if err == nil && (addressed || removed || db.toJoin.Load()) {
		if err := db.joinCopies(ctx); err != nil {
			slog.Warn("coding_join_failed", "err", err) // The file is stored, and the next import tries it again.
		}
	}
	return err
}

// open finds the rows of the file and of its session, and creates them for a new one.
func (u *Update) open() error {
	var err error
	u.source, err = u.q.GetSource(u.ctx, u.from.Key)
	if err == nil {
		u.wasStored = true
		if u.session, err = u.q.GetSession(u.ctx, u.source.Session); err != nil {
			return err
		}
		elsewhere, err := u.q.BelongsElsewhere(u.ctx, codingsqlite.BelongsElsewhereParams{FileKey: u.from.Key, MainKey: u.from.MainKey})
		if err != nil || elsewhere == 0 {
			return err
		}
		if err := u.leave(); err != nil {
			return fmt.Errorf("take a subagent out of its session: %w", err)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	u.session, err = u.q.GetSessionByMainKey(u.ctx, u.from.MainKey)
	if errors.Is(err, sql.ErrNoRows) {
		err = u.newSession()
	}
	if err != nil {
		return err
	}
	if follows := u.from.GoesOnFrom; follows != "" && deref(u.session.FollowsKey) != follows {
		if err := u.q.SetFollows(u.ctx, codingsqlite.SetFollowsParams{ID: u.session.ID, FollowsKey: &follows}); err != nil {
			return err
		}
	}
	subagent := ""
	if u.from.Subagent != nil {
		subagent = u.from.Subagent.ID
	}
	u.source, err = u.q.InsertSource(u.ctx, codingsqlite.InsertSourceParams{
		Session: u.session.ID, FileKey: u.from.Key, SubagentID: subagent,
	})
	return err
}

// leave removes what is stored of the file from a session that is not its own, and that
// session too when it had nothing else.
func (u *Update) leave() error {
	if err := errors.Join(u.removing(), u.noteOldText()); err != nil {
		return err
	}
	u.moved = true
	if err := u.q.DeleteSource(u.ctx, u.source.ID); err != nil {
		return err
	}
	left, err := u.q.CountSources(u.ctx, u.session.ID)
	if err != nil {
		return err
	}
	if left > 0 {
		u.affected = append(u.affected, u.session.ID)
		return u.q.DescribeSession(u.ctx, u.session.ID)
	}
	u.affected = slices.DeleteFunc(u.affected, func(id int64) bool { return id == u.session.ID })
	return u.q.DeleteSession(u.ctx, u.session.ID)
}

// newSession adds the session. Its id is the name of its file. The same name can be in two
// history folders, when the user moved a repository: the second one that is read gets a
// suffix, so both stay in the list. The messages that they share count once, in the session
// that the names of the files pick.
func (u *Update) newSession() error {
	id := u.from.SessionID
	taken, err := u.q.PublicIDTaken(u.ctx, id)
	if err != nil {
		return err
	}
	if taken != 0 {
		id += "-" + u.from.MainKey[:min(8, len(u.from.MainKey))]
	}
	u.session, err = u.q.InsertSession(u.ctx, codingsqlite.InsertSessionParams{
		Agent: string(u.from.Agent), PublicID: id, MainKey: u.from.MainKey, FileName: u.from.SessionID,
	})
	if err != nil {
		return err
	}
	return u.q.SetFollowed(u.ctx, codingsqlite.SetFollowedParams{ID: &u.session.ID, MainKey: &u.from.MainKey})
}

// Reset removes everything that is stored of the file, before Apply stores the file from its
// start again.
func (u *Update) Reset() error {
	u.again = u.wasStored
	if err := u.removing(); err != nil {
		return err
	}
	if err := u.noteOldText(); err != nil {
		return err
	}
	clear(u.messages)
	u.source.ReadOffset, u.source.Repository, u.source.AgentVersion = 0, nil, nil
	for _, remove := range []func(context.Context, int64) error{
		u.q.DeleteSourceTexts, u.q.DeleteSourceWorkElsewhere, u.q.DeleteSourceCommands, u.q.DeleteSourceListed, u.q.DeleteSourceSteps, u.q.DeleteSourceRequests,
		u.q.DeleteSourceMessages, u.q.DeleteSourceUnknowns, u.q.DeleteSourceVersions, u.q.ClearSource,
	} {
		if err := remove(u.ctx, u.source.ID); err != nil {
			return fmt.Errorf("remove the old rows of a history file: %w", err)
		}
	}
	return u.q.DescribeSession(u.ctx, u.session.ID)
}

// noteOldText asks for a rebuild when the rows of the file that go now have text that is too
// old: expiry looks only at the rows that are there when it comes.
func (u *Update) noteOldText() error {
	old, err := u.q.HasOldText(u.ctx, codingsqlite.HasOldTextParams{Source: u.source.ID, Before: u.expiredBefore()})
	if err != nil {
		return fmt.Errorf("look for old text of a history file: %w", err)
	}
	if old == 0 {
		return nil
	}
	return u.q.NoteRemoval(u.ctx)
}

// expiredBefore is expired as the store has it, before every text when all is kept.
func (u *Update) expiredBefore() int64 {
	if u.expired.IsZero() {
		return math.MinInt64
	}
	return u.expired.UnixMicro()
}

// removing notes the sessions that share messages with this one, before some of its messages
// go: the owners of the others can change.
func (u *Update) removing() error {
	u.removed = true
	sharing, err := u.q.SharingSessions(u.ctx, u.session.ID)
	if err != nil {
		return fmt.Errorf("find the sessions with the same messages: %w", err)
	}
	u.affected = append(u.affected, sharing...)
	return nil
}

// Apply stores a batch that the reader found between the offset from and the position to. It
// fails with ErrMoved when the stored rows do not end at from.
func (u *Update) Apply(batch *agentlog.Batch, from int64, to *Position) error {
	if u.source.ReadOffset != from {
		return ErrMoved
	}
	if err := u.apply(batch, to); err != nil {
		return fmt.Errorf("store a part of a history file: %w", err)
	}
	u.source.ReadOffset = to.Offset
	return nil
}

func (u *Update) apply(batch *agentlog.Batch, to *Position) error {
	if err := u.describe(batch, to); err != nil {
		return err
	}
	for _, number := range batch.Dropped {
		if err := u.dropRequest(int64(number)); err != nil {
			return err
		}
	}
	for i := range batch.Steps {
		if err := u.step(&batch.Steps[i]); err != nil {
			return err
		}
	}
	for i := range batch.Requests {
		if err := u.request(&batch.Requests[i]); err != nil {
			return err
		}
	}
	if err := u.extendRequests(batch); err != nil {
		return err
	}
	starts := make(map[int64]time.Time, len(batch.Commands))
	for i := range batch.Steps {
		if step := &batch.Steps[i]; step.Command {
			starts[step.Seq] = step.Start
		}
	}
	for i := range batch.Commands {
		if err := u.command(&batch.Commands[i], starts[batch.Commands[i].Seq]); err != nil {
			return err
		}
	}
	for _, at := range batch.Elsewhere {
		if err := u.q.AddWorkElsewhere(u.ctx, codingsqlite.AddWorkElsewhereParams{Source: u.source.ID, At: at.UnixMicro()}); err != nil {
			return err
		}
	}
	for _, listed := range batch.Listed {
		if err := u.q.AddListed(u.ctx, codingsqlite.AddListedParams{
			Source: u.source.ID, Kind: string(listed.Kind), Name: maskName(listed.Name),
		}); err != nil {
			return err
		}
	}
	for _, shown := range batch.Shown {
		if err := u.q.SetShown(u.ctx, codingsqlite.SetShownParams{
			Described: flag(shown.Description), Source: u.source.ID, Name: maskName(shown.Skill),
		}); err != nil {
			return err
		}
	}
	for _, invoked := range batch.Invoked {
		at := invoked.At.UnixMicro()
		if err := u.q.AddListed(u.ctx, codingsqlite.AddListedParams{
			Source: u.source.ID, Kind: string(agentlog.Skill), Name: maskName(invoked.Skill), InvokedAt: &at,
		}); err != nil {
			return err
		}
	}
	for _, invoked := range batch.Invoked {
		if i := strings.LastIndexByte(invoked.Skill, ':'); i > 0 {
			folder := invoked.Skill[i+1:]
			if err := u.q.NameSkillOfPlugin(u.ctx, codingsqlite.NameSkillOfPluginParams{
				Source: u.source.ID, FullName: &invoked.Skill, FolderName: &folder,
			}); err != nil {
				return err
			}
		}
	}
	for i := range batch.Texts {
		if batch.Texts[i].At.IsZero() {
			batch.Texts[i].At = to.ModTime
		}
		if err := u.text(&batch.Texts[i]); err != nil {
			return err
		}
	}
	for _, unknown := range batch.Unknowns {
		if err := u.q.AddUnknown(u.ctx, codingsqlite.AddUnknownParams{
			Source: u.source.ID, Level: string(unknown.Level), Name: nameOfUnknown(unknown.Name),
			Count: unknown.Count, FirstVersion: unknown.Version,
		}); err != nil {
			return err
		}
	}
	for _, version := range batch.Versions {
		if err := u.q.AddVersion(u.ctx, codingsqlite.AddVersionParams{Source: u.source.ID, Version: version}); err != nil {
			return err
		}
	}
	return u.q.UpdateSource(u.ctx, codingsqlite.UpdateSourceParams{
		ReadOffset: to.Offset, Fingerprint: to.Fingerprint, FileSize: to.Size, ModifiedAt: to.ModTime.UnixMicro(),
		ReaderVersion: int64(to.ReaderVersion), ReaderState: to.ReaderState,
		Records: batch.Records, KnownRecords: batch.KnownRecords, SkippedLines: batch.SkippedLines,
		ID: u.source.ID,
	})
}

// describe stores what the batch says about the whole file, and through it about the session.
func (u *Update) describe(batch *agentlog.Batch, to *Position) error {
	if folder := repositoryFolder(batch.Folder); folder != "" {
		if u.source.Repository == nil || batch.Moved {
			id := repositoryID(folder)
			u.source.Repository = &id
		}
		keep := all
		switch {
		case u.hide:
			keep = nothing
		case to.ModTime.Before(u.expired): // A new part of the file brings the path back.
			keep = onlyName
		}
		if err := u.folder(folder, *u.source.Repository, keep); err != nil {
			return err
		}
		if err := u.remote(folder, batch.Remote, keep); err != nil {
			return err
		}
	}
	if batch.Version != "" {
		u.source.AgentVersion = &batch.Version
	}
	if err := errors.Join(
		u.q.DescribeSource(u.ctx, codingsqlite.DescribeSourceParams{
			Repository: u.source.Repository, AgentVersion: u.source.AgentVersion, ID: u.source.ID,
		}),
		u.q.DescribeSession(u.ctx, u.session.ID),
	); err != nil {
		return err
	}
	subagent := u.from.Subagent
	if subagent == nil {
		return nil
	}
	if err := u.q.SetSubagent(u.ctx, codingsqlite.SetSubagentParams{
		Name: orNull(subagent.Name), StartedBy: orNull(subagent.StartedBy), ID: u.source.ID,
	}); err != nil || subagent.Task == "" {
		return err
	}
	return u.text(&agentlog.Text{Role: agentlog.Task, At: to.ModTime, Text: subagent.Task})
}

// folder stores the folder that a file named, and its project. id is the one of the file's first
// folder: an agent can go to another one.
func (u *Update) folder(folder, id string, keep keeps) error {
	if repositoryID(folder) != id {
		return u.q.UpsertRepository(u.ctx, codingsqlite.UpsertRepositoryParams{ID: id})
	}
	if err := storeRepository(u.ctx, u.q, folder, keep); err != nil {
		return err
	}
	project, there := u.folders.projectOf(folder)
	if !there {
		stored, err := u.q.ProjectOf(u.ctx, id)
		if err != nil {
			return err
		}
		if stored != nil { // What was found while the folder was there is better.
			// The path can have expired, and in the folder's own path it still is.
			for at := folder; keep != nothing && at != path.Dir(at); at = path.Dir(at) {
				if repositoryID(at) == *stored {
					return storeRepository(u.ctx, u.q, at, keep)
				}
			}
			return nil
		}
	}
	return linkProject(u.ctx, u.q, id, project, keep)
}

// remote stores the address of the repository of a folder: the one that the folder has now. The one that a
// history gave counts only when the folder and the one of its project are gone: Git also takes files for a
// repository that came with a download, and then the agent writes down the address in them.
func (u *Update) remote(folder, address string, keep keeps) error {
	if keep == nothing {
		return nil
	}
	stored, err := u.q.ProjectOf(u.ctx, *u.source.Repository)
	if err != nil || stored == nil {
		return err
	}
	// What was done in a deleted folder stays in its project, also when another repository is there now.
	project, there := u.folders.projectOf(folder)
	if there && repositoryID(project) != *stored {
		return nil
	}
	remote := u.folders.remoteOf(folder)
	if gone, err := u.areGone(folder, *stored); err != nil {
		return err
	} else if gone {
		remote = remoteID(address)
	}
	if remote == "" {
		return nil
	}
	added, err := u.q.AddRemote(u.ctx, codingsqlite.AddRemoteParams{Remote: &remote, ID: *stored})
	u.addressed = u.addressed || added > 0
	return err
}

// areGone reports whether a folder and the one of its project are not there any more.
func (u *Update) areGone(folder, project string) (bool, error) {
	if !u.folders.isGone(folder) {
		return false, nil
	}
	if repositoryID(folder) == project {
		return true, nil
	}
	row, err := u.q.GetFolder(u.ctx, project)
	if errors.Is(err, sql.ErrNoRows) || err == nil && row.Path == nil {
		return false, nil
	}
	return err == nil && u.folders.isGone(*row.Path), err
}

// linkProject stores the project of a folder, or that it has none. The project of a project is
// always itself, so the folders of one that became a part of another one go with it.
func linkProject(ctx context.Context, q *codingsqlite.Queries, id, project string, keep keeps) error {
	var of *string
	if project != "" {
		if err := storeRepository(ctx, q, project, keep); err != nil {
			return err
		}
		projectID := repositoryID(project)
		of = &projectID
		if err := q.SetProject(ctx, codingsqlite.SetProjectParams{ID: projectID, Project: of}); err != nil {
			return err
		}
	}
	return errors.Join(
		q.SetProject(ctx, codingsqlite.SetProjectParams{ID: id, Project: of}),
		q.MoveFolders(ctx, codingsqlite.MoveFoldersParams{Before: &id, Project: of}),
	)
}

// keeps is how much of a folder's path is stored: nothing when the user hides all text, and only
// the last part of an old one.
type keeps int

const (
	nothing keeps = iota
	onlyName
	all
)

func storeRepository(ctx context.Context, q *codingsqlite.Queries, folder string, keep keeps) error {
	temporary := flag(isTemporary(folder))
	row := codingsqlite.UpsertRepositoryParams{ID: repositoryID(folder), Temporary: &temporary}
	name := chatsName
	if chatsFolder(folder) != folder {
		name = path.Base(clean(agentlog.Branch, folder).text)
	}
	folder = clean(agentlog.Branch, folder).text
	if keep >= onlyName {
		row.Name = &name
	}
	if keep == all {
		row.Path = &folder
	}
	return q.UpsertRepository(ctx, row)
}

// FindProjects looks again at every folder that is still there: a folder becomes a repository
// after its first sessions, and the rows of an older schema have no answer yet. A folder that was
// deleted can come back as another repository, and what was done in the old one stays there.
//
// old has folders whose path is only in the history files any more, by their id. It does not come back
// into the store.
func (db *DB) FindProjects(ctx context.Context, old map[string]string) error {
	if err := db.findProjects(ctx, old); err != nil {
		return err
	}
	return db.joinCopies(ctx)
}

func (db *DB) findProjects(ctx context.Context, old map[string]string) error {
	rows, err := db.q.ListFolders(ctx)
	if err != nil {
		return fmt.Errorf("read the folders: %w", err)
	}
	for id, folder := range old {
		row, err := db.q.GetFolder(ctx, id)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.Path != nil {
			continue
		}
		if err != nil {
			return fmt.Errorf("read an old folder: %w", err)
		}
		row.Path = &folder
		rows = append(rows, row)
	}
	var projects []string
	for _, row := range rows {
		if project, there := db.folders.projectOf(deref(row.Path)); there && project != "" {
			projects = append(projects, project)
		}
	}
	db.folders.learnNames(projects, sameFolder)
	former, err := db.q.ListFormerFolders(ctx)
	if err != nil {
		return fmt.Errorf("read the folders of the projects: %w", err)
	}
	hasOthers := map[string]bool{}
	for _, row := range former {
		hasOthers[deref(row.Project)] = true
	}
	addresses := map[string]string{}
	for _, row := range rows {
		folder := deref(row.Path)
		project, there := db.folders.projectOf(folder)
		id := repositoryID(project)
		// Of a bare repository only its worktrees say the address.
		if remote := db.folders.remoteOf(folder); there && remote != "" && (addresses[id] == "" || project == folder) {
			addresses[id] = remote
		}
	}
	found, remotes, temporary := map[string]string{}, map[string]string{}, map[string]int64{}
	for _, row := range rows {
		folder := deref(row.Path)
		if repositoryID(folder) != row.ID {
			continue // A path with a hidden secret in it is not the folder.
		}
		if is := flag(isTemporary(folder)); row.Temporary == nil || *row.Temporary != is {
			temporary[row.ID] = is
		}
		project, there := db.folders.projectOf(folder)
		changed := project == "" && row.Project != nil || project != "" && deref(row.Project) != repositoryID(project)
		if there && changed && db.folders.left(folder, deref(row.Project)) {
			found[row.ID] = project
		}
		if remote := addresses[row.ID]; remote != "" && remote != deref(row.Remote) ||
			remote == "" && row.Remote != nil && db.folders.lostAddress(folder, *row.Remote, hasOthers[row.ID]) {
			remotes[row.ID] = remote
		}
	}
	mains, err := db.mainsOfDeleted(ctx, rows)
	if err != nil {
		return err
	}
	maps.Copy(found, mains)
	for id, project := range found {
		// The project can be a part of another one now, or a deleted worktree too.
		for range len(found) {
			if next, ok := found[repositoryID(project)]; ok && next != project {
				project = next
			}
		}
		found[id] = project
	}
	if len(remotes)+len(temporary) > 0 {
		err := db.add(ctx, func(q *codingsqlite.Queries) error {
			for id, remote := range remotes {
				if err := q.SetRemote(ctx, codingsqlite.SetRemoteParams{Remote: orNull(remote), ID: id}); err != nil {
					return err
				}
			}
			for id, is := range temporary {
				if err := q.SetTemporary(ctx, codingsqlite.SetTemporaryParams{Temporary: &is, ID: id}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("store what is known about the repositories: %w", err)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return db.write(ctx, func(q *codingsqlite.Queries) error {
		settings, err := q.GetSettings(ctx)
		if err != nil || settings.HideText == 1 {
			return err
		}
		for id, project := range found {
			// The session can be deleted by now, or the path expired.
			row, err := q.GetFolder(ctx, id)
			if errors.Is(err, sql.ErrNoRows) || err == nil && row.Path == nil && old[id] == "" {
				continue
			}
			if err != nil {
				return err
			}
			keep := all
			if row.Path == nil {
				keep = onlyName
			}
			if err := linkProject(ctx, q, id, project, keep); err != nil {
				return fmt.Errorf("store the project of a folder: %w", err)
			}
		}
		return dropUnused(ctx, q)
	})
}

// dropUnused removes the folders without sessions.
func dropUnused(ctx context.Context, q *codingsqlite.Queries) error {
	return errors.Join(q.ClearUnusedRepositories(ctx), q.DeleteUnusedRepositories(ctx), q.DeleteUnusedAnswers(ctx))
}

func repositoryID(folder string) string {
	sum := sha256.Sum256([]byte(folder))
	return hex.EncodeToString(sum[:8])
}

func (u *Update) step(step *agentlog.Step) error {
	message, err := u.message(step.Message, step.Start)
	if err != nil {
		return err
	}
	var ended *int64
	if !step.End.IsZero() {
		us := step.End.UnixMicro()
		ended = &us
	}
	var cost *int64
	if step.Kind == agentlog.Answer {
		cost = price.Of(step)
	}
	return u.q.UpsertStep(u.ctx, codingsqlite.UpsertStepParams{
		Source: u.source.ID, Seq: step.Seq, Request: int64(step.Request), SourceID: step.SourceID,
		Kind: string(step.Kind), Name: step.Name, Message: message,
		StartedAt: step.Start.UnixMicro(), EndedAt: ended, Mark: orNull(string(step.Mark)), IsCommand: flag(step.Command),
		InputTokens: step.Tokens.Input, CacheWriteTokens: step.Tokens.CacheWrite,
		CacheReadTokens: step.Tokens.CacheRead, OutputTokens: step.Tokens.Output,
		StartedSubagent: orNull(step.StartedSubagent), Skill: orNull(maskName(step.Skill)),
		CacheWriteLongTokens: step.CacheWriteLong, Fast: flag(step.Fast), CostNanos: cost,
	})
}

func (u *Update) command(command *agentlog.Command, start time.Time) error {
	row := codingsqlite.UpsertCommandParams{
		Source: u.source.ID, Seq: command.Seq, ErrorClass: orNull(command.ErrorClass),
		CheckTool: orNull(command.CheckTool), CheckVerdict: orNull(command.CheckVerdict), FeedsPipe: flag(command.FeedsPipe),
		CheckByMain: flag(command.CheckByMain), RanNothing: flag(command.RanNothing),
		MainFailed: flag(command.MainFailed),
		ReadsOnly:  flag(command.ReadsOnly), CheckVersion: int64(command.CheckVersion),
	}
	if command.ExitCode != nil {
		code := int64(*command.ExitCode)
		row.ExitCode = &code
	}
	if !u.hide && (start.IsZero() || !start.Before(u.expired)) {
		row.Command = orNull(clean(agentlog.Input, command.Text).text)
		row.Evidence = orNull(clean(agentlog.StepTitle, command.Evidence).text)
		line := ParseCommand(command.Text)
		row.Normalized = orNull(line.Normalized())
		if main := line.Main(); main != nil {
			row.Program, row.Subcommand = orNull(main.Program), orNull(main.Subcommand)
		}
	}
	return u.q.UpsertCommand(u.ctx, row)
}

func (u *Update) request(request *agentlog.Request) error {
	message, err := u.message(request.CopyKey, request.Start)
	if err != nil {
		return err
	}
	if request.Answer != "" {
		if message, err = u.message(request.Answer, request.Start); err != nil {
			return err
		}
	}
	var firstSeq *int64
	if request.FirstSeq != 0 {
		firstSeq = &request.FirstSeq
	}
	return u.q.UpsertRequest(u.ctx, codingsqlite.UpsertRequestParams{
		Source: u.source.ID, Number: int64(request.Number), RecordID: request.RecordID, PromptID: orNull(request.PromptID),
		Typed: flag(request.Typed), Message: message, StartedAt: request.Start.UnixMicro(), EndedAt: request.End.UnixMicro(), FirstSeq: firstSeq,
	})
}

// extendRequests moves the end of the requests whose steps ended after the next one started.
func (u *Update) extendRequests(batch *agentlog.Batch) error {
	ends := make(map[int]time.Time, len(batch.Requests))
	for i := range batch.Requests {
		ends[batch.Requests[i].Number] = batch.Requests[i].End
	}
	for i := range batch.Steps {
		step := &batch.Steps[i]
		if step.Request == 0 || !step.End.After(ends[step.Request]) {
			continue
		}
		if err := u.q.ExtendRequest(u.ctx, codingsqlite.ExtendRequestParams{
			EndedAt: step.End.UnixMicro(), Source: u.source.ID, Number: int64(step.Request),
		}); err != nil {
			return err
		}
	}
	return nil
}

// dropRequest removes a request without steps, with its prompt.
func (u *Update) dropRequest(number int64) error {
	if err := u.removing(); err != nil {
		return err
	}
	message, err := u.q.DeleteRequest(u.ctx, codingsqlite.DeleteRequestParams{Source: u.source.ID, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	maps.DeleteFunc(u.messages, func(_ string, id int64) bool { return id == message })
	return errors.Join(u.q.DeleteMessage(u.ctx, message), u.q.DeleteText(u.ctx, codingsqlite.DeleteTextParams{
		Source: u.source.ID, Role: string(agentlog.Prompt), N: number,
	}))
}

// message returns the row of a message of this file, and adds it when it is new.
func (u *Update) message(key string, at time.Time) (int64, error) {
	if id, ok := u.messages[key]; ok {
		return id, nil
	}
	id, err := u.q.GetMessage(u.ctx, codingsqlite.GetMessageParams{Key: key, Source: u.source.ID})
	if errors.Is(err, sql.ErrNoRows) {
		us := at.UnixMicro()
		id, err = u.q.InsertMessage(u.ctx, codingsqlite.InsertMessageParams{
			Source: u.source.ID, Session: u.session.ID, Key: key, At: us,
		})
		if len(u.added) == 0 || us < u.addedFrom {
			u.addedFrom = us
		}
		u.added = append(u.added, key)
	}
	if err != nil {
		return 0, err
	}
	u.messages[key] = id
	return id, nil
}

func (u *Update) text(text *agentlog.Text) error {
	if text.Role == agentlog.StepTitle {
		return u.stepTitle(text)
	}
	key := codingsqlite.GetTextParams{Source: u.source.ID, Role: string(text.Role), N: text.N}
	row := codingsqlite.UpsertTextParams{
		Source: key.Source, Role: key.Role, N: key.N, At: text.At.UnixMicro(),
		State: "hidden", OriginalBytes: cmp.Or(text.Size, int64(len(text.Text))),
	}
	var old codingsqlite.Text
	if text.Append {
		var err error
		if old, err = u.q.GetText(u.ctx, key); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	if u.hide || text.At.Before(u.expired) {
		if !u.hide {
			row.State = "expired"
		}
		row.OriginalBytes += old.OriginalBytes
		return u.q.UpsertText(u.ctx, row)
	}
	var c cleanText
	if text.Append {
		c = cleanAnswer(text.Text)
	} else {
		c = clean(text.Role, text.Text)
	}
	if text.Size > 0 {
		c.originalBytes, c.cut = text.Size, true
	}
	if old.Text != nil {
		c = cleanText{text: *old.Text, originalBytes: old.OriginalBytes, cut: old.Cut == 1, masked: int(old.Masked)}.
			add(c, proseLimit)
	}
	row.State, row.Text, row.OriginalBytes = "stored", &c.text, c.originalBytes
	row.Cut, row.Masked = flag(c.cut), int64(c.masked)
	return u.q.UpsertText(u.ctx, row)
}

func (u *Update) stepTitle(text *agentlog.Text) error {
	row := codingsqlite.AddStepTitleParams{
		Source: u.source.ID, N: text.N, At: text.At.UnixMicro(), State: "hidden", OriginalBytes: int64(len(text.Text)),
	}
	if !u.hide && text.At.Before(u.expired) {
		row.State = "expired"
	}
	if !u.hide && !text.At.Before(u.expired) {
		c := clean(text.Role, text.Text)
		row.State, row.Text, row.OriginalBytes = "stored", &c.text, c.originalBytes
		row.Cut, row.Masked = flag(c.cut), int64(c.masked)
	}
	return u.q.AddStepTitle(u.ctx, row)
}

func orNull(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
