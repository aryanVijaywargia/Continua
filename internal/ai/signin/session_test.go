package signin_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/signin"
	"github.com/aryanvijaywargia/continua/internal/ai/signin/signintest"
)

// sealKeys is a keychain in memory. err is what every call returns, unless it is nil.
type sealKeys struct {
	mu   sync.Mutex
	keys map[string]string
	err  error
}

func (k *sealKeys) Get(name string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.keys[name], k.err
}

func (k *sealKeys) Set(_ context.Context, name, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err == nil {
		k.keys[name] = key
	}
	return k.err
}

func (k *sealKeys) Delete(_ context.Context, name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err == nil {
		delete(k.keys, name)
	}
	return k.err
}

func (k *sealKeys) fail(err error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.err = err
}

type world struct {
	*signin.Session
	server *signintest.Server
	keys   *sealKeys
	file   string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	server := signintest.New()
	t.Cleanup(server.Close)
	w := &world{server: server, keys: &sealKeys{keys: map[string]string{}}, file: filepath.Join(t.TempDir(), "home", "chatgpt.json")}
	w.Session = w.process()
	return w
}

// process returns another session over the same file, as another process has.
func (w *world) process() *signin.Session { return signin.NewSession(w.server.Hosts(), w.file, w.keys) }

// browse opens address as a browser does, and returns the last page.
func browse(t *testing.T, address string) (status int, page string) {
	t.Helper()
	resp, err := http.Get(address) //nolint:gosec // The address is of a server of this test.
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// result waits for the end of the attempt.
func result(t *testing.T, a *signin.Attempt) error {
	t.Helper()
	var ended bool
	var err error
	require.Eventually(t, func() bool { ended, err = a.Result(); return ended }, 10*time.Second, 5*time.Millisecond)
	return err
}

func (w *world) signIn(t *testing.T, decision signintest.Decision) error {
	t.Helper()
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	browse(t, w.server.Answer(attempt.URL, decision))
	return result(t, attempt)
}

func (w *world) state(t *testing.T) signin.State {
	t.Helper()
	account, err := w.Account()
	require.NoError(t, err)
	return account.State
}

func TestSignIn(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	assert.Equal(t, signin.SignedOut, w.state(t))
	_, err := w.Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)

	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	page, err := url.Parse(attempt.URL)
	require.NoError(t, err)
	query := page.Query()
	assert.Equal(t, "dynamic_agent_client", query.Get("client_id"))
	assert.Equal(t, "Continua", query.Get("agent_name_hint"))
	assert.Regexp(t, `^urn:uuid:[0-9a-f-]{36}$`, query.Get("ext_agent_host_id"))
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+/auth/callback$`, query.Get("redirect_uri"))
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Contains(t, strings.Fields(query.Get("scope")), "chatgpt.tokens.use.direct")
	assert.False(t, query.Has("prompt"))

	status, shown := browse(t, w.server.Answer(attempt.URL, signintest.Allow))
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, shown, "You are signed in")
	require.NoError(t, result(t, attempt))
	account, err := w.Account()
	require.NoError(t, err)
	assert.Equal(t, signin.Account{State: signin.SignedIn, Email: "dev@example.com", Registered: true}, account)
	token, err := w.Token(t.Context())
	require.NoError(t, err)

	stored, err := os.ReadFile(w.file)
	require.NoError(t, err)
	assert.Contains(t, w.server.Secrets(), token)
	for _, secret := range w.server.Secrets() {
		assert.NotContains(t, string(stored)+shown, secret)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(w.file)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	attempt.Cancel()
	_, err = http.Get(query.Get("redirect_uri"))
	assert.Error(t, err, "the listener is closed")
}

// A second sign-in uses the client ID of the first one, and only its account.
func TestSignInAgain(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	w.server.Revoke()
	w.server.ExpiresIn = time.Second
	old, err := w.Token(t.Context())
	require.NoError(t, err)
	_, err = w.Renew(t.Context(), old)
	require.ErrorIs(t, err, signin.ErrNoSession)
	account, err := w.Account()
	require.NoError(t, err)
	assert.Equal(t, signin.Account{State: signin.Expired, Email: "dev@example.com", Message: "Your ChatGPT sign-in ended. Sign in again.", Registered: true}, account)

	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	assert.Contains(t, attempt.URL, "client_id=oaiapp_")
	attempt.Cancel()
	w.server.Subject = "user-2"
	require.ErrorContains(t, w.signIn(t, signintest.Allow), "another ChatGPT account")
	assert.Equal(t, signin.Expired, w.state(t))
	w.server.Subject = "user-1"
	require.NoError(t, w.signIn(t, signintest.Allow))
	assert.Equal(t, signin.SignedIn, w.state(t))
	_, err = w.Start(t.Context(), true)
	require.ErrorIs(t, err, signin.ErrSignedIn)
}

// OpenAI registers a client for one account, so another one needs a new registration.
func TestSignInWithAnotherAccount(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	_, err := w.SignOut(t.Context())
	require.NoError(t, err)
	account, err := w.Account()
	require.NoError(t, err)
	assert.Equal(t, signin.Account{State: signin.SignedOut, Registered: true}, account)
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	assert.Contains(t, attempt.URL, "client_id=oaiapp_")
	attempt.Cancel()

	w.server.Subject, w.server.Email = "user-2", "two@example.com"
	attempt, err = w.Start(t.Context(), true)
	require.NoError(t, err)
	assert.Contains(t, attempt.URL, "client_id=dynamic_agent_client")
	browse(t, w.server.Answer(attempt.URL, signintest.Allow))
	require.NoError(t, result(t, attempt))
	account, err = w.Account()
	require.NoError(t, err)
	assert.Equal(t, "two@example.com", account.Email)
	_, err = w.Token(t.Context())
	require.NoError(t, err)
}

func TestSignInWithoutThePlan(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.AllowWithoutPlan))
	assert.Equal(t, signin.NoPlan, w.state(t))
	_, err := w.Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)

	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	assert.Contains(t, attempt.URL, "prompt=consent")
	attempt.Cancel()
	require.NoError(t, w.signIn(t, signintest.Allow))
	require.NoError(t, w.SetRefused(t.Context(), "Not eligible."))
	assert.Equal(t, signin.NoPlan, w.state(t))
	_, err = w.Token(t.Context())
	require.NoError(t, err, "the user can change the plan, so a request still asks")
	require.NoError(t, w.SetRefused(t.Context(), ""))
	assert.Equal(t, signin.SignedIn, w.state(t))
}

func TestSignInFails(t *testing.T) {
	t.Parallel()
	claim := func(name string, value any) func(*signintest.Server) {
		return func(s *signintest.Server) { s.Claims = func(claims map[string]any) { claims[name] = value } }
	}
	for name, tt := range map[string]struct {
		prepare func(*signintest.Server)
		change  func(answer url.Values)
		want    string
	}{
		"the user refuses":     {change: func(a url.Values) { a.Del("code"); a.Set("error", "access_denied") }, want: signin.ErrDenied.Error()},
		"another error":        {change: func(a url.Values) { a.Set("error", "<b>server</b>") }, want: "the provider ended the sign-in"},
		"no code":              {change: func(a url.Values) { a.Del("code") }, want: "no code"},
		"an expired code":      {change: func(a url.Values) { a.Set("code", "old") }, want: "invalid_grant"},
		"no registration":      {change: func(a url.Values) { a.Del("client_id") }, want: "registration"},
		"another issuer":       {prepare: claim("iss", "https://evil.example"), want: "another issuer"},
		"another client":       {prepare: claim("aud", "oaiapp_other"), want: "another client"},
		"another party":        {prepare: claim("azp", "oaiapp_other"), want: "another client"},
		"another nonce":        {prepare: claim("nonce", "other"), want: "another sign-in"},
		"an old ID token":      {prepare: claim("exp", time.Now().Add(-time.Minute).Unix()), want: "clock"},
		"an ID token too soon": {prepare: claim("iat", time.Now().Add(time.Minute).Unix()), want: "clock"},
		"no user":              {prepare: claim("sub", ""), want: "no user"},
		"other keys": {prepare: func(s *signintest.Server) {
			other := signintest.New()
			s.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/.well-known/jwks.json" {
					return false
				}
				defer other.Close()
				other.Config.Handler.ServeHTTP(w, r)
				return true
			}
		}, want: "signature"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			if tt.prepare != nil {
				tt.prepare(w.server)
			}
			attempt, err := w.Start(t.Context(), false)
			require.NoError(t, err)
			address, err := url.Parse(w.server.Answer(attempt.URL, signintest.Allow))
			require.NoError(t, err)
			answer := address.Query()
			if tt.change != nil {
				tt.change(answer)
			}
			address.RawQuery = answer.Encode()
			_, page := browse(t, address.String())
			assert.Contains(t, page, "did not finish")
			err = result(t, attempt)
			require.ErrorContains(t, err, tt.want)
			assert.NotContains(t, err.Error(), "<b>")
			for _, secret := range w.server.Secrets() {
				assert.NotContains(t, err.Error()+page, secret)
			}
			assert.Equal(t, signin.SignedOut, w.state(t))
		})
	}
}

// A request with another state, or for another host name, changes nothing: the attempt still
// waits for its own answer, and takes that only once.
func TestAttemptTakesOnlyItsOwnAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	good := w.server.Answer(attempt.URL, signintest.Allow)
	address, err := url.Parse(good)
	require.NoError(t, err)
	wrong := *address
	query := wrong.Query()
	query.Set("state", "guess")
	wrong.RawQuery = query.Encode()
	status, _ := browse(t, wrong.String())
	assert.Equal(t, http.StatusBadRequest, status)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, good, http.NoBody)
	require.NoError(t, err)
	req.Host = "evil.example"
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	status, _ = browse(t, "http://"+address.Host+"/done")
	assert.Equal(t, http.StatusNotFound, status)
	ended, _ := attempt.Result()
	assert.False(t, ended)

	// The browser stays on the page after the answer, so the listener is still there.
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err = noFollow.Get(good)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, "/done", resp.Header.Get("Location"))
	resp, err = noFollow.Get(good)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.NoError(t, result(t, attempt))
	attempt.Cancel()
}

func TestCancelledAttempt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	attempt.Cancel()
	ended, err := attempt.Result()
	assert.True(t, ended)
	require.ErrorIs(t, err, signin.ErrCancelled)
	_, err = http.Get(w.server.Answer(attempt.URL, signintest.Allow))
	assert.Error(t, err)
	assert.Equal(t, signin.SignedOut, w.state(t))
}

// A browser can open a connection ahead of time and send nothing on it.
func TestCancelWithAnUnusedConnection(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	page, err := url.Parse(attempt.URL)
	require.NoError(t, err)
	callback, err := url.Parse(page.Query().Get("redirect_uri"))
	require.NoError(t, err)
	conn, err := net.Dial("tcp", callback.Host)
	require.NoError(t, err)
	defer conn.Close()
	browse(t, "http://"+callback.Host+"/done") // The server has accepted conn before this one.
	start := time.Now()
	attempt.Cancel()
	assert.Less(t, time.Since(start), 2*time.Second)
}

// A sign-out in another process while the browser is at OpenAI wins, and the tokens that the
// attempt got do not stay alive at OpenAI.
func TestSignOutElsewhereDuringAnAttempt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	attempt, err := w.Start(t.Context(), false)
	require.NoError(t, err)
	_, err = w.process().SignOut(t.Context())
	require.NoError(t, err)
	browse(t, w.server.Answer(attempt.URL, signintest.Allow))
	require.ErrorContains(t, result(t, attempt), "another Continua changed")
	assert.Equal(t, signin.SignedOut, w.state(t))
	require.Eventually(t, func() bool { return w.server.Requests("POST /oauth/revoke") == 2 }, 10*time.Second, 5*time.Millisecond)
}

// Many calls in two processes share one renewal.
func TestRenewOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	w.server.ExpiresIn = time.Hour
	var got sync.Map
	var group sync.WaitGroup
	for _, session := range []*signin.Session{w.Session, w.process()} {
		for range 8 {
			group.Go(func() {
				token, err := session.Token(context.Background())
				assert.NoError(t, err)
				got.Store(token, true)
			})
		}
	}
	group.Wait()
	tokens := 0
	got.Range(func(any, any) bool { tokens++; return true })
	assert.Equal(t, 1, tokens)
	assert.Equal(t, 2, w.server.Requests("POST /api/accounts/oauth/token"), "the sign-in and one renewal")
	assert.Equal(t, signin.SignedIn, w.state(t))
}

// A run that the user stops while OpenAI answers a renewal still stores the new tokens.
func TestRenewSurvivesACancelledCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	ctx, cancel := context.WithCancel(t.Context())
	w.server.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/accounts/oauth/token" {
			cancel()
		}
		return false
	}
	w.server.ExpiresIn = time.Hour
	_, err := w.Token(ctx)
	require.NoError(t, err)
	_, err = w.process().Token(t.Context())
	require.NoError(t, err)
}

// A renewal that fails for now keeps the sign-in, and the next one goes on. It is no reason for
// a later end.
func TestRenewFailsForNow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	down := true
	w.server.Intercept = func(rw http.ResponseWriter, _ *http.Request) bool {
		if down {
			http.Error(rw, "try later", http.StatusServiceUnavailable)
		}
		return down
	}
	_, err := w.Token(t.Context())
	require.ErrorContains(t, err, "503")
	require.NotErrorIs(t, err, signin.ErrNoSession)
	assert.Equal(t, signin.SignedIn, w.state(t))
	down = false
	_, err = w.Token(t.Context())
	require.NoError(t, err)

	down = true
	_, err = w.Token(t.Context())
	require.ErrorContains(t, err, "503")
	down = false
	w.server.Revoke()
	_, err = w.Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)
	assert.NotContains(t, err.Error(), "interrupted")
}

// When the answer of a renewal gets lost, only another try with the same refresh token shows
// whether OpenAI has replaced it.
func TestRenewAfterALostAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	lost := false
	w.server.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if lost || r.URL.Path != "/api/accounts/oauth/token" {
			return false
		}
		lost = true
		w.server.Config.Handler.ServeHTTP(httptest.NewRecorder(), r)
		panic(http.ErrAbortHandler)
	}
	_, err := w.Token(t.Context())
	require.Error(t, err)
	require.NotErrorIs(t, err, signin.ErrNoSession)
	assert.Equal(t, signin.SignedIn, w.state(t))
	_, err = w.Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)
	assert.ErrorContains(t, err, "was interrupted")
	assert.Equal(t, signin.Expired, w.state(t))
}

// OpenAI does not say that an answer always has expires_in. The new refresh token counts more.
func TestRenewWithoutAnExpiry(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	w.server.ExpiresIn = 0
	token, err := w.Token(t.Context())
	require.NoError(t, err)
	again, err := w.Token(t.Context())
	require.NoError(t, err)
	assert.Equal(t, token, again)
}

// A file that is cut short is an ended sign-in, which a new one or a sign-out replaces.
func TestDamagedFile(t *testing.T) {
	t.Parallel()
	for name, replace := range map[string]func(*testing.T, *world) signin.State{
		"sign in": func(t *testing.T, w *world) signin.State {
			require.NoError(t, w.signIn(t, signintest.Allow))
			return signin.SignedIn
		},
		"sign out": func(t *testing.T, w *world) signin.State {
			revoked, err := w.SignOut(t.Context())
			require.NoError(t, err)
			assert.False(t, revoked, "nobody can revoke the tokens that were in the file")
			return signin.SignedOut
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			require.NoError(t, w.signIn(t, signintest.Allow))
			data, err := os.ReadFile(w.file)
			require.NoError(t, err)
			for _, left := range [][]byte{data[:len(data)/2], nil} {
				require.NoError(t, os.WriteFile(w.file, left, 0o600))
				account, err := w.Account()
				require.NoError(t, err)
				assert.Equal(t, signin.Expired, account.State)
				assert.Contains(t, account.Message, "damaged")
				_, err = w.Token(t.Context())
				require.ErrorIs(t, err, signin.ErrNoSession)
				want := replace(t, w)
				assert.Equal(t, want, w.state(t))
			}
		})
	}
}

// A process that stops after OpenAI replaced the tokens and before it stored them loses the
// sign-in. The user learns why.
func TestRenewAfterACrash(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	var marked []byte
	w.server.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if marked == nil && r.URL.Path == "/api/accounts/oauth/token" {
			var err error
			marked, err = os.ReadFile(w.file)
			assert.NoError(t, err)
		}
		return false
	}
	_, err := w.Token(t.Context())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(w.file, marked, 0o600)) // The file of the process that crashed.
	_, err = w.process().Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)
	assert.ErrorContains(t, err, "was interrupted")
	account, err := w.Account()
	require.NoError(t, err)
	assert.Equal(t, signin.Expired, account.State)
	assert.Contains(t, account.Message, "was interrupted")
}

// New tokens that the disk refuses stay in memory, and the next call stores them.
func TestRenewKeepsTokensThatTheDiskRefuses(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a directory that refuses new files")
	}
	w := newWorld(t)
	w.server.ExpiresIn = time.Second
	require.NoError(t, w.signIn(t, signintest.Allow))
	dir := filepath.Dir(w.file)
	t.Cleanup(func() { assert.NoError(t, os.Chmod(dir, 0o700)) })
	w.server.Intercept = func(http.ResponseWriter, *http.Request) bool {
		assert.NoError(t, os.Chmod(dir, 0o500))
		return false
	}
	w.server.ExpiresIn = time.Hour
	_, err := w.Token(t.Context())
	require.ErrorContains(t, err, "only in memory")
	for _, secret := range w.server.Secrets() {
		require.NotContains(t, err.Error(), secret)
	}
	w.server.Intercept = nil
	_, err = w.Token(t.Context())
	require.ErrorContains(t, err, "only in memory")

	require.NoError(t, os.Chmod(dir, 0o700))
	_, err = w.Token(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, w.server.Requests("POST /api/accounts/oauth/token"))
	_, err = w.process().Token(t.Context())
	require.NoError(t, err)
}

func TestSignOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	revoked, err := w.SignOut(t.Context())
	require.NoError(t, err)
	assert.True(t, revoked)
	assert.Zero(t, w.server.Requests("POST /oauth/revoke"))

	require.NoError(t, w.signIn(t, signintest.Allow))
	access, err := w.Token(t.Context())
	require.NoError(t, err)
	fails := 1
	w.server.Intercept = func(rw http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/oauth/revoke" && fails > 0 {
			fails--
			assert.Equal(t, signin.SignedIn, w.state(t), "the tokens stay until the end of the revocation")
			rw.WriteHeader(http.StatusBadGateway)
			return true
		}
		return false
	}
	revoked, err = w.SignOut(t.Context())
	require.NoError(t, err)
	assert.True(t, revoked)
	assert.Equal(t, 2, w.server.Requests("POST /oauth/revoke"))
	assert.Equal(t, signin.SignedOut, w.state(t))
	assert.Empty(t, w.keys.keys)
	_, err = w.Renew(t.Context(), access)
	require.ErrorIs(t, err, signin.ErrNoSession)
}

// The user closes the tab during the sign-out.
func TestSignOutSurvivesACancelledCall(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	ctx, cancel := context.WithCancel(t.Context())
	w.server.Intercept = func(http.ResponseWriter, *http.Request) bool {
		cancel()
		return false
	}
	revoked, err := w.SignOut(ctx)
	require.NoError(t, err)
	assert.True(t, revoked)
	assert.Equal(t, 1, w.server.Requests("POST /oauth/revoke"))
	assert.Equal(t, signin.SignedOut, w.state(t))
}

func TestSignOutWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	w.server.Intercept = func(rw http.ResponseWriter, _ *http.Request) bool {
		rw.WriteHeader(http.StatusBadGateway)
		return true
	}
	revoked, err := w.SignOut(t.Context())
	require.NoError(t, err)
	assert.False(t, revoked)
	assert.Equal(t, signin.SignedOut, w.state(t))
}

// A keychain that is locked now keeps the sign-in; a key that is gone ends it.
func TestSealKeyIsMissing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	require.NoError(t, w.signIn(t, signintest.Allow))
	locked := errors.New("the keychain is locked")
	w.keys.fail(locked)
	other := w.process()
	_, err := other.Token(t.Context())
	require.ErrorIs(t, err, locked)
	_, err = other.SignOut(t.Context())
	require.ErrorIs(t, err, locked)
	assert.Equal(t, signin.SignedIn, w.state(t))
	_, err = other.Start(t.Context(), false)
	require.ErrorIs(t, err, locked)

	w.keys.fail(nil)
	w.keys.mu.Lock()
	clear(w.keys.keys)
	w.keys.mu.Unlock()
	_, err = other.Token(t.Context())
	require.ErrorIs(t, err, signin.ErrNoSession)
	revoked, err := other.SignOut(t.Context())
	require.NoError(t, err)
	assert.False(t, revoked)
	assert.Equal(t, signin.SignedOut, w.state(t))
}

func TestStartOpenRouter(t *testing.T) {
	t.Parallel()
	server := signintest.New()
	t.Cleanup(server.Close)
	var stored string
	start := func() *signin.Attempt {
		attempt, err := signin.StartOpenRouter(server.Hosts(), func(_ context.Context, key string) error {
			stored = key
			return nil
		})
		require.NoError(t, err)
		return attempt
	}
	attempt := start()
	page, err := url.Parse(attempt.URL)
	require.NoError(t, err)
	assert.Regexp(t, `^http://localhost:\d+/callback$`, page.Query().Get("callback_url"))
	_, shown := browse(t, server.Answer(attempt.URL, signintest.Allow))
	require.NoError(t, result(t, attempt))
	assert.Contains(t, server.Secrets(), stored)
	assert.NotContains(t, shown, stored)

	stored = ""
	attempt = start()
	browse(t, server.Answer(attempt.URL, signintest.Deny))
	require.ErrorIs(t, result(t, attempt), signin.ErrDenied)
	assert.Empty(t, stored)
}
