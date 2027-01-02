package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"
)

func TestNewServerApp_RejectsNonLoopbackBindWithoutAToken(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("HOST", "0.0.0.0")

	app := newServerApp(serveOptions{out: io.Discard})
	require.Error(t, app.Err())
	assert.Contains(t, app.Err().Error(), "HOST=0.0.0.0 is not a loopback address: set CONTINUA_AUTH_TOKEN")
}

// engineGoroutines returns the stacks of the goroutines that run engine code.
func engineGoroutines() []string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	var stacks []string
	for _, stack := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(stack, "github.com/aryanvijaywargia/continua/internal/engine/") {
			stacks = append(stacks, stack)
		}
	}
	return stacks
}

// With CONTINUA_AUTH_TOKEN set, serve may bind a non-loopback address, and every
// request but the health probe needs the token (#282).
func TestServeWithTokenRequiresBearer(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("HOST", "0.0.0.0")
	t.Setenv("CONTINUA_AUTH_TOKEN", "serve-token")

	var handler http.Handler
	app := newServerApp(serveOptions{out: io.Discard}, fx.Populate(&handler))
	require.NoError(t, app.Err())

	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/health", "").Code)
	assert.Equal(t, http.StatusUnauthorized, serveLoopbackRequest(handler, "/api/traces", "").Code)
	assert.Equal(t, http.StatusUnauthorized, serveLoopbackRequest(handler, "/api/traces", "wrong-token").Code)
	assert.Equal(t, http.StatusOK, serveLoopbackRequest(handler, "/api/traces", "serve-token").Code)
}

// continua with no subcommand runs serve, and both stop with an error when the data file
// cannot open.
func TestServeStopsOnABadDataFile(t *testing.T) {
	home := setSQLiteServeTestEnv(t)
	require.NoError(t, os.MkdirAll(home, 0o700))
	path := filepath.Join(home, "continua.db")
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("not a database "), 512), 0o600))

	for _, args := range [][]string{{}, {"serve"}} {
		t.Run(strings.Join(append([]string{"continua"}, args...), " "), func(t *testing.T) {
			cmd := newRootCmd()
			cmd.SetArgs(args)

			var err error
			fxLog := captureStderr(t, func() { err = cmd.Execute() })

			// main prints the returned error, so Fx must not print it too.
			require.Error(t, err)
			assert.ErrorContains(t, err, "file is not a database")
			assert.NotContains(t, fxLog, "file is not a database")
		})
	}
}

func TestServerURL(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		host string
		port string
		want string
	}{
		{host: "0.0.0.0", port: "8080", want: "http://localhost:8080"},
		{host: "::", port: "8080", want: "http://localhost:8080"},
		{host: "[::]", port: "8080", want: "http://localhost:8080"},
		{host: "127.0.0.1", port: "8080", want: "http://127.0.0.1:8080"},
		{host: "::1", port: "9000", want: "http://[::1]:9000"},
		{host: "[::1]", port: "9000", want: "http://[::1]:9000"},
		{host: "192.168.1.5", port: "80", want: "http://192.168.1.5:80"},
		{host: "nonexistent.invalid", port: "8080", want: "http://nonexistent.invalid:8080"},
	}

	for _, tc := range testCases {
		t.Run(tc.host, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, serverURL(tc.host, tc.port))
		})
	}
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	output := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		output <- string(b)
	}()

	stderr := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = stderr }()
	fn()
	require.NoError(t, w.Close())
	return <-output
}

// serveLoopbackRequest sends a GET to target with Host 127.0.0.1, and with the
// bearer token when token is not empty.
func serveLoopbackRequest(handler http.Handler, target, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
	req.Host = "127.0.0.1"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
