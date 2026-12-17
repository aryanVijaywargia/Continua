import type { AISettings } from '../../api/client';

/** The query key of the AI settings. The id of the project follows it. */
export const AI_SETTINGS_KEY = ['ai-settings'];

export const PROVIDER_LABELS: Record<string, string> = {
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  openrouter: 'OpenRouter',
  ollama: 'Ollama',
  lmstudio: 'LM Studio',
  llamacpp: 'llama.cpp server',
};

/** What the user has to do before a model can answer, or null when it can. */
export function missingSetup(settings: AISettings): 'model' | 'key' | 'consent' | null {
  if (!settings.provider || !settings.model) {
    return 'model';
  }
  const provider = settings.providers.find(({ name }) => name === settings.provider);
  if (provider?.needs_key && !settings.api_key.set) {
    return 'key';
  }
  return settings.consent_required ? 'consent' : null;
}
