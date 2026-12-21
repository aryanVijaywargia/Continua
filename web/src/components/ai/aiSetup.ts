import { useState } from 'react';
import type { AISettings } from '../../api/client';

/** The query key of the AI settings. The id of the project follows it. */
export const AI_SETTINGS_KEY = ['ai-settings'];

export const PROVIDER_LABELS: Record<string, string> = {
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  gemini: 'Google Gemini',
  mistral: 'Mistral',
  xai: 'xAI',
  deepseek: 'DeepSeek',
  groq: 'Groq',
  together: 'Together AI',
  fireworks: 'Fireworks AI',
  cerebras: 'Cerebras',
  moonshot: 'Moonshot (Kimi)',
  openrouter: 'OpenRouter',
  vercel: 'Vercel AI Gateway',
  huggingface: 'Hugging Face',
  azure: 'Azure OpenAI',
  bedrock: 'Amazon Bedrock',
  ollama: 'Ollama',
  lmstudio: 'LM Studio',
  llamacpp: 'llama.cpp server',
  'custom-openai': 'OpenAI-compatible',
  'custom-anthropic': 'Anthropic-compatible',
};

/** The form of the base URL of each provider that has no default one. */
export const BASE_URL_EXAMPLES: Record<string, string> = {
  azure: 'https://<resource>.openai.azure.com/openai/v1',
  bedrock: 'https://bedrock-runtime.<region>.amazonaws.com/openai/v1',
  'custom-openai': 'https://models.example.com/v1',
  'custom-anthropic': 'https://models.example.com',
};

function origin(url: string): string {
  try {
    return new URL(url).origin;
  } catch {
    return '';
  }
}

/**
 * The API key that the user types, and its setter. With perServer, the key counts only while
 * the base URL names the server that it was typed for: an edit of the path keeps it, and
 * another scheme, host or port hides it. A key typed before any base URL is for the URL that
 * follows.
 */
export function useTypedKey(baseURL: string, perServer: boolean) {
  const [typed, setTyped] = useState({ key: '', server: '' });
  const server = perServer ? origin(baseURL) : '';
  const key = typed.server && typed.server !== server ? '' : typed.key;
  return [key, (next: string) => setTyped({ key: next, server })] as const;
}

/** What the user has to do before a model can answer, or null when it can. */
export function missingSetup(settings: AISettings): 'model' | 'key' | 'consent' | null {
  if (!settings.provider || !settings.base_url || !settings.model) {
    return 'model';
  }
  const provider = settings.providers.find(({ name }) => name === settings.provider);
  if (provider?.needs_key && !settings.api_key.set) {
    return 'key';
  }
  return settings.consent_required ? 'consent' : null;
}
