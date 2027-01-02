package ai

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/signin"
	"github.com/aryanvijaywargia/continua/internal/config"
)

// ErrPlanLimit is the error of a request that OpenAI refuses for its usage limit. The limit can
// be the one of the plan, or one that the user set for this app.
var ErrPlanLimit = errors.New("usage limit reached: review your plan or this app's limit in ChatGPT settings, at https://chatgpt.com/settings/usage")

// SignInServers are the servers of the sign-ins and of the models that a plan pays for. No
// setting and no variable of the environment changes them, so that no other server gets a token.
type SignInServers struct {
	signin.Hosts
	// PlanURL is the base URL of the models of a plan, or "" for the one of its llm.Spec.
	PlanURL string
}

// defaultSignInServers returns the servers of the providers. Only the aifake build tag replaces
// it (fake_model.go).
var defaultSignInServers = func() SignInServers { return SignInServers{Hosts: signin.DefaultHosts} }

// signIns are the sign-ins of the service: the ChatGPT session, and the attempt that runs or
// ran last.
type signIns struct {
	servers SignInServers
	plan    *signin.Session

	mu       sync.Mutex
	provider string
	attempt  *signin.Attempt
}

func newSignIns(cfg *config.AIConfig, servers SignInServers, keys *keyStore) *signIns {
	home := filepath.Dir(cfg.CredentialsFile)
	if cfg.ChatGPTHome != "" && cfg.ChatGPTHome != home {
		// The key that seals the tokens is where the server of that home put it.
		home = cfg.ChatGPTHome
		keys = newKeyStore(filepath.Join(home, "credentials.json"))
	}
	return &signIns{servers: servers, plan: signin.NewSession(servers.Hosts, filepath.Join(home, "chatgpt.json"), sealKeys{keys})}
}

// sealKeys keeps the key that seals the tokens where the API keys are.
type sealKeys struct{ keys *keyStore }

func (k sealKeys) Get(name string) (string, error) {
	key, _, err := k.keys.get(name, "", false)
	return key, err
}

func (k sealKeys) Set(ctx context.Context, name, key string) error {
	_, err := k.keys.set(ctx, name, key)
	return err
}

func (k sealKeys) Delete(ctx context.Context, name string) error { return k.keys.delete(ctx, name) }

// usesPlan reports that provider has a sign-in in place of an API key and a base URL.
func usesPlan(provider string) bool {
	spec, err := llm.LookupSpec(provider)
	return err == nil && spec.SignIn == llm.SignInPlan
}

// SignIn is the state of the sign-in with one provider.
type SignIn struct {
	Provider string
	// Account is the zero value for a provider whose sign-in gives an API key, which
	// ProviderKeys lists.
	Account signin.Account
	// Pending reports that an attempt waits for the user.
	Pending bool
	// Err is why the last attempt failed. It is nil when the user cancelled it.
	Err error
}

// SignIns returns the state of each provider that has a sign-in. It reads no keychain and asks
// no server.
func (s *Service) SignIns() ([]SignIn, error) {
	account, err := s.signIns.plan.Account()
	if err != nil {
		return nil, err
	}
	s.signIns.mu.Lock()
	defer s.signIns.mu.Unlock()
	var states []SignIn
	specs := llm.Specs()
	for i := range specs {
		if specs[i].SignIn == "" {
			continue
		}
		state := SignIn{Provider: specs[i].Name}
		if specs[i].SignIn == llm.SignInPlan {
			state.Account = account
		}
		if s.signIns.attempt != nil && s.signIns.provider == state.Provider {
			ended, err := s.signIns.attempt.Result()
			state.Pending = !ended
			if !errors.Is(err, signin.ErrCancelled) {
				state.Err = err
			}
		}
		states = append(states, state)
	}
	return states, nil
}

// StartSignIn starts to sign in with provider, and returns the page that the browser must open.
// The browser must be on this machine, because the provider sends it back to the loopback
// address. An attempt that still runs ends. A plan stays with the account of the last sign-in,
// unless newAccount is set.
func (s *Service) StartSignIn(ctx context.Context, provider string, newAccount bool) (string, error) {
	spec, err := signInSpec(provider)
	if err != nil {
		return "", err
	}
	if inEnv, variable := envKey(provider, false); inEnv != "" {
		return "", fmt.Errorf("%w: %s, with %s", ErrSetByEnv, settingAPIKey, variable)
	}
	s.signIns.mu.Lock()
	defer s.signIns.mu.Unlock()
	if s.signIns.attempt != nil {
		s.signIns.attempt.Cancel()
	}
	var attempt *signin.Attempt
	if spec.SignIn == llm.SignInPlan {
		attempt, err = s.signIns.plan.Start(ctx, newAccount)
		if errors.Is(err, signin.ErrSignedIn) {
			err = fmt.Errorf("%w: %w", ErrInvalidSetting, err)
		}
	} else {
		attempt, err = signin.StartOpenRouter(s.signIns.servers.Hosts, func(ctx context.Context, key string) error {
			return s.SetProviderKey(ctx, provider, "", key)
		})
	}
	if err != nil {
		return "", err
	}
	s.signIns.provider, s.signIns.attempt = provider, attempt
	return attempt.URL, nil
}

// CancelSignIn ends the attempt to sign in with provider, if one runs.
func (s *Service) CancelSignIn(provider string) error {
	if _, err := signInSpec(provider); err != nil {
		return err
	}
	s.signIns.mu.Lock()
	defer s.signIns.mu.Unlock()
	if s.signIns.attempt != nil && s.signIns.provider == provider {
		s.signIns.attempt.Cancel()
		s.signIns.attempt = nil
	}
	return nil
}

