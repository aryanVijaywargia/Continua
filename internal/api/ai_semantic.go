package api

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/store"
)

// GetAISemantic implements ServerInterface.
func (s *Server) GetAISemantic(w http.ResponseWriter, r *http.Request, _ GetAISemanticParams) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return
	}
	s.writeSemanticSettings(w, r, projectID)
}

// UpdateAISemantic implements ServerInterface.
func (s *Server) UpdateAISemantic(w http.ResponseWriter, r *http.Request, _ UpdateAISemanticParams) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return
	}
	var body AISemanticSettingsUpdate
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	if s.semanticIndex == nil {
		writeAIError(w, r, store.ErrNoVecStore)
		return
	}
	err := s.aiService().UpdateEmbedding(r.Context(), ai.EmbeddingUpdate{
		Enabled: body.Enabled, Provider: body.Provider, BaseURL: body.BaseUrl, Model: body.Model,
		APIKey: body.ApiKey, ConsentHost: body.ConsentHost,
	})
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	s.writeSemanticSettings(w, r, projectID)
}

// DeleteAISemanticIndex implements ServerInterface.
func (s *Server) DeleteAISemanticIndex(w http.ResponseWriter, r *http.Request, _ DeleteAISemanticIndexParams) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return
	}
	if s.semanticIndex == nil {
		writeAIError(w, r, store.ErrNoVecStore)
		return
	}
	if err := s.semanticIndex().Delete(r.Context(), projectID); err != nil {
		writeAIError(w, r, err)
		return
	}
	s.writeSemanticSettings(w, r, projectID)
}

func (s *Server) writeSemanticSettings(w http.ResponseWriter, r *http.Request, projectID uuid.UUID) {
	ctx := r.Context()
	settings, err := s.aiService().EmbeddingSettings(ctx, projectID)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	used, err := s.store.AITokensOn(ctx, ai.Today())
	if err != nil {
		writeAIError(w, r, fmt.Errorf("read today's token usage: %w", err))
		return
	}
	resp := AISemanticSettings{
		Enabled:         settings.Enabled,
		Provider:        settings.Provider,
		BaseUrl:         settings.BaseURL,
		Model:           settings.Model,
		KeySet:          settings.KeySet,
		RemoteHost:      settings.RemoteHost,
		ConsentRequired: settings.ConsentRequired,
		DailyTokenCap:   settings.DailyTokenCap,
		TokensToday:     used,
	}
	specs := llm.Specs()
	for i := range specs {
		spec := &specs[i]
		if spec.Embeds {
			resp.Providers = append(resp.Providers, AIProviderInfo{
				Name: spec.Name, BaseUrl: spec.BaseURL, NeedsKey: spec.KeyEnv != "", EmbeddingModel: &spec.EmbeddingModel,
			})
		}
	}
	if vectors, ok := s.store.(store.VecStore); ok {
		index, err := vectors.VecIndex(ctx, projectID, settings.Spec)
		if err != nil {
			writeAIError(w, r, err)
			return
		}
		resp.Supported = true
		resp.Index = AISemanticIndex{
			Stored: index.Stored, Documents: index.Docs, SkippedDocuments: index.Skipped, Coverage: index.Coverage,
			RemainingDocuments: index.RemainingDocs, RemainingTokens: llm.EmbedTokens(index.RemainingBytes),
		}
		if err := s.semanticIndex().LastError(projectID); err != nil {
			message := err.Error()
			resp.Index.Error = &message
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
