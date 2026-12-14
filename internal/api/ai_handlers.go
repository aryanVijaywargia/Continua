package api

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/config"
)

// aiMiddleware answers 404 for every /api/ai route on a server without AI: one that
// runs without CONTINUA_AI_PREVIEW or with CONTINUA_AI_DISABLED.
func aiMiddleware(server *Server) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if server.aiService == nil && strings.HasPrefix(r.URL.Path, "/api/ai/") {
				http.NotFound(w, r)
				return
			}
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
	if body.ApiKey != nil && s.authToken == "" && !fromLoopback(r) {
		writeError(w, http.StatusForbidden, "remote_api_key",
			"An API key is accepted only from this machine, or with CONTINUA_AUTH_TOKEN set")
		return
	}

	service := s.aiService()
	err := service.Update(r.Context(), projectID, ai.Update{
		Provider:    body.Provider,
		BaseURL:     body.BaseUrl,
		Model:       body.Model,
		FastModel:   body.FastModel,
		APIKey:      body.ApiKey,
		Redact:      body.Redact,
		ConsentHost: body.ConsentHost,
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
	writeJSON(w, http.StatusOK, apiAISettings(&settings))
}

// TestAISettings implements ServerInterface.
func (s *Server) TestAISettings(w http.ResponseWriter, r *http.Request) {
	caps, err := s.aiService().Test(r.Context())
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, apiAICapabilities(caps))
}

// fromLoopback reports a request from this machine. RealIP has replaced RemoteAddr
// with the forwarded client address, so a request through a local proxy is not one.
func fromLoopback(r *http.Request) bool {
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
	case errors.Is(err, ai.ErrProvider):
		writeError(w, http.StatusBadGateway, "provider_error", err.Error())
	default:
		slog.ErrorContext(r.Context(), "AI settings request", "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to handle the AI settings")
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
	}
	if out.ApiKey.Set {
		source := AIKeySource(settings.KeySource)
		out.ApiKey.Source = &source
	}
	if settings.KeyLast4 != "" {
		out.ApiKey.Last4 = &settings.KeyLast4
	}
	if settings.Capabilities != nil {
		caps := apiAICapabilities(*settings.Capabilities)
		out.Capabilities = &caps
	}
	for _, spec := range llm.Specs() {
		out.Providers = append(out.Providers, AIProviderInfo{Name: spec.Name, BaseUrl: spec.BaseURL, NeedsKey: spec.KeyEnv != ""})
	}
	return out
}

func apiAICapabilities(caps ai.Capabilities) AICapabilities {
	out := AICapabilities{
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
