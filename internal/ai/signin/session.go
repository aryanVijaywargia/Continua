package signin

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/atomicfile"
	"github.com/aryanvijaywargia/continua/internal/filelock"
)

const (
	// appName is the name of the app that the user sees at the provider.
	appName = "Continua"
	// firstClientID asks OpenAI to register Continua for this user. The callback then has the
	// client ID to use from there on.
	firstClientID = "dynamic_agent_client"
	// planScope is the permission to use the plan of the account.
	planScope  = "chatgpt.tokens.use.direct"
	scopes     = "openid profile email offline_access resource.invoke " + planScope
	resource   = "https://api.openai.com/v1"
	expiryRoom = 2 * time.Minute
	// lockTimeout is longer than a renewal by another process.
	lockTimeout = requestTimeout + 10*time.Second
	// revokeTimeout bounds the revocation, which runs under the lock, with its retries.
	revokeTimeout = 15 * time.Second
	// usualExpiry is how long OpenAI says that an access token is valid.
	usualExpiry = time.Hour
	// damaged is the Ended of a file that holds no record.
	damaged = "The file with your ChatGPT sign-in is damaged, so the sign-in ended. Sign in again."
)

// ErrNoSession is the error of a call that needs a sign-in when there is none to use: the user
// never signed in, signed out, or has to sign in again.
var ErrNoSession = errors.New("sign in with ChatGPT in the AI settings")

// ErrSignedIn is the error of a sign-in with another account while there are tokens of one.
var ErrSignedIn = errors.New("sign out before you sign in with another ChatGPT account")

// State is where a sign-in stands.
type State string

const (
	SignedOut State = "signed_out"
	SignedIn  State = "signed_in"
	// Expired is a sign-in that OpenAI no longer accepts.
	Expired State = "expired"
	// NoPlan is a sign-in whose account or permissions do not let Continua use a plan.
	NoPlan State = "no_plan"
)

// Account is the state of the sign-in, for the user to see.
type Account struct {
	State State
	Email string
	// Message says why the state is Expired or NoPlan.
	Message string
	// Registered reports that Continua has a client ID for the account that signed in last. The
	// next sign-in is for that account, unless it asks for another one.
	Registered bool
}

// SealKeys holds the key that seals the tokens, in the OS keychain where there is one.
type SealKeys interface {
	// Get returns "" when there is no key called name.
	Get(name string) (string, error)
	Set(ctx context.Context, name, key string) error
	Delete(ctx context.Context, name string) error
}

// Session is the ChatGPT sign-in of one CONTINUA_HOME. Every process with this directory
// shares it.
//
// The tokens are in a file, sealed with a key from SealKeys: together they are too long for an
// entry in the keychain of macOS or Windows, and a renewal then never writes to the keychain.
// OpenAI replaces a refresh token at each use, so all that changes the file holds a lock on it,
// and reads it again under the lock.
type Session struct {
	hosts Hosts
	file  string
	keys  SealKeys

	mu sync.Mutex
	// sealKey is the key that opened the file last.
	sealKey string
	// unsaved is a renewal that is not in the file yet, because the disk refused it.
	unsaved *renewal
}

// NewSession returns the session that file holds. It reads nothing.
func NewSession(hosts Hosts, file string, keys SealKeys) *Session {
	return &Session{hosts: hosts, file: file, keys: keys}
}

