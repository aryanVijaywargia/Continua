package supervisor

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/continua-ai/continua/internal/atomicfile"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// upstreamKeyFile is the key that seals the hashes of the upstreams, next to the SQLite file. The
// exact command of an MCP server can have a weak secret in it, and its plain SHA-256 lets anybody
// with a copy of the SQLite file test guesses of it.
const upstreamKeyFile = "engine-upstream.key"

// SealUpstream returns what the journal stores for the hash of an upstream: its HMAC with a key
// that is not in the SQLite file. Equal hashes stay equal. It starts the engine.
func (s *Supervisor) SealUpstream(ctx context.Context, hash string) (string, error) {
	if err := s.Start(ctx); err != nil {
		return "", err
	}
	return s.seal(hash), nil
}

func (s *Supervisor) seal(hash string) string {
	mac := hmac.New(sha256.New, s.upstreamKey)
	mac.Write([]byte(hash))
	return "hmac:" + hex.EncodeToString(mac.Sum(nil))
}

// sealOldUpstreams seals the hashes that an older continua stored as they came, and removes their
// bytes from the SQLite file and its WAL.
func (s *Supervisor) sealOldUpstreams(ctx context.Context) error {
	db := s.db.WriteDB() // it has one connection
	if _, err := db.ExecContext(ctx, "PRAGMA secure_delete=ON"); err != nil {
		return fmt.Errorf("set secure_delete: %w", err)
	}
	var sealed int
	err := s.journal.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) (err error) {
		sealed, err = tx.SealUpstreams(ctx, s.seal)
		return err
	})
	if _, off := db.ExecContext(ctx, "PRAGMA secure_delete=OFF"); err == nil && off != nil {
		err = fmt.Errorf("unset secure_delete: %w", off)
	}
	if err != nil || sealed == 0 {
		return err
	}
	var busy, pages, moved int
	if err := db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved); err != nil || busy != 0 {
		// Another process reads the file. A later checkpoint overwrites the old hashes.
		slog.WarnContext(ctx, "engine_old_upstream_hashes_in_wal", "busy", busy, "error", err)
	}
	return nil
}

// readUpstreamKey returns the key, and makes one when there is none. Only the owner of the engine
// calls it. When somebody deletes the file, a run from before finds no executor for its undo.
func readUpstreamKey(db *sqlite.Store) ([]byte, error) {
	file, err := db.Path()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(file), upstreamKeyFile)
	text, err := os.ReadFile(path)
	if err == nil {
		key, err := hex.DecodeString(string(text))
		if err != nil || len(key) != sha256.Size {
			return nil, fmt.Errorf("%s is damaged: delete it, and Continua makes a new one", path)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the key for the upstream hashes: %w", err)
	}
	key := make([]byte, sha256.Size)
	_, _ = rand.Read(key) // it never fails
	if err := atomicfile.Write(path, []byte(hex.EncodeToString(key))); err != nil {
		return nil, fmt.Errorf("store the key for the upstream hashes: %w", err)
	}
	return key, nil
}
