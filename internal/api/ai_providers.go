package api

import (
	"fmt"
	"net/http"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// GetAIProviders implements ServerInterface.
func (s *Server) GetAIProviders(w http.ResponseWriter, r *http.Request) {
	s.writeAIProviders(w, r)
}

// CheckAIProviders implements ServerInterface.
func (s *Server) CheckAIProviders(w http.ResponseWriter, r *http.Request) {
	if err := s.aiService().CheckProviderKeys(r.Context()); err != nil {
		writeAIError(w, r, err)
		return
	}
	s.writeAIProviders(w, r)
}

// SetAIProviderKey implements ServerInterface.
func (s *Server) SetAIProviderKey(w http.ResponseWriter, r *http.Request, provider string) {
	var body AIProviderKeyUpdate
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	if body.ApiKey == nil {
		writeAIError(w, r, fmt.Errorf("%w: api_key is missing", ai.ErrInvalidSetting))
		return
	}
	if err := s.aiService().SetProviderKey(r.Context(), provider, deref(body.BaseUrl), *body.ApiKey); err != nil {
		writeAIError(w, r, err)
		return
	}
	s.writeAIProviders(w, r)
}

// StartAISignIn implements ServerInterface.
func (s *Server) StartAISignIn(w http.ResponseWriter, r *http.Request, provider string, params StartAISignInParams) {
	if !fromLoopback(r) {
		writeError(w, http.StatusForbidden, "sign_in_not_local",
			"A sign-in needs a browser on the machine of the server: use an API key, or open Continua there")
		return
	}
	address, err := s.aiService().StartSignIn(r.Context(), provider, params.NewAccount != nil && *params.NewAccount)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, AISignInStart{AuthorizeUrl: address})
}

// CancelAISignIn implements ServerInterface.
func (s *Server) CancelAISignIn(w http.ResponseWriter, r *http.Request, provider string) {
	if err := s.aiService().CancelSignIn(provider); err != nil {
		writeAIError(w, r, err)
		return
	}
	s.writeAIProviders(w, r)
}

// SignOutAIProvider implements ServerInterface.
func (s *Server) SignOutAIProvider(w http.ResponseWriter, r *http.Request, provider string) {
	revoked, err := s.aiService().SignOut(r.Context(), provider)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, AISignOut{Revoked: revoked})
}

// ListAIPlanModels implements ServerInterface.
func (s *Server) ListAIPlanModels(w http.ResponseWriter, r *http.Request, provider string) {
	models, err := s.aiService().PlanModels(r.Context(), provider)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	resp := AIPlanModels{Models: make([]AIPlanModel, len(models))}
	for i, model := range models {
		resp.Models[i] = AIPlanModel{Id: model.ID, Name: model.Name}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) writeAIProviders(w http.ResponseWriter, r *http.Request) {
	keys, err := s.aiService().ProviderKeys(r.Context())
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	signIns, err := s.aiService().SignIns()
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	resp := AIProviders{
		Providers: apiAIProviders(), Keys: make([]AIProviderKey, len(keys)), EnvChatKey: ai.ChatKeyInEnv(),
		SignIns: make([]AISignIn, len(signIns)), SignInHere: fromLoopback(r),
	}
	for i := range signIns {
		resp.SignIns[i] = apiAISignIn(&signIns[i])
	}
	for i := range keys {
		key := &keys[i]
		resp.Keys[i] = AIProviderKey{
			Provider: key.Provider, Server: key.Server, ApiKey: apiAIKey(key.Source, key.Last4), Chat: key.Chat, Semantic: key.Semantic,
		}
		if key.EnvVar != "" {
			resp.Keys[i].EnvVar = &key.EnvVar
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func apiAIProviders() []AIProviderInfo {
	specs := llm.Specs()
	out := make([]AIProviderInfo, len(specs))
	for i := range specs {
		out[i] = AIProviderInfo{Name: specs[i].Name, BaseUrl: specs[i].BaseURL, NeedsKey: specs[i].KeyEnv != ""}
		if specs[i].SignIn != "" {
			signIn := AIProviderInfoSignIn(specs[i].SignIn)
			out[i].SignIn = &signIn
		}
	}
	return out
}

func apiAISignIn(signIn *ai.SignIn) AISignIn {
	out := AISignIn{
		Provider: signIn.Provider, Pending: signIn.Pending,
		Email: stringPtr(signIn.Account.Email), Message: stringPtr(signIn.Account.Message),
	}
	if signIn.Account.State != "" {
		state := AISignInState(signIn.Account.State)
		out.State, out.Registered = &state, &signIn.Account.Registered
	}
	if signIn.Err != nil {
		out.Error = stringPtr(signIn.Err.Error())
	}
	return out
}

// apiAIKey describes a key from source, or no key when source is empty.
func apiAIKey(source ai.KeySource, last4 string) AIKey {
	out := AIKey{Set: source != ""}
	if out.Set {
		apiSource := AIKeySource(source)
		out.Source = &apiSource
	}
	if last4 != "" {
		out.Last4 = &last4
	}
	return out
}