// record is the content of the file. Only Sealed is secret.
type record struct {
	// HostID names this installation to OpenAI, and the key in SealKeys. It is random.
	HostID string `json:"host_id"`
	// Epoch counts the sign-ins and sign-outs, so that an attempt sees one of another process.
	Epoch int `json:"epoch,omitempty"`
	// ClientID, Subject and Scope stay after the tokens end and after a sign-out: OpenAI
	// registers Continua once for each account, and wants the same client ID again. Another
	// account needs a registration of its own, which takes the place of this one.
	ClientID  string    `json:"client_id,omitempty"`
	Subject   string    `json:"subject,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	Email     string    `json:"email,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	// Sealed holds the tokens. It is empty when they have ended, for the reason Ended.
	Sealed []byte `json:"sealed,omitempty"`
	Ended  string `json:"ended,omitempty"`
	// Refused is OpenAI's reason to refuse the plan of the account.
	Refused string `json:"refused,omitempty"`
	// Renewing marks a renewal whose answer did not come: Continua stopped, or the connection
	// broke. OpenAI may have replaced the tokens that the file holds, and only another try with
	// the same refresh token shows it: OpenAI then refuses that one.
	Renewing bool `json:"renewing,omitempty"`
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

// renewal is a record that takes the place of the one with the tokens in replaces. key seals
// its tokens: it is at hand before OpenAI gives them out.
type renewal struct {
	record   record
	tokens   tokens
	key      string
	replaces []byte
}

type tokenResponse struct {
	tokens
	IDToken   string `json:"id_token"`
	ExpiresIn int64  `json:"expires_in"`
	Scope     string `json:"scope"`
}

// isFresh reports that the access token stays valid while a request begins.
func (r *record) isFresh() bool { return time.Until(r.ExpiresAt) > expiryRoom }

func (r *record) hasPlanScope() bool { return slices.Contains(strings.Fields(r.Scope), planScope) }

// Account returns the state of the sign-in. It reads only the file.
func (s *Session) Account() (Account, error) {
	rec, err := s.read()
	if err != nil {
		return Account{}, err
	}
	account := Account{State: SignedIn, Email: rec.Email, Registered: rec.ClientID != ""}
	switch {
	case rec.Ended != "":
		account.State, account.Message = Expired, rec.Ended
	case len(rec.Sealed) == 0:
		account.State = SignedOut
	case !rec.hasPlanScope():
		account.State = NoPlan
		account.Message = "You did not allow Continua to use your ChatGPT plan. Sign in again and allow it."
	case rec.Refused != "":
		account.State, account.Message = NoPlan, rec.Refused
	}
	return account, nil
}

// Start starts an attempt to sign in with ChatGPT: with the account of the last sign-in, or with
// any one when there was none or newAccount is set.
func (s *Session) Start(ctx context.Context, newAccount bool) (*Attempt, error) {
	rec, err := s.prepare(ctx)
	if err != nil {
		return nil, err
	}
	if newAccount {
		if len(rec.Sealed) > 0 {
			return nil, ErrSignedIn
		}
		rec.ClientID, rec.Subject = "", ""
	}
	var got grant
	state, nonce, verifier := randomText(), randomText(), randomText()
	return startAttempt(&flow{
		host: "127.0.0.1", path: "/auth/callback", state: state,
		authorizeURL: func(redirect string) string {
			query := url.Values{
				"client_id": {rec.ClientID}, "ext_agent_host_id": {rec.HostID}, "response_type": {"code"}, "redirect_uri": {redirect},
				"scope": {scopes}, "resource": {resource}, "state": {state}, "nonce": {nonce},
				"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"},
			}
			if rec.ClientID == "" {
				query.Set("client_id", firstClientID)
				query.Set("agent_name_hint", appName)
			} else if !rec.hasPlanScope() {
				query.Set("prompt", "consent")
			}
			return s.hosts.OpenAI + "/api/accounts/authorize?" + query.Encode()
		},
		finish: func(ctx context.Context, redirect string, answer url.Values) error {
			return s.finish(ctx, &rec, answer, nonce, url.Values{
				"grant_type": {"authorization_code"}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "resource": {resource},
			}, &got)
		},
		abandon: func() {
			if got.refresh != "" {
				s.revoke(context.Background(), got)
			}
		},
	})
}

// prepare makes sure of the host ID and of the key that seals the tokens, before the user
// starts at OpenAI.
func (s *Session) prepare(ctx context.Context) (record, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return record{}, err
	}
	defer unlock()
	rec, err := s.read()
	if err != nil {
		return record{}, err
	}
	if rec.HostID == "" {
		rec.HostID = "urn:uuid:" + uuid.NewString()
		if err := s.write(&rec); err != nil {
			return record{}, err
		}
	}
	key, err := s.keys.Get(rec.keyName())
	if err == nil && key == "" {
		key = randomText()
		err = s.keys.Set(ctx, rec.keyName(), key)
	}
	if err != nil {
		return record{}, fmt.Errorf("the key that seals the sign-in: %w", err)
	}
	return rec, nil
}

// grant is what OpenAI needs to revoke a sign-in.
type grant struct{ clientID, refresh string }

