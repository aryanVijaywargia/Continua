import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AISettings, SemanticSettings, SemanticSettingsUpdate } from '../../api/client';
import { jsonResponse, readRequestUrl, renderTraceRoutes, type RequestInput } from '../testUtils';

const PROJECT_ID = '123e4567-e89b-12d3-a456-426614174000';

const AI_SETTINGS: AISettings = {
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
  providers: [],
};

const OFF: SemanticSettings = {
  supported: true,
  enabled: false,
  provider: '',
  base_url: '',
  model: '',
  key_set: false,
  remote_host: '',
  consent_required: false,
  providers: [
    {
      name: 'openai',
      base_url: 'https://api.openai.com/v1',
      needs_key: true,
      embedding_model: 'text-embedding-3-small',
    },
    {
      name: 'ollama',
      base_url: 'http://localhost:11434/v1',
      needs_key: false,
      embedding_model: 'nomic-embed-text',
    },
    { name: 'custom-openai', base_url: '', needs_key: false, embedding_model: '' },
  ],
  index: {
    stored: false,
    documents: 0,
    skipped_documents: 0,
    coverage: 0,
    remaining_documents: 1200,
    remaining_tokens: 300000,
  },
  daily_token_cap: 2000000,
  tokens_today: 1500,
};

const ON: SemanticSettings = {
  ...OFF,
  enabled: true,
  provider: 'ollama',
  base_url: 'http://localhost:11434/v1',
  model: 'nomic-embed-text',
  index: {
    stored: true,
    documents: 900,
    skipped_documents: 2,
    coverage: 0.999,
    remaining_documents: 1,
    remaining_tokens: 250,
  },
};

/** A server whose PUT merges the body, and asks for consent for OpenAI until the body has it. */
function fakeServer(settings: SemanticSettings | null) {
  let current = settings;
  const sent: { method: string; body?: SemanticSettingsUpdate }[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const url = new URL(readRequestUrl(input), 'http://localhost');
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
      if (url.pathname === '/api/ai/settings') {
        return jsonResponse(AI_SETTINGS);
      }
      const method = init?.method ?? 'GET';
      if (method === 'PUT') {
        const body = JSON.parse(init?.body as string) as SemanticSettingsUpdate;
        sent.push({ method, body });
        const { api_key: key, consent_host: consentHost, ...fields } = body;
        current = { ...current, ...fields, key_set: current.key_set || Boolean(key) };
        if (fields.provider === 'openai') {
          current = { ...current, remote_host: 'api.openai.com', consent_required: true };
        }
        if (consentHost) {
          current = { ...current, consent_required: false };
        }
      } else if (method === 'DELETE') {
        expect(url.pathname).toBe('/api/ai/semantic/index');
        sent.push({ method });
        current = { ...current, index: OFF.index };
      }
      return jsonResponse(current);
    })
  );
  return sent;
}