// SignOut revokes the tokens of provider there, and deletes them. revoked is false when the
// provider did not confirm that.
func (s *Service) SignOut(ctx context.Context, provider string) (revoked bool, err error) {
	if !usesPlan(provider) {
		return false, fmt.Errorf("%w: %s has no sign-in to end", ErrInvalidSetting, provider)
	}
	if err := s.CancelSignIn(provider); err != nil {
		return false, err
	}
	return s.signIns.plan.SignOut(ctx)
}

// PlanModels asks provider for the models that the plan of the user's account has.
func (s *Service) PlanModels(ctx context.Context, provider string) ([]llm.PlanModel, error) {
	if !usesPlan(provider) {
		return nil, fmt.Errorf("%w: %s has no model list", ErrInvalidSetting, provider)
	}
	plan := &planProvider{session: s.signIns.plan}
	token, err := plan.token(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProvider, err)
	}
	models, err := llm.PlanModels(ctx, s.planURL(provider), token)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProvider, plan.explain(ctx, token, err))
	}
	return models, nil
}

func signInSpec(provider string) (llm.Spec, error) {
	spec, err := llm.LookupSpec(provider)
	if err == nil && spec.SignIn == "" {
		err = fmt.Errorf("%s has no sign-in", provider)
	}
	if err != nil {
		return llm.Spec{}, fmt.Errorf("%w: %w", ErrInvalidSetting, err)
	}
	return spec, nil
}

// planURL returns the only base URL that gets the tokens of provider.
func (s *Service) planURL(provider string) string {
	spec, err := llm.LookupSpec(provider)
	if err != nil {
		return ""
	}
	return cmp.Or(s.signIns.servers.PlanURL, spec.BaseURL)
}

// planProvider is a model that the plan of the user's account pays for. Each turn gets a token
// that is valid at its start, and holds no lock while the model answers.
type planProvider struct {
	cfg     llm.Config
	session *signin.Session
}

func (p *planProvider) Capabilities() llm.Caps { return p.cfg.Caps }

func (p *planProvider) token(ctx context.Context) (string, error) {
	token, err := p.session.Token(ctx)
	if errors.Is(err, signin.ErrNoSession) {
		return "", fmt.Errorf("%w: %w", ErrNotConfigured, err)
	}
	return token, err
}

// Stream implements llm.Provider. It sends a request once: a plan that refuses it does not take
// the next one either.
func (p *planProvider) Stream(ctx context.Context, req *llm.Request) (llm.Stream, error) {
	token, err := p.token(ctx)
	if err != nil {
		return nil, err
	}
	cfg := p.cfg
	cfg.APIKey = token
	model, err := newProvider(&cfg)
	if err != nil {
		return nil, err
	}
	stream, err := model.Stream(ctx, req)
	if err != nil {
		return nil, p.explain(ctx, token, err)
	}
	if err := p.session.SetRefused(ctx, ""); err != nil {
		slog.WarnContext(ctx, "note that the ChatGPT plan works", "err", err)
	}
	return &planStream{Stream: stream, explain: func(err error) error { return p.explain(ctx, token, err) }}, nil
}

// planStream explains the errors that come in the middle of an answer.
type planStream struct {
	llm.Stream
	explain func(error) error
}

func (s *planStream) Err() error { return s.explain(s.Stream.Err()) }

// explain turns an error of OpenAI into one that tells the user what to do, and records a plan
// that OpenAI refuses. The codes are at
// https://developers.openai.com/siwc/token-sharing-open-source/errors-and-recovery.
func (p *planProvider) explain(ctx context.Context, token string, err error) error {
	var refused *llm.APIError
	if !errors.As(err, &refused) {
		return err
	}
	slog.WarnContext(ctx, "OpenAI refused a request on the ChatGPT plan",
		"status", refused.StatusCode, "code", refused.Code, "param", refused.Param, "request_id", refused.RequestID)
	note := ""
	switch {
	case refused.Code == "subscription_sharing_usage_limit_exceeded":
		return ErrPlanLimit
	case refused.Code == "subscription_sharing_user_not_eligible":
		note = "Your ChatGPT account or workspace cannot use its plan in other apps. Use an API key, or another account."
	case strings.HasPrefix(refused.Code, "chatpass_v2_"):
		note = "This sign-in does not allow Continua to use your ChatGPT plan. Sign out, sign in again, and allow it."
	case refused.Code == "subscription_sharing_usage_unavailable", refused.Code == "subscription_sharing_user_unavailable":
		return fmt.Errorf("OpenAI cannot check your ChatGPT plan now, so try again later: %w", err)
	case refused.StatusCode == http.StatusUnauthorized:
		if _, renewErr := p.session.Renew(ctx, token); renewErr != nil {
			return fmt.Errorf("OpenAI refused the ChatGPT sign-in: %w", renewErr)
		}
		return fmt.Errorf("OpenAI refused the ChatGPT sign-in, and Continua has renewed it, so ask again: %w", err)
	default:
		return err
	}
	if err := p.session.SetRefused(ctx, note); err != nil {
		slog.WarnContext(ctx, "note that OpenAI refuses the ChatGPT plan", "err", err)
	}
	return fmt.Errorf("%s: %w", strings.TrimSuffix(note, "."), err)
}
