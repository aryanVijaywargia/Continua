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
	"os"
	"path/filepath"

	"github.com/aryanvijaywargia/continua/internal/atomicfile"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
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
