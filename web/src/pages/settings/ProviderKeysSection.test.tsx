import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AIProviderKey, AIProviderKeyUpdate, AIProviders, AISettings } from '../../api/client';
import { jsonResponse, readRequestUrl, renderTraceRoutes, type RequestInput } from '../testUtils';

const PROVIDERS: AIProviders['providers'] = [
  { name: 'anthropic', base_url: 'https://api.anthropic.com', needs_key: true },
  { name: 'openai', base_url: 'https://api.openai.com/v1', needs_key: true },
  { name: 'mistral', base_url: 'https://api.mistral.ai/v1', needs_key: true },
  { name: 'azure', base_url: '', needs_key: true },
  { name: 'ollama', base_url: 'http://localhost:11434/v1', needs_key: false },
  { name: 'custom-openai', base_url: '', needs_key: false },
];

const SETTINGS: AISettings = {
  provider: '',
  base_url: '',
  model: '',
  fast_model: '',
  from_env: [],
  api_key: { set: false },
  redact: true,
  remote_host: '',
  consent_required: false,
  daily_token_cap: 2000000,
  trace_runs: false,
  providers: PROVIDERS,
};

function row(provider: string, change: Partial<AIProviderKey> = {}): AIProviderKey {
  return {
    provider,
    server: '',
    api_key: { set: true, source: 'keychain', last4: 'a1b2' },
    chat: false,
    semantic: false,
    ...change,
  };
}

interface Sent {
  method: string;
  path: string;
  body?: AIProviderKeyUpdate;
}

/** A server that keeps the keys as the real one does, for the fields that these tests use. */
function fakeServer(keys: AIProviderKey[], check: () => AIProviderKey[] = () => keys) {
  let current = keys;
  const sent: Sent[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const path = new URL(readRequestUrl(input), 'http://localhost').pathname;
      const method = init?.method ?? 'GET';
      if (method !== 'GET') {
        const body = typeof init?.body === 'string' ? JSON.parse(init.body) : undefined;
        sent.push({ method, path, body });
        if (path === '/api/ai/providers/check') {
          current = check();
        } else {
          const provider = path.split('/')[4];
          const server = body.base_url ? new URL(body.base_url).origin : '';
          current = current.filter((key) => key.provider !== provider || key.server !== server);
          if (body.api_key) {
            const api_key = { set: true, source: 'keychain' as const, last4: body.api_key.slice(-4) };
            current = [...current, row(provider, { server, api_key })];
          }
        }
      }
      if (path === '/api/health') {
        return jsonResponse({ status: 'ok', version: 'test', ai: true });
      }
      if (path === '/api/ai/settings') {
        return jsonResponse(SETTINGS);
      }
      if (path.startsWith('/api/ai/providers')) {
        return jsonResponse({ providers: PROVIDERS, keys: current, env_chat_key: false });
      }
      return jsonResponse({ code: 'internal_error', message: 'Not part of these tests' }, 500);
    })
  );
  return sent;
}

async function renderSection() {
  const { queryClient } = renderTraceRoutes(['/settings']);
  const heading = await screen.findByRole('heading', { name: 'Model providers' });
  const section = within(heading.closest('section')!);
  const rows = () => section.queryAllByRole('listitem').map((item) => item.textContent);
  return { queryClient, rows, section };
}

