package api

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/agent"
	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
)

// maxAIBody bounds the body of an AI request: the longest question (32 KB) has at most
// six times its size as JSON.
const maxAIBody = 256 << 10

// aiMiddleware answers 404 for every /api/ai route on a server without AI: one that
// runs without CONTINUA_AI_PREVIEW or with CONTINUA_AI_DISABLED. Without
// CONTINUA_AUTH_TOKEN, it lets only this machine change the AI setup, use the stored key
// or start a run: a client that could set the base URL and then run a test would get the
// key. It bounds the body of each request.
func aiMiddleware(server *Server) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api/ai/") {
				next.ServeHTTP(w, r)
				return
			}
			if server.aiService == nil {
				http.NotFound(w, r)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && server.authToken == "" && !fromLoopback(r) {
				writeError(w, http.StatusForbidden, "remote_change",
					"AI settings and threads change only from this machine, or with CONTINUA_AUTH_TOKEN set")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxAIBody)
			next.ServeHTTP(w, r)
		})
	}
}

// GetAISettings implements ServerInterface.
func (s *Server) GetAISettings(w http.ResponseWriter, r *http.Request, _ GetAISettingsParams) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return
	}
	settings, err := s.aiService().Settings(r.Context(), projectID)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, apiAISettings(&settings))
}

// UpdateAISettings implements ServerInterface.
func (s *Server) UpdateAISettings(w http.ResponseWriter, r *http.Request, _ UpdateAISettingsParams) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return
	}
	var body AISettingsUpdate
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	service := s.aiService()
	redacted, err := service.Redacts(r.Context(), projectID)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	err = service.Update(r.Context(), projectID, ai.Update{
		Provider:      body.Provider,
		BaseURL:       body.BaseUrl,
		Model:         body.Model,
		FastModel:     body.FastModel,
		APIKey:        body.ApiKey,
		Redact:        body.Redact,
		ConsentHost:   body.ConsentHost,
		DailyTokenCap: body.DailyTokenCap,
		TraceRuns:     body.TraceRuns,
	})
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	settings, err := service.Settings(r.Context(), projectID)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	// The stored vectors come from texts with their secrets.
	if settings.Redact && !redacted && s.semanticIndex != nil {
		if err := s.semanticIndex().Delete(r.Context(), projectID); err != nil {
			writeAIError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, apiAISettings(&settings))
}

// TestAISettings implements ServerInterface.
func (s *Server) TestAISettings(w http.ResponseWriter, r *http.Request) {
	// A local model can load for longer than the server's WriteTimeout.
	deadline := time.Now().Add(ai.MaxTestTime + aiWriteTimeout)
	if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		writeAIError(w, r, err)
		return
	}
	caps, fast, err := s.aiService().Test(r.Context())
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	main := apiAICapabilities(&caps)
	writeJSON(w, http.StatusOK, AISettingsTest{
		Tools: main.Tools, ParallelTools: main.ParallelTools, ContextWindow: main.ContextWindow, Cache: main.Cache, TestedAt: main.TestedAt,
		FastCapabilities: apiAICapabilities(fast),
	})
}

// forwardingHeaders are the headers a proxy adds. chi's RealIP rewrites RemoteAddr from
// the last three, so RemoteAddr is the peer's own address only when none is present.
var forwardingHeaders = []string{"Forwarded", "True-Client-IP", "X-Real-IP", "X-Forwarded-For"}

// fromLoopback reports a request that a client on this machine sent straight to the
// server. A request with a forwarding header came through a proxy, so it is not one,
// whatever address the header holds.
func fromLoopback(r *http.Request) bool {
	for _, name := range forwardingHeaders {
		if r.Header.Values(name) != nil {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return config.IsLoopbackHost(host)
}

func writeAIError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ai.ErrInvalidSetting):
		writeError(w, http.StatusBadRequest, "invalid_setting", err.Error())
	case errors.Is(err, ai.ErrSetByEnv):
		writeError(w, http.StatusConflict, "set_by_env", err.Error())
	case errors.Is(err, ai.ErrNotConfigured):
		writeError(w, http.StatusConflict, "ai_not_configured", err.Error())
	case errors.As(err, new(*ai.ConsentError)):
		writeError(w, http.StatusConflict, "consent_required", err.Error())
	case errors.Is(err, ai.ErrProvider):
		writeError(w, http.StatusBadGateway, "provider_error", err.Error())
	case errors.Is(err, ai.ErrSemanticOff):
		writeError(w, http.StatusConflict, "semantic_off", err.Error())
	case errors.Is(err, store.ErrNoVecStore):
		writeError(w, http.StatusNotImplemented, "semantic_unsupported", err.Error())
	case errors.Is(err, errRemoteClient):
		writeError(w, http.StatusForbidden, "remote_client", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "The project has no such thread or run")
	case errors.Is(err, agent.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, agent.ErrRunActive):
		writeError(w, http.StatusConflict, "run_active", err.Error())
	case errors.Is(err, agent.ErrNeedsTools):
		writeError(w, http.StatusConflict, "tools_required", err.Error())
	case errors.Is(err, agent.ErrTooManyRuns):
		writeError(w, http.StatusTooManyRequests, "too_many_runs", err.Error())
	case errors.Is(err, ai.ErrDailyCap):
		writeError(w, http.StatusTooManyRequests, "daily_token_cap", err.Error())
	case errors.Is(err, agent.ErrStopping):
		writeError(w, http.StatusServiceUnavailable, "server_stopping", err.Error())
	default:
		slog.ErrorContext(r.Context(), "AI request", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to handle the AI request")
	}
}

func apiAISettings(settings *ai.Settings) AISettings {
	out := AISettings{
		Provider:        settings.Provider,
		BaseUrl:         settings.BaseURL,
		Model:           settings.Model,
		FastModel:       settings.FastModel,
		FromEnv:         append([]string{}, settings.FromEnv...),
		ApiKey:          AIKey{Set: settings.KeySource != ""},
		Redact:          settings.Redact,
		RemoteHost:      settings.RemoteHost,
		ConsentRequired: settings.ConsentRequired,
		DailyTokenCap:   settings.DailyTokenCap,
		TraceRuns:       settings.TraceRuns,
	}
	if out.ApiKey.Set {
		source := AIKeySource(settings.KeySource)
		out.ApiKey.Source = &source
	}
	if settings.KeyLast4 != "" {
		out.ApiKey.Last4 = &settings.KeyLast4
	}
	out.Capabilities = apiAICapabilities(settings.Capabilities)
	out.FastCapabilities = apiAICapabilities(settings.FastCapabilities)
	specs := llm.Specs()
	for i := range specs {
		spec := &specs[i]
		out.Providers = append(out.Providers, AIProviderInfo{Name: spec.Name, BaseUrl: spec.BaseURL, NeedsKey: spec.KeyEnv != ""})
	}
	return out
}

// apiAICapabilities returns nil for nil: no such model is configured.
func apiAICapabilities(caps *ai.Capabilities) *AICapabilities {
	if caps == nil {
		return nil
	}
	out := &AICapabilities{
		Tools:         caps.Tools,
		ParallelTools: caps.ParallelTools,
		ContextWindow: caps.ContextWindow,
		Cache:         caps.Cache,
	}
	if !caps.TestedAt.IsZero() {
		out.TestedAt = &caps.TestedAt
	}
	return out
}
