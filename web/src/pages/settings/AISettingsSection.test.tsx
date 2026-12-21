import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AICapabilities, AISettings, AISettingsUpdate } from '../../api/client';
import {
  jsonResponse,
  readRequestUrl,
  renderTraceRoutes,
  type RequestInput,
} from '../testUtils';

const PROJECT_ID = '123e4567-e89b-12d3-a456-426614174000';

const PROVIDERS: AISettings['providers'] = [
  { name: 'anthropic', base_url: 'https://api.anthropic.com', needs_key: true },
  { name: 'openai', base_url: 'https://api.openai.com/v1', needs_key: true },
  { name: 'ollama', base_url: 'http://localhost:11434/v1', needs_key: false },
  { name: 'azure', base_url: '', needs_key: true },
  { name: 'custom-openai', base_url: '', needs_key: false },
];

const UNCONFIGURED: AISettings = {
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

const OPENAI: AISettings = {
  ...UNCONFIGURED,
  provider: 'openai',
  base_url: 'https://api.openai.com/v1',
  model: 'gpt-5',
  api_key: { set: true, source: 'keychain', last4: 'a1b2' },
  remote_host: 'api.openai.com',
  capabilities: { tools: true, parallel_tools: true, context_window: 128000, cache: true },
};

const MEASURED: AICapabilities = {
  tools: true,
  parallel_tools: false,
  context_window: 128000,
  cache: true,
  tested_at: new Date().toISOString(),
};

interface SeenRequest {
  method: string;
  url: URL;
  body?: AISettingsUpdate;
}

/**
 * A server with the AI routes, or without them when settings is null. A PUT
 * applies the update the way the server does for the fields these tests use:
 * a new provider has its own key, and its default endpoint unless the body
 * names one.
 */
function fakeServer(
  settings: AISettings | null,
  test: () => Response = () => jsonResponse(MEASURED)
) {
  let current = settings;
  const requests: SeenRequest[] = [];
  const fetchMock = vi.fn(async (input: RequestInput, init?: RequestInit) => {
    const url = new URL(readRequestUrl(input), 'http://localhost');
    const method = init?.method ?? 'GET';
    const body =
      typeof init?.body === 'string' ? (JSON.parse(init.body) as AISettingsUpdate) : undefined;
    requests.push({ method, url, body });

    if (url.pathname === '/api/projects') {
      return jsonResponse({
        projects: [{ id: PROJECT_ID, name: 'Checkout agents', created_at: '', updated_at: '' }],
      });
    }
    if (url.pathname === '/api/health') {
      return jsonResponse({ status: 'ok', version: 'test', ai: current !== null });
    }
    if (!current) {
      return jsonResponse({ code: 'not_found', message: 'Resource not found' }, 404);
    }
    if (url.pathname === '/api/ai/settings' && method === 'PUT' && body) {
      const { api_key: key, consent_host: consentHost, ...fields } = body;
      const next: AISettings = { ...current, ...fields };
      if (fields.provider !== undefined && fields.provider !== current.provider) {
        next.api_key = { set: false };
        next.base_url =
          fields.base_url ?? PROVIDERS.find((p) => p.name === fields.provider)?.base_url ?? '';
      }
      if (key !== undefined) {
        next.api_key = key ? { set: true, source: 'keychain', last4: key.slice(-4) } : { set: false };
      }
      if (consentHost) {
        next.consent_required = false;
      }
      current = next;
      return jsonResponse(current);
    }
    if (url.pathname === '/api/ai/settings') {
      return jsonResponse(current);
    }
    if (url.pathname === '/api/ai/settings/test' && method === 'POST') {
      return test();
    }
    if (url.pathname === '/api/ai/semantic') {
      return jsonResponse({ code: 'internal_error', message: 'Not part of these tests' }, 500);
    }
    throw new Error(`Unhandled request: ${method} ${url.pathname}`);
  });
  vi.stubGlobal('fetch', fetchMock);

  const sent = (method: string, pathname: string) =>
    requests.filter((request) => request.method === method && request.url.pathname === pathname);
  return { requests, sent };
}

async function renderAISection() {
  const view = renderTraceRoutes([`/settings?project_id=${PROJECT_ID}`]);
  const heading = await screen.findByRole('heading', { name: 'AI' });
  const section = heading.closest('section');
  if (!section) {
    throw new Error('The AI heading has no section');
  }
  return { ...view, section: within(section) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe('AISettingsSection', () => {
  it('does not show on a server without the AI routes', async () => {
    const { requests } = fakeServer(null);
    const { queryClient } = renderTraceRoutes([`/settings?project_id=${PROJECT_ID}`]);

    await screen.findByRole('heading', { name: 'Appearance' });
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(requests.filter(({ url }) => url.pathname.startsWith('/api/ai/'))).toEqual([]);

    expect(screen.queryByRole('heading', { name: 'AI' })).not.toBeInTheDocument();
    expect(screen.queryByLabelText('Provider')).not.toBeInTheDocument();
  });

  it('shows a load error with Retry when the settings fail to load', async () => {
    const user = userEvent.setup();
    let fail = true;
    const fetchMock = vi.fn(async (input: RequestInput) => {
      const url = new URL(readRequestUrl(input), 'http://localhost');
      if (url.pathname === '/api/health') {
        return jsonResponse({ status: 'ok', version: 'test', ai: true });
      }
      if (url.pathname === '/api/ai/settings') {
        return fail
          ? jsonResponse({ code: 'internal_error', message: 'Failed to handle the AI settings' }, 500)
          : jsonResponse(OPENAI);
      }
      throw new Error(`Unhandled request: ${url.pathname}`);
    });
    vi.stubGlobal('fetch', fetchMock);
    const { section } = await renderAISection();

    expect(await section.findByRole('alert')).toHaveTextContent(
      'The AI settings failed to load: Failed to handle the AI settings'
    );
    fail = false;
    await user.click(section.getByRole('button', { name: 'Retry' }));

    expect(await section.findByLabelText('Model')).toHaveValue('gpt-5');
    expect(section.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('offers the providers when no model is configured and prefills each default base URL', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(UNCONFIGURED);
    const { section } = await renderAISection();

    expect(section.getByText('No model configured')).toBeInTheDocument();
    expect(section.queryByLabelText('Model')).not.toBeInTheDocument();
    expect(section.getByRole('button', { name: 'Test connection' })).toBeDisabled();

    await user.selectOptions(section.getByLabelText('Provider'), 'openai');
    expect(section.getByLabelText('Base URL')).toHaveValue('https://api.openai.com/v1');
    expect(section.getByLabelText('Base URL')).not.toHaveAttribute('readonly');
    expect(section.getByLabelText('API key')).toHaveAttribute('type', 'password');

    await user.selectOptions(section.getByLabelText('Provider'), 'anthropic');
    expect(section.getByLabelText('Base URL')).toHaveValue('https://api.anthropic.com');
    expect(section.getByLabelText('Base URL')).toHaveAttribute('readonly');

    await user.selectOptions(section.getByLabelText('Provider'), 'ollama');
    expect(section.getByLabelText('Base URL')).toHaveValue('http://localhost:11434/v1');
    expect(section.queryByLabelText('API key')).not.toBeInTheDocument();
    await user.type(section.getByLabelText('Model'), 'llama3.2');
    await user.click(section.getByRole('button', { name: 'Save' }));

    // The server gives a new provider its default base URL.
    await waitFor(() => expect(section.getByRole('status')).toHaveTextContent('Saved.'));
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { provider: 'ollama', model: 'llama3.2' },
    ]);
    expect(section.queryByText('No model configured')).not.toBeInTheDocument();
  });

  it('needs a base URL, and no key, for a custom endpoint', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(UNCONFIGURED);
    const { section } = await renderAISection();
    const custom = within(section.getByRole('group', { name: 'Custom endpoint' }));
    expect(custom.getAllByRole('option').map((option) => option.textContent)).toEqual([
      'OpenAI-compatible',
    ]);

    await user.selectOptions(section.getByLabelText('Provider'), 'Azure OpenAI');
    expect(section.getByLabelText('Base URL')).toHaveAccessibleDescription(
      'Example: https://<resource>.openai.azure.com/openai/v1'
    );
    await user.selectOptions(section.getByLabelText('Provider'), 'OpenAI-compatible');
    await user.type(section.getByLabelText('Model'), 'glm-5');
    expect(section.getByLabelText('Base URL')).toBeRequired();
    expect(section.getByRole('button', { name: 'Test connection' })).toBeDisabled();
    await user.click(section.getByRole('button', { name: 'Save' }));
    expect(sent('PUT', '/api/ai/settings')).toHaveLength(0);

    await user.type(section.getByLabelText('Base URL'), 'https://one.example.com/v1');
    await user.type(section.getByLabelText('API key'), 'sk-test-continua-5678');
    await user.click(section.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(section.getByRole('status')).toHaveTextContent('Saved.'));
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      {
        provider: 'custom-openai',
        base_url: 'https://one.example.com/v1',
        model: 'glm-5',
        api_key: 'sk-test-continua-5678',
      },
    ]);
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(/ends in ••••5678/);

    await user.type(section.getByLabelText('Base URL'), '/other');
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(/Save to see/);
  });

  it('drops a typed key for another provider or another server', async () => {
    const user = userEvent.setup();
    fakeServer(UNCONFIGURED);
    const { section } = await renderAISection();
    const type = async (label: string, text: string) => {
      await user.clear(section.getByLabelText(label));
      await user.type(section.getByLabelText(label), text);
    };

    await user.selectOptions(section.getByLabelText('Provider'), 'Azure OpenAI');
    await type('API key', 'azure-key');
    await type('Base URL', 'https://one.example.com/v1');
    expect(section.getByLabelText('API key')).toHaveValue('azure-key');

    await type('API key', 'key-of-one');
    await user.type(section.getByLabelText('Base URL'), '/more');
    expect(section.getByLabelText('API key')).toHaveValue('key-of-one');
    await type('Base URL', 'http://one.example.com/v1');
    expect(section.getByLabelText('API key')).toHaveValue('');

    await type('API key', 'key-over-http');
    await user.selectOptions(section.getByLabelText('Provider'), 'OpenAI');
    expect(section.getByLabelText('API key')).toHaveValue('');
  });

  it('starts a new provider with no model, and a switch back restores the saved values', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({ ...OPENAI, fast_model: 'gpt-5-mini' });
    const { section } = await renderAISection();

    await user.selectOptions(section.getByLabelText('Provider'), 'ollama');
    expect(section.getByLabelText('Base URL')).toHaveValue('http://localhost:11434/v1');
    expect(section.getByLabelText('Model')).toHaveValue('');
    expect(section.getByLabelText('Fast model')).toHaveValue('');

    await user.selectOptions(section.getByLabelText('Provider'), 'openai');
    expect(section.getByLabelText('Base URL')).toHaveValue('https://api.openai.com/v1');
    expect(section.getByLabelText('Model')).toHaveValue('gpt-5');
    expect(section.getByLabelText('Fast model')).toHaveValue('gpt-5-mini');
    expect(section.getByRole('button', { name: 'Save' })).toBeDisabled();

    await user.selectOptions(section.getByLabelText('Provider'), 'ollama');
    await user.clear(section.getByLabelText('Base URL'));
    await user.type(section.getByLabelText('Base URL'), 'http://192.168.1.9:11434/v1');
    await user.type(section.getByLabelText('Model'), 'llama3.2');
    await user.click(section.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(section.getByRole('status')).toHaveTextContent('Saved.'));
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      {
        provider: 'ollama',
        base_url: 'http://192.168.1.9:11434/v1',
        model: 'llama3.2',
        fast_model: '',
      },
    ]);
    expect(section.getByLabelText('Base URL')).toHaveValue('http://192.168.1.9:11434/v1');
  });

  it('keeps a model that the environment sets when the provider changes', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({ ...OPENAI, from_env: ['model'] });
    const { section } = await renderAISection();

    await user.selectOptions(section.getByLabelText('Provider'), 'ollama');
    expect(section.getByLabelText('Model')).toHaveValue('gpt-5');
    await user.click(section.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(sent('PUT', '/api/ai/settings')).toHaveLength(1));
    expect(sent('PUT', '/api/ai/settings')[0].body).toEqual({ provider: 'ollama' });
  });

  it('shows the key state of the saved provider only', async () => {
    const user = userEvent.setup();
    fakeServer({
      ...OPENAI,
      from_env: ['api_key'],
      api_key: { set: true, source: 'env', last4: '9xyz' },
    });
    const { section } = await renderAISection();
    expect(section.getByLabelText('API key')).toHaveAttribute('readonly');

    await user.selectOptions(section.getByLabelText('Provider'), 'anthropic');
    expect(section.getByLabelText('API key')).not.toHaveAttribute('readonly');
    expect(section.getByLabelText('API key')).toHaveAttribute('placeholder', 'Paste the API key');
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(
      'Save to see whether this provider already has a key.'
    );

    await user.selectOptions(section.getByLabelText('Provider'), 'openai');
    expect(section.getByLabelText('API key')).toHaveAttribute('readonly');
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(
      'Set from the environment, ends in ••••9xyz.'
    );
  });

  it('explains a key that the environment sets for the new provider', async () => {
    const user = userEvent.setup();
    fakeServer(OPENAI);
    const { section } = await renderAISection();
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse(
          { code: 'set_by_env', message: 'the environment sets this AI setting: api_key' },
          409
        )
      )
    );

    await user.selectOptions(section.getByLabelText('Provider'), 'anthropic');
    await user.type(section.getByLabelText('API key'), 'sk-ant-test-0000');
    await user.click(section.getByRole('button', { name: 'Save' }));

    expect(await section.findByRole('alert')).toHaveTextContent(
      'Save failed: an environment variable on the server sets the API key of this provider. Clear the API key field and save again.'
    );
  });

  it('shows the fields that the environment sets as read-only, with a note', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({
      ...OPENAI,
      from_env: ['provider', 'model', 'api_key'],
      api_key: { set: true, source: 'env', last4: '9xyz' },
    });
    const { section } = await renderAISection();

    expect(section.getByLabelText('Provider')).toBeDisabled();
    expect(section.getByLabelText('Provider')).toHaveAccessibleDescription(
      'Set by CONTINUA_AI_PROVIDER'
    );
    expect(section.getByLabelText('Model')).toHaveAttribute('readonly');
    expect(section.getByLabelText('Model')).toHaveAccessibleDescription('Set by CONTINUA_AI_MODEL');
    expect(section.getByLabelText('API key')).toHaveAttribute('readonly');
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(
      'Set from the environment, ends in ••••9xyz.'
    );
    expect(
      section.getByText(
        'Environment variables set the read-only fields. Change them where the server starts.'
      )
    ).toBeInTheDocument();
    expect(section.queryByRole('button', { name: 'Remove stored key' })).not.toBeInTheDocument();

    expect(section.getByLabelText('Base URL')).not.toHaveAttribute('readonly');
    await user.type(section.getByLabelText('Fast model'), 'gpt-5-mini');
    await user.click(section.getByRole('button', { name: 'Save' }));

    await waitFor(() => expect(sent('PUT', '/api/ai/settings')).toHaveLength(1));
    expect(sent('PUT', '/api/ai/settings')[0].body).toEqual({ fast_model: 'gpt-5-mini' });
  });

  it('shows only the end of a stored key and never shows a new key back', async () => {
    const user = userEvent.setup();
    const newKey = 'sk-test-continua-new-key-5678';
    const { requests, sent } = fakeServer(OPENAI);
    const { queryClient, section } = await renderAISection();

    const keyInput = section.getByLabelText('API key');
    expect(keyInput).toHaveAttribute('type', 'password');
    expect(keyInput).toHaveAttribute('autocomplete', 'new-password');
    expect(keyInput).toHaveAttribute('data-1p-ignore');
    expect(keyInput).toHaveAttribute('data-lpignore');
    expect(keyInput).toHaveValue('');
    expect(keyInput).toHaveAccessibleDescription('Set from the OS keychain, ends in ••••a1b2.');

    await user.type(keyInput, newKey);
    await user.click(section.getByRole('button', { name: 'Save' }));

    await waitFor(() =>
      expect(section.getByLabelText('API key')).toHaveAccessibleDescription(
        'Set from the OS keychain, ends in ••••5678.'
      )
    );
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { api_key: newKey },
    ]);
    expect(section.getByLabelText('API key')).toHaveValue('');
    expect(document.body.textContent).not.toContain(newKey);
    expect(requests.every((request) => !request.url.href.includes(newKey))).toBe(true);
    expect(JSON.stringify({ ...window.localStorage })).not.toContain(newKey);
    expect(JSON.stringify({ ...window.sessionStorage })).not.toContain(newKey);
    expect(
      JSON.stringify(queryClient.getQueryCache().getAll().map((query) => query.state))
    ).not.toContain(newKey);
  });

  it('removes a stored key after a confirmation', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(OPENAI);
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Remove stored key' }));
    expect(section.getByText('Remove the key from the OS keychain?')).toBeInTheDocument();
    await user.click(section.getByRole('button', { name: 'Cancel' }));
    expect(sent('PUT', '/api/ai/settings')).toHaveLength(0);

    await user.click(section.getByRole('button', { name: 'Remove stored key' }));
    await user.click(section.getByRole('button', { name: 'Remove' }));

    await waitFor(() =>
      expect(section.getByRole('status')).toHaveTextContent('The key is removed.')
    );
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { api_key: '' },
    ]);
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription('No key saved.');
    expect(section.queryByRole('button', { name: 'Remove stored key' })).not.toBeInTheDocument();
  });

  it('saves the changes, tests the connection and shows what the model can do', async () => {
    const user = userEvent.setup();
    const { requests } = fakeServer(OPENAI);
    const { section } = await renderAISection();

    expect(section.getByText(/^Not tested yet/)).toBeInTheDocument();
    await user.clear(section.getByLabelText('Model'));
    await user.type(section.getByLabelText('Model'), 'gpt-5.1');
    await user.click(section.getByRole('button', { name: 'Test connection' }));

    await waitFor(() =>
      expect(section.getByRole('status')).toHaveTextContent('The connection works.')
    );
    expect(
      requests
        .filter((request) => request.url.pathname.startsWith('/api/ai/') && request.method !== 'GET')
        .map((request) => `${request.method} ${request.url.pathname}`)
    ).toEqual(['PUT /api/ai/settings', 'POST /api/ai/settings/test']);
    expect(section.getByText('Tool calls').parentElement).toHaveTextContent('Tool callsYes');
    expect(section.getByText('Parallel tool calls').parentElement).toHaveTextContent(
      'Parallel tool callsNo'
    );
    expect(section.queryByText(/does not call tools/)).not.toBeInTheDocument();
  });

  it('shows what the fast model can do beside the model', async () => {
    const user = userEvent.setup();
    const fast = { tools: false, parallel_tools: false, context_window: 4096, cache: false };
    fakeServer({ ...OPENAI, fast_model: 'gpt-5-mini', fast_capabilities: fast }, () =>
      jsonResponse({ ...MEASURED, fast_capabilities: { ...fast, tested_at: MEASURED.tested_at } })
    );
    const { section } = await renderAISection();
    expect(section.getAllByText(/^Not tested yet/)).toHaveLength(2);

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    expect(
      await section.findByText('This model does not call tools. It can only summarize.')
    ).toBeInTheDocument();
    expect(section.getByText('Fast model gpt-5-mini')).toBeInTheDocument();
    expect(section.getAllByText('Context window').map((label) => label.parentElement?.textContent)).toEqual([
      'Context window128,000 tokens',
      'Context window4,096 tokens',
    ]);
  });

  it('shows what the model can do when only the test of the fast model fails', async () => {
    const user = userEvent.setup();
    const settings: AISettings = { ...OPENAI, fast_model: 'gpt-5-mini' };
    fakeServer(settings, () => {
      settings.capabilities = MEASURED;
      return jsonResponse(
        { code: 'provider_error', message: 'the fast model gpt-5-mini: no such model' },
        502
      );
    });
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    expect(await section.findByText('Tool calls')).toBeInTheDocument();
    expect(section.getByRole('alert')).toHaveTextContent('the fast model gpt-5-mini');
  });

  it('shows the provider error when the test fails', async () => {
    const user = userEvent.setup();
    fakeServer(OPENAI, () =>
      jsonResponse(
        { code: 'provider_error', message: 'the model provider failed: 401 invalid API key' },
        502
      )
    );
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    expect(await section.findByRole('alert')).toHaveTextContent(
      'Test failed: the model provider failed: 401 invalid API key'
    );
    expect(section.getByRole('status')).toHaveTextContent('');
    expect(section.getByText(/^Not tested yet/)).toBeInTheDocument();
  });

  it('does not test when saving the changes fails', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(OPENAI);
    const { section } = await renderAISection();
    await user.clear(section.getByLabelText('Base URL'));
    await user.type(section.getByLabelText('Base URL'), 'ftp://example.com');
    const failing = vi.fn(async () =>
      jsonResponse({ code: 'invalid_setting', message: 'invalid AI setting: base_url' }, 400)
    );
    vi.stubGlobal('fetch', failing);

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    expect(await section.findByRole('alert')).toHaveTextContent(
      'Save failed: invalid AI setting: base_url'
    );
    expect(failing).toHaveBeenCalledTimes(1);
    expect(sent('POST', '/api/ai/settings/test')).toHaveLength(0);
  });

  it('warns when the model does not call tools', async () => {
    const user = userEvent.setup();
    fakeServer(OPENAI, () => jsonResponse({ ...MEASURED, tools: false }));
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    expect(
      await section.findByText(
        'This model does not call tools. The trace copilot can only summarize, and Investigate stays off.'
      )
    ).toBeInTheDocument();
  });

  it('asks for consent naming the host and the project before the first test of a remote host', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({ ...OPENAI, consent_required: true });
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));
    let dialog = await screen.findByRole('dialog', { name: 'Send data to api.openai.com?' });
    expect(await within(dialog).findByText('Checkout agents')).toBeInTheDocument();
    expect(dialog).toHaveTextContent('The connection test sends your API key to api.openai.com.');
    expect(dialog).toHaveTextContent(
      'The consent covers this host for all projects, not only Checkout agents.'
    );
    expect(dialog).toHaveTextContent('Redaction is on for Checkout agents');

    await user.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(section.getByRole('button', { name: 'Test connection' })).toHaveFocus();
    expect(sent('PUT', '/api/ai/settings')).toHaveLength(0);
    expect(sent('POST', '/api/ai/settings/test')).toHaveLength(0);

    await user.click(section.getByRole('button', { name: 'Test connection' }));
    dialog = await screen.findByRole('dialog', { name: 'Send data to api.openai.com?' });
    await user.click(within(dialog).getByRole('button', { name: 'Agree and test' }));

    await waitFor(() =>
      expect(section.getByRole('status')).toHaveTextContent('The connection works.')
    );
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { consent_host: 'api.openai.com' },
    ]);
    expect(sent('POST', '/api/ai/settings/test')).toHaveLength(1);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(section.getByRole('button', { name: 'Test connection' })).toHaveFocus();
  });

  it('does not mention an API key in the consent for a host without one', async () => {
    const user = userEvent.setup();
    fakeServer({
      ...OPENAI,
      provider: 'ollama',
      base_url: 'http://192.168.1.9:11434/v1',
      model: 'llama3.2',
      api_key: { set: false },
      remote_host: '192.168.1.9',
      consent_required: true,
    });
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));

    const dialog = await screen.findByRole('dialog', { name: 'Send data to 192.168.1.9?' });
    expect(dialog).toHaveTextContent('the AI features can send trace data to 192.168.1.9');
    expect(dialog).not.toHaveTextContent('API key');
  });

  it('asks for consent when the server says the test needs it', async () => {
    const user = userEvent.setup();
    let consented = false;
    const { sent } = fakeServer(OPENAI, () =>
      consented
        ? jsonResponse(MEASURED)
        : jsonResponse(
            { code: 'consent_required', message: 'the user has not agreed to send data' },
            409
          )
    );
    const { section } = await renderAISection();

    await user.click(section.getByRole('button', { name: 'Test connection' }));
    const dialog = await screen.findByRole('dialog', { name: 'Send data to api.openai.com?' });
    expect(section.queryByRole('alert')).not.toBeInTheDocument();

    consented = true;
    await user.click(within(dialog).getByRole('button', { name: 'Agree and test' }));

    await waitFor(() => expect(sent('POST', '/api/ai/settings/test')).toHaveLength(2));
    expect(sent('PUT', '/api/ai/settings')[0].body).toEqual({ consent_host: 'api.openai.com' });
  });

  it('turns redaction off for the project', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(OPENAI);
    const { section } = await renderAISection();

    const toggle = section.getByRole('checkbox', { name: 'Redact secrets and PII' });
    expect(toggle).toBeChecked();
    expect(toggle).toHaveAccessibleDescription(/API keys, tokens, passwords/);

    await user.click(toggle);

    await waitFor(() => expect(toggle).not.toBeChecked());
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { redact: false },
    ]);
  });

  it('turns the tracing of AI runs on', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer(OPENAI);
    const { section } = await renderAISection();

    const toggle = section.getByRole('checkbox', { name: 'Trace AI runs' });
    expect(toggle).not.toBeChecked();
    expect(toggle).toHaveAccessibleDescription(
      /project continua-ai.*holds no question, answer or recorded data/
    );
    await user.click(toggle);

    await waitFor(() => expect(toggle).toBeChecked());
    expect(sent('PUT', '/api/ai/settings').map((request) => request.body)).toEqual([
      { trace_runs: true },
    ]);
  });

  it('shows the server message when a change comes from another machine', async () => {
    const user = userEvent.setup();
    fakeServer(OPENAI);
    const { section } = await renderAISection();
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        jsonResponse(
          {
            code: 'remote_change',
            message: 'AI settings change only from this machine, or with CONTINUA_AUTH_TOKEN set',
          },
          403
        )
      )
    );

    await user.click(section.getByRole('checkbox', { name: 'Redact secrets and PII' }));

    expect(await section.findByRole('alert')).toHaveTextContent(
      'Changing redaction failed: AI settings change only from this machine, or with CONTINUA_AUTH_TOKEN set'
    );
    expect(section.getByRole('checkbox', { name: 'Redact secrets and PII' })).toBeChecked();
  });
});