// finish exchanges the code in answer for the tokens and stores them. before is the record
// that the attempt began with, and exchange the rest of the token request. It sets got when
// OpenAI has given the tokens out.
func (s *Session) finish(ctx context.Context, before *record, answer url.Values, nonce string, exchange url.Values, got *grant) error {
	code, err := codeOf(answer)
	if err != nil {
		return err
	}
	clientID := before.ClientID
	switch issued := answer.Get("client_id"); {
	case clientID == "" && (issued == "" || issued == firstClientID):
		return errors.New("OpenAI did not finish the registration of Continua: start the sign-in again")
	case clientID == "":
		clientID = issued
	case issued != "" && issued != clientID:
		return errors.New("OpenAI answered for another registration: sign out, and select Use another account")
	}
	key, err := s.keys.Get(before.keyName())
	if err != nil {
		return fmt.Errorf("the key that seals the sign-in: %w", err)
	}
	exchange.Set("client_id", clientID)
	exchange.Set("code", code)
	var granted tokenResponse
	if err := s.askTokens(ctx, exchange, &granted); err != nil {
		return fmt.Errorf("get the tokens: %w", err)
	}
	if granted.Refresh == "" {
		return errors.New("OpenAI sent no refresh token")
	}
	*got = grant{clientID: clientID, refresh: granted.Refresh}
	user, err := checkIDToken(ctx, s.hosts.OpenAI, granted.IDToken, clientID, nonce)
	if err != nil {
		return err
	}
	if before.Subject != "" && before.Subject != user.Subject {
		return errors.New("this is another ChatGPT account than before: sign out, and select Use another account")
	}

	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	now, err := s.read()
	if err != nil {
		return err
	}
	if now.HostID != before.HostID || now.Epoch != before.Epoch {
		return errors.New("another Continua changed the ChatGPT sign-in meanwhile, so this one ended")
	}
	return s.store(&renewal{tokens: granted.tokens, key: key, record: record{
		HostID: before.HostID, Epoch: before.Epoch + 1, ClientID: clientID, Subject: user.Subject, Email: user.Email,
		Scope: granted.Scope, ExpiresAt: granted.expiry(),
	}})
}

// Token returns an access token that is valid for a request now, and renews it when it is not.
func (s *Session) Token(ctx context.Context) (string, error) {
	rec, held, err := s.current()
	if err != nil {
		return "", err
	}
	if rec.isFresh() {
		return held.Access, nil
	}
	return s.Renew(ctx, held.Access)
}

// Renew returns another access token than old, for a server that refused old. When another call
// or another process has renewed it by now, that token is the result.
func (s *Session) Renew(ctx context.Context, old string) (string, error) {
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := s.saveUnsaved(); err != nil {
		return "", err
	}
	rec, held, err := s.current()
	if err != nil {
		return "", err
	}
	if held.Access != old && rec.isFresh() {
		return held.Access, nil
	}
	interrupted := rec.Renewing
	replaces := rec.Sealed
	// This write also shows that the disk takes the new tokens, before the old ones are used up.
	rec.Renewing = true
	if err := s.write(&rec); err != nil {
		return "", err
	}

	// A user who stops a run must not cut the answer with the new tokens off.
	askCtx := context.WithoutCancel(ctx)
	var granted tokenResponse
	err = s.askTokens(askCtx, url.Values{
		"grant_type": {"refresh_token"}, "client_id": {rec.ClientID}, "refresh_token": {held.Refresh}, "resource": {resource},
	}, &granted)
	var refused *serverError
	if errors.As(err, &refused) {
		// The answer came, so this renewal was not interrupted. An earlier one can still be.
		rec.Renewing = interrupted
		if refused.endsSignIn() {
			rec.Renewing, rec.Sealed, rec.Ended = false, nil, "Your ChatGPT sign-in ended. Sign in again."
			if interrupted {
				rec.Ended = "A renewal of your ChatGPT sign-in was interrupted, so the sign-in ended. Sign in again."
			}
			err = fmt.Errorf("%w: %s", ErrNoSession, rec.Ended)
		}
		if writeErr := s.write(&rec); writeErr != nil {
			return "", errors.Join(err, writeErr)
		}
	}
	if errors.Is(err, ErrNoSession) {
		return "", err
	}
	if err != nil {
		return "", fmt.Errorf("renew the ChatGPT sign-in: %w", err)
	}

	rec.Renewing, rec.ExpiresAt = false, granted.expiry()
	if granted.Scope != "" {
		rec.Scope = granted.Scope
	}
	if granted.Refresh == "" {
		granted.Refresh = held.Refresh
	}
	s.mu.Lock()
	renewed := &renewal{record: rec, tokens: granted.tokens, key: s.sealKey, replaces: replaces}
	s.mu.Unlock()
	if err := s.store(renewed); err != nil {
		s.mu.Lock()
		s.unsaved = renewed
		s.mu.Unlock()
		return "", unsavedError(err)
	}
	return granted.Access, nil
}

