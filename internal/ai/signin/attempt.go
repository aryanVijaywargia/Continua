package signin

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

var (
	// ErrCancelled is the end of an attempt that the user stopped or started again.
	ErrCancelled = errors.New("the sign-in was cancelled")
	// ErrDenied is the end of an attempt that the user refused at the provider.
	ErrDenied = errors.New("the sign-in was refused at the provider")

	errTimedOut = errors.New("the sign-in took longer than 10 minutes: start it again")
)

const (
	// attemptTimeout is how long an attempt waits for the user, and how long the code of a
	// provider can be used.
	attemptTimeout = 10 * time.Minute
	// pageTimeout is how long the listener stays for the browser to load the last page.
	pageTimeout = 5 * time.Second
	donePath    = "/done"
)

// Attempt is one try to sign in. It listens on the loopback address for the browser to come
// back from the provider, and closes that listener when it ends.
type Attempt struct {
	// URL is the page of the provider that the browser must open. It holds no token.
	URL string

	cancel context.CancelCauseFunc
	// finished closes when err is set, and closed when the listener is gone too.
	finished, closed chan struct{}
	err              error
}

// flow is what differs between two providers.
type flow struct {
	// host and path are of the redirect URI. host is a name of the loopback address.
	host, path string
	// state is what the provider sends back to show that it answers this attempt.
	state string
	// authorizeURL returns the page of the provider for the redirect URI.
	authorizeURL func(redirect string) string
	// finish turns the provider's answer into a stored sign-in.
	finish func(ctx context.Context, redirect string, answer url.Values) error
	// abandon gives back what a finish that failed got from the provider. It runs last, when
	// nobody waits for the attempt. It can be nil.
	abandon func()
}

func startAttempt(f *flow) (*Attempt, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the sign-in: %w", err)
	}
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	host := net.JoinHostPort(f.host, port)
	redirect := "http://" + host + f.path
	ctx, stop := context.WithTimeoutCause(context.Background(), attemptTimeout, errTimedOut)
	ctx, cancel := context.WithCancelCause(ctx)
	a := &Attempt{URL: f.authorizeURL(redirect), cancel: cancel, finished: make(chan struct{}), closed: make(chan struct{})}
	// Ends when the browser came back, at Cancel, or at the timeout.
	go func() {
		defer stop()
		defer cancel(nil)
		a.run(ctx, listener, f, host, redirect)
		if a.err != nil && f.abandon != nil {
			f.abandon()
		}
	}()
	return a, nil
}

// Cancel ends the attempt, and returns when its listener is closed.
func (a *Attempt) Cancel() {
	a.cancel(ErrCancelled)
	<-a.closed
}

// Result reports whether the attempt has ended, and with which error. It does not wait.
func (a *Attempt) Result() (ended bool, err error) {
	select {
	case <-a.finished:
		return true, a.err
	default:
		return false, nil
	}
}

func (a *Attempt) run(ctx context.Context, listener net.Listener, f *flow, host, redirect string) {
	defer close(a.closed)
	answers := make(chan url.Values, 1)
	shown := make(chan struct{})
	server := &http.Server{Handler: a.pages(f, host, answers, shown), ReadHeaderTimeout: pageTimeout}
	// Ends with server.Close.
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("the listener of a sign-in failed", "err", err)
		}
	}()

	select {
	case answer := <-answers:
		a.err = f.finish(ctx, redirect, answer)
		if ctx.Err() != nil && a.err != nil {
			a.err = context.Cause(ctx)
		}
	case <-ctx.Done():
		a.err = context.Cause(ctx)
	}
	close(a.finished)

	select {
	case <-shown:
	case <-ctx.Done():
	case <-time.After(pageTimeout):
	}
	// A browser can hold a connection open that it never used, which Shutdown waits for. Cancel
	// ends that wait, and Close then ends the connection.
	drain, stop := context.WithTimeout(ctx, pageTimeout)
	defer stop()
	if server.Shutdown(drain) != nil {
		if err := server.Close(); err != nil {
			slog.Warn("close the listener of a sign-in", "err", err)
		}
	}
}

// pages serves the redirect URI and the page after it. The first request with the state of the
// attempt is the answer; every other one is refused and changes nothing. The browser leaves the
// redirect URI at once, because that address holds the code.
func (a *Attempt) pages(f *flow, host string, answers chan<- url.Values, shown chan struct{}) http.Handler {
	var answered atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+f.path, func(w http.ResponseWriter, r *http.Request) {
		answer := r.URL.Query()
		if r.Host != host || subtle.ConstantTimeCompare([]byte(answer.Get("state")), []byte(f.state)) != 1 ||
			!answered.CompareAndSwap(false, true) {
			writePage(w, http.StatusBadRequest, "This is not the sign-in that Continua waits for", "Go back to Continua and start again.")
			return
		}
		answers <- answer
		http.Redirect(w, r, donePath, http.StatusSeeOther)
	})
	closeShown := sync.OnceFunc(func() { close(shown) })
	mux.HandleFunc("GET "+donePath, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || !answered.Load() {
			http.NotFound(w, r)
			return
		}
		defer closeShown()
		select {
		case <-a.finished:
		case <-r.Context().Done():
			return
		}
		if a.err != nil {
			writePage(w, http.StatusOK, "The sign-in did not finish", "Go back to Continua to see why. You can close this tab.")
			return
		}
		writePage(w, http.StatusOK, "You are signed in", "Go back to Continua. You can close this tab.")
	})
	return mux
}

// writePage writes a page of fixed text. It has no script and names no other address.
func writePage(w http.ResponseWriter, status int, title, text string) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<meta name="color-scheme" content="light dark"><title>%[1]s</title>
<body style="font:16px/1.5 system-ui;max-width:32rem;margin:20vh auto;padding:0 1rem"><h1 style="font-size:1.25rem">%[1]s</h1><p>%[2]s</p></body></html>
`, title, text)
}
