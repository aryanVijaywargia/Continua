package folder

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// text returns bytes that do not compress to nothing.
func text(size int) []byte {
	var data []byte
	for sum := sha256.Sum256(nil); len(data) < size; sum = sha256.Sum256(sum[:]) {
		data = append(data, sum[:]...)
	}
	return data[:size]
}

func writePacked(t *testing.T, data []byte) string {
	t.Helper()
	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "a.jsonl.zst")
	require.NoError(t, os.WriteFile(path, encoder.EncodeAll(data, nil), 0o600))
	return path
}

func TestOpen_Packed(t *testing.T) {
	t.Parallel()
	const size = 1 << 20
	data := text(size)
	f, err := Open(writePacked(t, data))
	require.NoError(t, err)
	defer f.Close()
	assert.True(t, f.Packed())
	part := make([]byte, 1000)
	readAt := func(offset int64, want []byte, wantErr error) {
		t.Helper()
		n, err := f.ReadAt(part, offset)
		require.ErrorIs(t, err, wantErr)
		assert.True(t, bytes.Equal(want, part[:n]))
	}
	readAt(0, data[:1000], nil)
	readAt(500_000, data[500_000:501_000], nil)
	readAt(100_000, data[100_000:101_000], nil)
	f.Release(400_000)
	readAt(400_000, data[400_000:401_000], nil)
	readAt(3_000, data[3_000:4_000], nil)
	_, err = f.ReadAt(part, 399_999)
	require.Error(t, err, "it was released")
	readAt(size-10, data[size-10:], io.EOF)
	readAt(size, nil, io.EOF)
	readAt(size+5000, nil, io.EOF)
}

// What is released before it is read never fills the memory.
func TestOpen_PackedReleasesAhead(t *testing.T) {
	t.Parallel()
	const size = 8 << 20
	data := text(size)
	f, err := Open(writePacked(t, data))
	require.NoError(t, err)
	defer f.Close()
	f.Release(size - 100)
	part := make([]byte, 100)
	_, err = f.ReadAt(part, size-100)
	require.NoError(t, err)
	assert.Equal(t, data[size-100:], part)
	assert.Less(t, cap(f.(*packed).data), 1<<20)
}

func TestOpen_BrokenFiles(t *testing.T) {
	t.Parallel()
	path := writePacked(t, text(300_000))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for name, broken := range map[string][]byte{"cut": data[:len(data)/2], "no format": []byte("plain text"), "changed": bytes.Replace(data, data[1000:1100], make([]byte, 100), 1)} {
		require.NoError(t, os.WriteFile(path, broken, 0o600))
		f, err := Open(path)
		require.NoError(t, err)
		_, err = f.ReadAt(make([]byte, 300_000), 0)
		require.Error(t, err, name)
		require.NotErrorIs(t, err, io.EOF, name)
		require.NoError(t, f.Close())
	}
	_, err = Open(filepath.Join(t.TempDir(), "none.zst"))
	require.ErrorIs(t, err, os.ErrNotExist)
}
