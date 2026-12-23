package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// DeleteSession deletes what is stored of a session and its subagents, also from the free
// pages of the file, and remembers that it is deleted: Import does not take it again. The
// messages that other sessions share with it count in one of those from now on. The history
// files stay.
func (db *DB) DeleteSession(ctx context.Context, id string) error {
	err := db.write(ctx, func(q *codingsqlite.Queries) error {
		session, err := q.GetSessionByPublicID(ctx, id)
		if err != nil {
			return notFound(err)
		}
		u := &Update{ctx: ctx, q: q, session: session}
		if err := u.removing(); err != nil {
			return err
		}
		u.affected = slices.DeleteFunc(u.affected, func(other int64) bool { return other == session.ID })
		now := time.Now().UnixMicro()
		if err := q.RememberDeletedFiles(ctx, codingsqlite.RememberDeletedFilesParams{DeletedAt: now, Session: session.ID}); err != nil {
			return err
		}
		if err := q.ClearSummariesOfSession(ctx, session.ID); err != nil {
			return err
		}
		if err := q.DeleteSession(ctx, session.ID); err != nil {
			return err
		}
		if len(u.affected) > 0 {
			if err := u.setOwners(unique(u.affected)); err != nil {
				return err
			}
		}
		if err := errors.Join(dropUnused(ctx, q), q.DeleteUnusedCheckups(ctx)); err != nil {
			return err
		}
		if err := q.RememberDeleted(ctx, codingsqlite.RememberDeletedParams{
			MainKey: session.MainKey, DeletedAt: now,
		}); err != nil {
			return err
		}
		return q.NoteRemoval(ctx)
	})
	if err != nil {
		return fmt.Errorf("delete the session %s: %w", id, err)
	}
	db.found.forget()
	// Copies can have been joined with this project, which can be gone now.
	return errors.Join(db.joinCopies(ctx), db.finishRemoval(ctx))
}

// Deleted has the MainKey of each session that the user deleted, and the Key of each of its
// files. The value is false for a main file that was not there: only its subagents are deleted.
type Deleted map[string]bool

// Deleted returns what the user deleted, so the reader can leave it out.
func (db *DB) Deleted(ctx context.Context) (Deleted, error) {
	rows, err := db.q.ListDeleted(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the deleted sessions: %w", err)
	}
	deleted := make(Deleted, len(rows))
	for _, row := range rows {
		deleted[row.MainKey] = row.OnlySubagents == 0
	}
	return deleted, nil
}

// Has reports whether a file belongs to what the user deleted.
func (d Deleted) Has(source *agentlog.Source) bool {
	_, isOfDeleted := d[source.MainKey]
	return isOfDeleted || d.hasThread(source)
}

// hasThread reports whether the user deleted the file itself, or one that it is below.
func (d Deleted) hasThread(source *agentlog.Source) bool {
	return d[source.Key] || d[source.MainKey] || slices.ContainsFunc(source.Parents, func(parent string) bool { return d[parent] })
}

// rememberDeleted adds the files that are left out because of their session or a parent: later
// the history can say that they belong to another session. What is stored of them goes, because
// the history can say only after the import of a file which subagent it is from.
//
// A main file that was not there is no parent that the user deleted. When it goes away again,
// its subagents seem to be of the deleted session, so one that is stored in another session
// stays.
func (db *DB) rememberDeleted(ctx context.Context, deleted Deleted, files []agentlog.Source) error {
	if len(files) == 0 {
		return nil
	}
	err := db.write(ctx, func(q *codingsqlite.Queries) error {
		now := time.Now().UnixMicro()
		for i := range files {
			key := files[i].Key
			if !deleted.hasThread(&files[i]) {
				main, err := q.GetMainKeyOfFile(ctx, key)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				} else if err == nil && main != files[i].MainKey {
					continue
				}
			}
			if err := q.RememberDeletedFile(ctx, codingsqlite.RememberDeletedFileParams{MainKey: key, DeletedAt: now}); err != nil {
				return err
			}
			if err := removeFile(ctx, q, key); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("remember the files of deleted sessions: %w", err)
	}
	return db.finishRemoval(ctx)
}

// removeFile removes what is stored of a file, if anything, and its session when that has no
// other file.
func removeFile(ctx context.Context, q *codingsqlite.Queries, key string) error {
	source, err := q.GetSource(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	session, err := q.GetSession(ctx, source.Session)
	if err != nil {
		return err
	}
	u := &Update{ctx: ctx, q: q, session: session, source: source}
	if err := u.leave(); err != nil {
		return err
	}
	if len(u.affected) > 0 {
		if err := u.setOwners(unique(u.affected)); err != nil {
			return err
		}
	}
	return errors.Join(dropUnused(ctx, q), q.NoteRemoval(ctx))
}

// expiry returns the time before which text is too old, or zero to keep all of it.
func expiry(keepTextDays int64, now time.Time) time.Time {
	if keepTextDays == 0 {
		return time.Time{}
	}
	return now.AddDate(0, 0, -int(keepTextDays))
}

// ExpireText removes the text that is older than the setting keep_text_days, also from the
// free pages of the file. The numbers stay.
func (db *DB) ExpireText(ctx context.Context) error {
	// Mostly nothing is too old, and then what was found stays. NoteRemoval says when it is not so.
	if err := db.add(ctx, func(q *codingsqlite.Queries) error { return expireText(ctx, q, time.Now()) }); err != nil {
		return fmt.Errorf("remove the old text: %w", err)
	}
	return db.finishRemoval(ctx)
}

func expireText(ctx context.Context, q *codingsqlite.Queries, now time.Time) error {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return err
	}
	before := expiry(settings.KeepTextDays, now)
	if before.IsZero() {
		return nil
	}
	removed := int64(0)
	for _, expire := range []func(context.Context, int64) (int64, error){
		q.ExpireTexts, q.ExpireCommands, q.ExpireSummaries, q.ExpireRepositories,
	} {
		rows, err := expire(ctx, before.UnixMicro())
		if err != nil {
			return err
		}
		removed += rows
	}
	if removed == 0 {
		return nil
	}
	return q.NoteRemoval(ctx)
}