// endsSignIn reports that the refresh token does not work any more. Other errors can pass.
func (e *serverError) endsSignIn() bool {
	switch e.code {
	case "invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused":
		return true
	}
	return false
}

func unsavedError(err error) error {
	return fmt.Errorf("the renewed ChatGPT sign-in is only in memory, so make room on the disk and try again before you stop Continua: %w", err)
}

// saveUnsaved stores a renewal that the disk refused before. The caller holds the lock.
func (s *Session) saveUnsaved() error {
	s.mu.Lock()
	renewed := s.unsaved
	s.mu.Unlock()
	if renewed == nil {
		return nil
	}
	rec, err := s.read()
	if err != nil {
		return err
	}
	// The user can have signed out, or in again, since.
	if bytes.Equal(rec.Sealed, renewed.replaces) {
		if err := s.store(renewed); err != nil {
			return unsavedError(err)
		}
	}
	s.mu.Lock()
	s.unsaved = nil
	s.mu.Unlock()
	return nil
}

// SetRefused records why OpenAI refuses the plan of the account, or "" when it accepts it.
func (s *Session) SetRefused(ctx context.Context, reason string) error {
	rec, err := s.read()
	if err != nil || rec.Refused == reason {
		return err
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err = s.read()
	if err != nil || len(rec.Sealed) == 0 {
		return err
	}
	rec.Refused = reason
	return s.write(&rec)
}

// SignOut asks OpenAI to revoke the tokens, and then deletes them, in the order that OpenAI
// wants. It deletes them also when OpenAI does not confirm, and revoked is then false. A caller
// that goes away does not stop it. It changes nothing when the OS keychain refuses the key of
// the tokens, which nobody could revoke then.
func (s *Session) SignOut(ctx context.Context) (revoked bool, err error) {
	ctx = context.WithoutCancel(ctx)
	unlock, err := s.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	if err := s.saveUnsaved(); err != nil {
		return false, err
	}
	rec, err := s.read()
	if err != nil {
		return false, err
	}
	switch {
	case len(rec.Sealed) > 0:
		held, err := s.open(&rec)
		if err != nil && !errors.Is(err, errUnreadable) {
			return false, err
		}
		revoked = err == nil && s.revoke(ctx, grant{clientID: rec.ClientID, refresh: held.Refresh})
	case rec.Ended == "":
		return true, nil
	default:
		// The tokens of a damaged file can still work.
		revoked = rec.Ended != damaged
	}
	if err := s.write(&record{
		HostID: rec.HostID, Epoch: rec.Epoch + 1, ClientID: rec.ClientID, Subject: rec.Subject, Scope: rec.Scope,
	}); err != nil {
		return false, err
	}
	if err := s.keys.Delete(ctx, rec.keyName()); err != nil {
		slog.WarnContext(ctx, "delete the key of the ChatGPT sign-in, which seals nothing now", "err", err)
	}
	return revoked, nil
}

// revoke reports whether OpenAI confirmed that the tokens of g no longer work. It asks three
// times at most.
func (s *Session) revoke(ctx context.Context, g grant) bool {
	const attempts = 3
	ctx, cancel := context.WithTimeout(ctx, revokeTimeout)
	defer cancel()
	wait := 500 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := s.askRevoke(ctx, g)
		if err == nil {
			return true
		}
		if attempt == attempts || ctx.Err() != nil {
			slog.WarnContext(ctx, "revoke the ChatGPT sign-in", "err", err)
			return false
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
		wait *= 2
	}
}

func (s *Session) askRevoke(ctx context.Context, g grant) error {
	var discovery struct {
		Endpoint string `json:"revocation_endpoint"`
	}
	if err := send(ctx, "GET", s.hosts.OpenAI+"/.well-known/openid-configuration", "", "", &discovery); err != nil {
		return err
	}
	if !strings.HasPrefix(discovery.Endpoint, s.hosts.OpenAI+"/") {
		return errors.New("the revocation endpoint is on another server")
	}
	return postForm(ctx, discovery.Endpoint, url.Values{
		"token": {g.refresh}, "token_type_hint": {"refresh_token"}, "client_id": {g.clientID},
	}, nil)
}

func (s *Session) askTokens(ctx context.Context, form url.Values, granted *tokenResponse) error {
	if err := postForm(ctx, s.hosts.OpenAI+"/api/accounts/oauth/token", form, granted); err != nil {
		return err
	}
	if granted.Access == "" {
		return errors.New("OpenAI sent no access token")
	}
	return nil
}

func (t *tokenResponse) expiry() time.Time {
	life := time.Duration(t.ExpiresIn) * time.Second
	if life <= 0 {
		life = usualExpiry
	}
	return time.Now().UTC().Add(life)
}

// current returns the record with its tokens. It fails with ErrNoSession when there is none
// that can use a plan.
func (s *Session) current() (record, tokens, error) {
	rec, err := s.read()
	if err != nil {
		return record{}, tokens{}, err
	}
	switch {
	case rec.Ended != "":
		return record{}, tokens{}, fmt.Errorf("%w: %s", ErrNoSession, rec.Ended)
	case len(rec.Sealed) == 0:
		return record{}, tokens{}, ErrNoSession
	case !rec.hasPlanScope():
		return record{}, tokens{}, fmt.Errorf("%w, and allow Continua to use your ChatGPT plan", ErrNoSession)
	}
	held, err := s.open(&rec)
	if errors.Is(err, errUnreadable) {
		return record{}, tokens{}, fmt.Errorf("%w again: %w", ErrNoSession, err)
	}
	return rec, held, err
}

func (s *Session) lock(ctx context.Context) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(s.file), 0o700); err != nil {
		return nil, fmt.Errorf("create the directory of the sign-in: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	unlock, err = filelock.Lock(ctx, s.file+".lock")
	if err != nil {
		return nil, fmt.Errorf("lock the ChatGPT sign-in: %w", err)
	}
	return unlock, nil
}

func (s *Session) read() (record, error) {
	var rec record
	data, err := os.ReadFile(s.file)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return rec, fmt.Errorf("read the ChatGPT sign-in: %w", err)
	}
	if json.Unmarshal(data, &rec) != nil {
		// A new sign-in or a sign-out replaces the file.
		return record{Ended: damaged}, nil
	}
	return rec, nil
}

