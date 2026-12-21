import { useState } from 'react';
import type { AIProviderKey, AISettings } from '../../api/client';

/** The query key of the AI settings. The id of the project follows it. */
export const AI_SETTINGS_KEY = ['ai-settings'];

/** The query key of the model providers and the state of their keys. */
export const AI_PROVIDERS_KEY = ['ai-providers'];

export const PROVIDER_LABELS: Record<string, string> = {
  anthropic: 'Anthropic',
  openai: 'OpenAI',
  chatgpt: 'ChatGPT plan',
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

/**
 * The scheme, host and port of a base URL, or '' when it has none. It is the server of a
 * provider key as the API writes it, so unlike URL.origin it keeps a default port.
 */
export function serverOf(url: string): string {
  const parts = /^(https?):\/\/(?:[^/?#]*@)?([^/?#]+)/i.exec(url.trim());
  return parts ? `${parts[1]}://${parts[2]}`.toLowerCase() : '';
}

/** Holds the key of the chat model, for any provider. */
export const CHAT_KEY_ENV = 'CONTINUA_AI_API_KEY';

/** The key that a provider has for the server of baseURL. The key of CHAT_KEY_ENV is not one. */
export function findKey(
  keys: AIProviderKey[],
  provider: AISettings['providers'][number],
  baseURL: string
): AIProviderKey | undefined {
  const server = provider.base_url === '' ? serverOf(baseURL) : '';
  return keys.find(
    (key) =>
      key.provider === provider.name &&
      key.api_key.set &&
      key.env_var !== CHAT_KEY_ENV &&
      (key.server === server || key.api_key.source === 'env')
  );
}

/** Where a key is, and its last 4 characters when the server knows them. */
export function describeKey({ api_key: key, env_var: envVar }: AIProviderKey): string {
  const place = {
    env: `Set by ${envVar}`,
    keychain: 'Saved in the OS keychain',
    file: 'Saved in credentials.json',
    sign_in: 'Signed in',
  }[key.source ?? 'env'];
  return key.last4 ? `${place}, ends in ••••${key.last4}` : place;
}

/**
 * The API key that the user types, and its setter. With perServer, the key counts only while
 * the base URL names the server that it was typed for: an edit of the path keeps it, and
 * another scheme, host or port hides it. A key typed before any base URL is for the URL that
 * follows.
 */
export function useTypedKey(baseURL: string, perServer: boolean) {
  const [typed, setTyped] = useState({ key: '', server: '' });
  const server = perServer ? serverOf(baseURL) : '';
  const key = typed.server && typed.server !== server ? '' : typed.key;
  return [key, (next: string) => setTyped({ key: next, server })] as const;
}

/** What the user has to do before a model can answer, or null when it can. */
export function missingSetup(settings: AISettings): 'model' | 'key' | 'consent' | null {
  if (!settings.provider || !settings.base_url || !settings.model) {
    return 'model';
  }
  const provider = settings.providers.find(({ name }) => name === settings.provider);
  if ((provider?.needs_key || provider?.sign_in === 'plan') && !settings.api_key.set) {
    return 'key';
  }
  return settings.consent_required ? 'consent' : null;
}