async function renderSection() {
  renderTraceRoutes([`/settings?project_id=${PROJECT_ID}`]);
  const heading = await screen.findByRole('heading', { name: 'Semantic search' });
  return within(heading.closest('section')!);
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('SemanticSearchSection', () => {
  it('does not show on a server without the AI preview', async () => {
    fakeServer(null);
    renderTraceRoutes([`/settings?project_id=${PROJECT_ID}`]);
    await screen.findByRole('heading', { name: 'Operations' });
    expect(screen.queryByRole('heading', { name: 'Semantic search' })).not.toBeInTheDocument();
  });

  it('turns on with the defaults of a hosted provider after the consent', async () => {
    const user = userEvent.setup();
    const sent = fakeServer(OFF);
    const section = await renderSection();
    expect(section.getByText(/About 1,200 documents are left, or 300.0K tokens/)).toBeInTheDocument();
    expect(section.getByText('1.5K of 2.0M')).toBeInTheDocument();

    await user.click(section.getByLabelText('Turn on semantic search for all projects'));
    await user.selectOptions(section.getByLabelText('Embedding provider'), 'OpenAI');
    expect(section.getByLabelText('Embedding model')).toHaveValue('text-embedding-3-small');
    await user.type(section.getByLabelText('API key'), 'sk-test-continua-5678');
    await user.click(section.getByRole('button', { name: 'Save' }));

    const dialog = within(await screen.findByRole('dialog', { name: 'Send data to api.openai.com?' }));
    expect(sent).toEqual([
      {
        method: 'PUT',
        body: {
          enabled: true,
          provider: 'openai',
          base_url: 'https://api.openai.com/v1',
          model: 'text-embedding-3-small',
          api_key: 'sk-test-continua-5678',
        },
      },
    ]);
    expect(section.getByLabelText('API key')).toHaveValue('');
    await user.click(dialog.getByRole('button', { name: 'Cancel' }));
    expect(sent).toHaveLength(1);

    await user.click(section.getByRole('button', { name: 'Review' }));
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(section.getByRole('button', { name: 'Review' })).toHaveFocus();

    await user.click(section.getByRole('button', { name: 'Review' }));
    await user.click(screen.getByRole('button', { name: 'Agree' }));
    await waitFor(() => expect(section.getByRole('status')).toHaveTextContent('Saved.'));
    expect(sent[1].body).toEqual({ consent_host: 'api.openai.com' });
    expect(section.queryByRole('button', { name: 'Review' })).not.toBeInTheDocument();
  });

  it('needs a base URL for a custom endpoint, and takes a key', async () => {
    const user = userEvent.setup();
    const sent = fakeServer(OFF);
    const section = await renderSection();
    await user.selectOptions(section.getByLabelText('Embedding provider'), 'OpenAI-compatible');
    expect(section.getByLabelText('API key')).toBeInTheDocument();
    await user.type(section.getByLabelText('Embedding model'), 'bge-m3');
    await user.click(section.getByRole('button', { name: 'Save' }));
    expect(section.getByLabelText('Base URL')).toBeInvalid();
    expect(sent).toHaveLength(0);
    expect(section.getByLabelText('Base URL')).toHaveAccessibleDescription(
      /^Example: https:\/\/models\.example\.com\/v1\. A new URL/
    );
    expect(section.getByLabelText('API key')).toHaveAccessibleDescription(/each server/);
  });

  it('drops a typed key for another provider or another server', async () => {
    const user = userEvent.setup();
    fakeServer(OFF);
    const section = await renderSection();
    const provider = section.getByLabelText('Embedding provider');
    await user.selectOptions(provider, 'OpenAI');
    await user.type(section.getByLabelText('API key'), 'openai-key');
    await user.selectOptions(provider, 'OpenAI-compatible');
    expect(section.getByLabelText('API key')).toHaveValue('');

    await user.type(section.getByLabelText('Base URL'), 'https://one.example.com');
    await user.type(section.getByLabelText('API key'), 'key-of-one');
    await user.type(section.getByLabelText('Base URL'), ':8443');
    expect(section.getByLabelText('API key')).toHaveValue('');
  });

  it('shows why the index stopped, and deletes it after a confirmation', async () => {
    const user = userEvent.setup();
    const sent = fakeServer({ ...ON, index: { ...ON.index, error: 'the daily token cap is used up' } });
    const section = await renderSection();
    expect(section.getByText('99%')).toBeInTheDocument();
    expect(section.getByText(/The index stopped: the daily token cap is used up/)).toBeInTheDocument();
    expect(section.getByText(/The model refused 2 of the documents/)).toBeInTheDocument();

    await user.click(section.getByRole('button', { name: 'Delete index' }));
    expect(sent).toHaveLength(0);
    await user.click(section.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(section.getByText('0%')).toBeInTheDocument());
    expect(sent).toEqual([{ method: 'DELETE' }]);
    expect(section.queryByRole('button', { name: 'Delete index' })).not.toBeInTheDocument();
  });

  it('deletes an index of earlier settings', async () => {
    const user = userEvent.setup();
    const sent = fakeServer({ ...OFF, index: { ...OFF.index, stored: true } });
    const section = await renderSection();
    expect(section.getByText(/The stored index is of earlier settings/)).toBeInTheDocument();
    await user.click(section.getByRole('button', { name: 'Delete index' }));
    await user.click(section.getByRole('button', { name: 'Delete' }));
    await waitFor(() => expect(sent).toEqual([{ method: 'DELETE' }]));
  });

  it('tells that a Postgres store has no semantic search', async () => {
    fakeServer({ ...OFF, supported: false });
    const section = await renderSection();
    expect(section.getByText(/needs the default SQLite store/)).toBeInTheDocument();
    expect(section.queryByRole('button', { name: 'Save' })).not.toBeInTheDocument();
  });
});