afterEach(() => {
  vi.unstubAllGlobals();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe('ProviderKeysSection', () => {
  it('shows the providers with a key or in use, and only lets the user change stored keys', async () => {
    fakeServer([
      row('anthropic', { api_key: { set: false }, chat: true }),
      row('openai', { api_key: { set: true, source: 'env', last4: '9xyz' }, env_var: 'OPENAI_API_KEY', semantic: true }),
      row('mistral', { api_key: { set: true, source: 'keychain' } }),
      row('azure', { server: 'https://one.example.com', api_key: { set: true, source: 'file', last4: 'c3d4' } }),
      row('ollama', { api_key: { set: false }, chat: true }),
    ]);
    const { rows, section } = await renderSection();
    expect(rows()).toEqual([
      'AnthropicUsed by AI modelNo keyAdd key',
      'OpenAIUsed by Semantic searchSet by OPENAI_API_KEY, ends in ••••9xyz',
      'MistralSaved in the OS keychainReplaceRemove',
      'Azure OpenAIhttps://one.example.comSaved in credentials.json, ends in ••••c3d4ReplaceRemove',
      'OllamaUsed by AI modelNo key needed',
    ]);
    expect(
      section.getByRole('button', { name: 'Remove Azure OpenAI key for https://one.example.com' })
    ).toBeInTheDocument();
  });

  it('adds a key for a provider that is not selected, and never shows it back', async () => {
    const user = userEvent.setup();
    const newKey = 'mistral-new-key-5678';
    const sent = fakeServer([row('openai')]);
    const { queryClient, rows, section } = await renderSection();

    await user.click(section.getByRole('button', { name: 'Add a provider' }));
    const dialog = within(screen.getByRole('dialog', { name: 'Add a provider' }));
    expect(dialog.getAllByRole('option').map((option) => option.textContent)).toEqual([
      'Choose a provider',
      'Anthropic',
      'Mistral',
      'Azure OpenAI',
      'OpenAI-compatible',
    ]);
    await user.selectOptions(dialog.getByLabelText('Provider'), 'Mistral');
    const input = dialog.getByLabelText('API key');
    expect(input).toHaveAttribute('type', 'password');
    expect(input).toHaveAttribute('autocomplete', 'new-password');
    expect(input).toHaveAttribute('data-1p-ignore');
    expect(input).toHaveAttribute('data-lpignore');
    expect(dialog.getByRole('button', { name: 'Save key' })).toBeDisabled();
    await user.type(input, ` ${newKey} `);
    await user.click(dialog.getByRole('button', { name: 'Save key' }));

    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(section.getByRole('status')).toHaveTextContent('The key is saved.');
    expect(section.getByRole('button', { name: 'Add a provider' })).toHaveFocus();
    expect(rows()[1]).toBe('MistralSaved in the OS keychain, ends in ••••5678ReplaceRemove');
    expect(sent).toEqual([
      { method: 'PUT', path: '/api/ai/providers/mistral/key', body: { api_key: newKey } },
    ]);
    expect(document.body.textContent).not.toContain(newKey);
    expect(JSON.stringify({ ...window.localStorage, ...window.sessionStorage })).not.toContain(newKey);
    expect(
      JSON.stringify([
        queryClient.getQueryCache().getAll().map((query) => query.state),
        queryClient.getMutationCache().getAll().map((mutation) => mutation.state),
      ])
    ).not.toContain(newKey);
  });

  it('asks for the base URL where a provider has none, and drops a key of another server', async () => {
    const user = userEvent.setup();
    const sent = fakeServer([row('azure', { server: 'https://one.example.com' })]);
    const { section } = await renderSection();
    await user.click(section.getByRole('button', { name: 'Add a provider' }));
    const dialog = within(screen.getByRole('dialog'));
    await user.selectOptions(dialog.getByLabelText('Provider'), 'Mistral');
    await user.type(dialog.getByLabelText('API key'), 'mistral-key');
    await user.selectOptions(dialog.getByLabelText('Provider'), 'Azure OpenAI');
    expect(dialog.getByLabelText('API key')).toHaveValue('');

    const baseURL = dialog.getByLabelText('Base URL');
    expect(baseURL).toHaveAccessibleDescription('Example: https://<resource>.openai.azure.com/openai/v1');
    await user.type(baseURL, 'https://one.example.com/v1');
    expect(dialog.getByLabelText('API key')).toHaveAccessibleDescription(/place of the saved key/);
    await user.type(dialog.getByLabelText('API key'), 'key-of-one');
    await user.type(baseURL, '/more');
    expect(dialog.getByLabelText('API key')).toHaveValue('key-of-one');
    await user.clear(baseURL);
    await user.type(baseURL, 'https://two.example.com/v1');
    expect(dialog.getByLabelText('API key')).toHaveValue('');
    await user.type(dialog.getByLabelText('API key'), 'key-of-two');
    await user.click(dialog.getByRole('button', { name: 'Save key' }));
    await waitFor(() => expect(sent).toHaveLength(1));
    expect(sent[0].body).toEqual({ api_key: 'key-of-two', base_url: 'https://two.example.com/v1' });
  });

  it('removes the key of one server after a confirmation', async () => {
    const user = userEvent.setup();
    const server = 'https://one.example.com';
    const sent = fakeServer([row('azure', { server, chat: true }), row('mistral')]);
    const { rows, section } = await renderSection();
    const remove = section.getByRole('button', { name: `Remove Azure OpenAI key for ${server}` });
    await user.click(remove);
    let dialog = screen.getByRole('dialog', { name: 'Remove the Azure OpenAI key?' });
    expect(dialog).toHaveTextContent('The AI model uses this key and can fail without it.');
    await user.keyboard('{Escape}');
    expect(remove).toHaveFocus();
    expect(sent).toHaveLength(0);

    await user.click(remove);
    dialog = screen.getByRole('dialog');
    await user.click(within(dialog).getByRole('button', { name: 'Remove key' }));
    await waitFor(() => expect(rows()).toEqual(['MistralSaved in the OS keychain, ends in ••••a1b2ReplaceRemove']));
    expect(section.getByRole('status')).toHaveTextContent('The key is removed.');
    expect(document.body).not.toHaveFocus();
    expect(sent[0].body).toEqual({ api_key: '', base_url: server });
  });

  it('replaces a key, and shows why the server refuses one', async () => {
    const user = userEvent.setup();
    fakeServer([row('mistral')]);
    const { section } = await renderSection();
    await user.click(section.getByRole('button', { name: 'Replace Mistral key' }));
    const dialog = within(screen.getByRole('dialog', { name: 'Replace the Mistral key' }));
    expect(dialog.getByLabelText('API key')).toHaveFocus();
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => jsonResponse({ code: 'remote_change', message: 'only from this machine' }, 403))
    );
    await user.type(dialog.getByLabelText('API key'), 'new-key{Enter}');
    expect(await dialog.findByRole('alert')).toHaveTextContent('Saving the key failed: only from this machine');
    expect(dialog.getByLabelText('API key')).toHaveValue('new-key');
  });

  it('checks the keychain only when the user asks', async () => {
    const user = userEvent.setup();
    const sent = fakeServer([row('openai')], () => [row('mistral')]);
    const { rows, section } = await renderSection();
    expect(sent).toHaveLength(0);
    await user.click(section.getByRole('button', { name: 'Check the keychain' }));
    await waitFor(() => expect(section.getByRole('status')).toHaveTextContent('The list matches the keychain.'));
    expect(rows()).toEqual(['MistralSaved in the OS keychain, ends in ••••a1b2ReplaceRemove']);
    expect(sent.map(({ path }) => path)).toEqual(['/api/ai/providers/check']);
  });
});
