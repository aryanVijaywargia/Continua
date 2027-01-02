package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/fx"

	"github.com/aryanvijaywargia/continua/internal/config"
)

// startServer starts the server with serve and returns its handler, and stop, which
// stops it. The server stops when the test ends.
func startServer(t *testing.T, serve serveOptions) (handler http.Handler, stop func()) {
	t.Helper()
	app := newServerApp(serve, fx.Populate(&handler))
	require.NoError(t, app.Err())
	require.NoError(t, app.Start(context.Background()))
	var once sync.Once
	stop = func() { once.Do(func() { require.NoError(t, app.Stop(context.Background())) }) }
	t.Cleanup(stop)
	return handler, stop
}

// runCommand runs continua with args and stdin in, and returns what it printed.
func runCommand(t *testing.T, in io.Reader, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(args)
	cmd.SetIn(in)
	cmd.SetOut(&out)
	err := cmd.Execute()
	return out.String(), err
}

var runningAt = regexp.MustCompile(`Continua is running at (http://127\.0\.0\.1:(\d+))\n`)

// requireRunningAt returns the URL and the port of the server's start line in out, and
// checks that the server answers there.
func requireRunningAt(t *testing.T, out string) (url string, port int) {
	t.Helper()
	match := runningAt.FindStringSubmatch(out)
	require.NotNil(t, match, out)
	port, err := strconv.Atoi(match[2])
	require.NoError(t, err)
	resp, err := http.Get(match[1] + "/api/health")
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return match[1], port
}

// --open opens the console at the URL that the server listens on, once it listens
// (#467).
func TestServeOpensTheBrowserAtTheRealURL(t *testing.T) {
	setSQLiteServeTestEnv(t)
	var out bytes.Buffer
	var opened []string
	startServer(t, serveOptions{out: &out, openBrowser: func(url string) error {
		opened = append(opened, url)
		return nil
	}})

	url, port := requireRunningAt(t, out.String())
	assert.NotZero(t, port, "PORT=0 takes a free port, and the URL names it")
	assert.Equal(t, []string{url}, opened)

	for _, args := range [][]string{{"serve", "--help"}, {"--help"}} {
		help, err := runCommand(t, nil, args...)
		require.NoError(t, err)
		assert.Contains(t, help, "--open", strings.Join(args, " "))
	}
}

// With 8080 taken and PORT not set, the server takes the next free port and prints its
// URL. With PORT set to a port that is taken, it fails (#467).
func TestServeTakesTheNextPortWhen8080IsTaken(t *testing.T) {
	setSQLiteServeTestEnv(t)
	t.Setenv("PORT", "")
	// A program other than this test may hold 8080: then it is taken too.
	if taken, err := net.Listen("tcp", "127.0.0.1:8080"); err == nil {
		other := &http.Server{Handler: http.NotFoundHandler(), ReadHeaderTimeout: time.Second}
		go func() { _ = other.Serve(taken) }()
		t.Cleanup(func() { assert.NoError(t, other.Close()) })
	}

	var out bytes.Buffer
	_, stop := startServer(t, serveOptions{out: &out})
	url, port := requireRunningAt(t, out.String())
	assert.Greater(t, port, 8080)
	assert.LessOrEqual(t, port, 8080+portFallbacks)
	assert.Regexp(t, `Port 8080 is not available \([^)]+\), so Continua listens on port `+strconv.Itoa(port)+
		`\. Point the SDK at it with CONTINUA_ENDPOINT=`+regexp.QuoteMeta(url)+`\.\n`, out.String())
	// Another Continua server on this machine may answer on 8080 or a port after it: doctor
	// lists each one, and does not claim that any uses this data folder (#665).
	doctorOut, err := runCommand(t, nil, "doctor")
	require.NoError(t, err, doctorOut)
	assert.Regexp(t, `Port:     127\.0\.0\.1:8080 is in use, so continua takes the next free port: `+
		`(a Continua server answers at|Continua servers answer at) (\S+, )*`+regexp.QuoteMeta(url)+
		`[ ,].*may use another data folder\)\n`, doctorOut)
	stop()

	t.Setenv("PORT", "8080")
	logs := captureDefaultLog(t)
	_, err = runCommand(t, nil, "serve")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "127.0.0.1:8080")
	assert.Contains(t, err.Error(), "set PORT to a free port, or unset it to take the first free port from 8080")
	assert.NotContains(t, logs.String(), "127.0.0.1:8080", "main prints the error, so Fx must not log it")
}

// Only a port that another socket holds makes the server take another port: any other
// listen error stops the start (#467).
func TestListenFallsBackOnlyWhenThePortIsTaken(t *testing.T) {
	// 192.0.2.1 is a documentation address, which no interface of this machine has.
	_, err := listen(io.Discard, &config.ServerConfig{Host: "192.0.2.1", Port: "8080"})
	require.Error(t, err)
	assert.False(t, portUnavailable(err), err.Error())
	assert.NotContains(t, err.Error(), "8081")
}

// An argument that names no subcommand is a usage error, and starts no server:
// continua serve 9000 must not start on 8080 (#639).
func TestServeRefusesArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{args: []string{"serve", "9000"}, want: `unknown command "9000" for "continua serve"`},
		{args: []string{"serve", "--open", "extra"}, want: `unknown command "extra" for "continua serve"`},
		{args: []string{"extra"}, want: `unknown command "extra" for "continua"`},
		{args: []string{"--open", "extra"}, want: `unknown command "extra" for "continua"`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			home := setSQLiteServeTestEnv(t)
			done := make(chan error, 1)
			go func() {
				_, err := runCommand(t, nil, tc.args...)
				done <- err
			}()
			select {
			case err := <-done:
				require.EqualError(t, err, tc.want)
			case <-time.After(10 * time.Second):
				t.Fatalf("continua %s started the server", strings.Join(tc.args, " "))
			}
			assert.NoDirExists(t, home, "the server must not start")
		})
	}
}

// continua --version and -v print the line that continua version prints (#639).
func TestVersionFlagPrintsTheVersionLine(t *testing.T) {
	built := [3]string{version, commit, date}
	version, commit, date = "1.2.3-test", "abc123", "2026-12-15"
	t.Cleanup(func() { version, commit, date = built[0], built[1], built[2] })

	for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
		out, err := runCommand(t, nil, args...)
		require.NoError(t, err)
		assert.Equal(t, "continua 1.2.3-test (commit: abc123, built: 2026-12-15)\n", out, args)
	}
	_, err := runCommand(t, nil, "version", "extra")
	require.EqualError(t, err, `unknown command "extra" for "continua version"`)
}