func (s *Session) write(rec *record) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicfile.Write(s.file, data); err != nil {
		return fmt.Errorf("store the ChatGPT sign-in: %w", err)
	}
	return nil
}

// store seals the tokens of r and writes it. The caller holds the lock.
func (s *Session) store(r *renewal) error {
	data, err := json.Marshal(r.tokens)
	if err != nil {
		return err
	}
	seal, err := newSeal(r.key)
	if err != nil {
		return err
	}
	rec := r.record
	rec.Sealed = seal.Seal(nil, nil, data, rec.sealedFor())
	return s.write(&rec)
}

// errUnreadable reports tokens that no key opens, as after the user deleted the key from the
// OS keychain or copied the file to another machine.
var errUnreadable = errors.New("the stored ChatGPT sign-in cannot be opened on this machine")

// open returns the tokens of rec. It reads the key again when the one in memory does not open
// them.
func (s *Session) open(rec *record) (tokens, error) {
	s.mu.Lock()
	key := s.sealKey
	s.mu.Unlock()
	if held, err := openWith(key, rec); err == nil {
		return held, nil
	}
	key, err := s.keys.Get(rec.keyName())
	if err != nil {
		return tokens{}, fmt.Errorf("the key that seals the sign-in: %w", err)
	}
	held, err := openWith(key, rec)
	if err != nil {
		return tokens{}, err
	}
	s.mu.Lock()
	s.sealKey = key
	s.mu.Unlock()
	return held, nil
}

func openWith(key string, rec *record) (tokens, error) {
	var held tokens
	seal, err := newSeal(key)
	if err != nil {
		return held, err
	}
	data, err := seal.Open(nil, nil, rec.Sealed, rec.sealedFor())
	if err != nil {
		return held, errUnreadable
	}
	if err := json.Unmarshal(data, &held); err != nil {
		return held, fmt.Errorf("read the sealed tokens: %w", err)
	}
	return held, nil
}

// newSeal returns the cipher for key, which is the text of 32 random bytes.
func newSeal(key string) (cipher.AEAD, error) {
	data, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		return nil, errUnreadable
	}
	block, err := aes.NewCipher(data)
	if err != nil {
		return nil, errUnreadable
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// sealedFor ties the tokens to their registration.
func (r *record) sealedFor() []byte { return []byte(r.HostID + " " + r.ClientID) }

// keyName is the name of the key in SealKeys. Each CONTINUA_HOME has its own.
func (r *record) keyName() string { return "chatgpt " + r.HostID }
