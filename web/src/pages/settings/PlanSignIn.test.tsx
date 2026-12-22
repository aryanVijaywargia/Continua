import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { AIProviders, AISettings } from '../../api/client';
import { jsonResponse, readRequestUrl, renderTraceRoutes, type RequestInput } from '../testUtils';

const AUTHORIZE_URL = 'https://auth.example.com/authorize?state=s1';

const PROVIDERS: AIProviders['providers'] = [
  { name: 'openai', base_url: 'https://api.openai.com/v1', needs_key: true },
  { name: 'chatgpt', base_url: 'https://api.openai.com/v1', needs_key: false, sign_in: 'plan' },
  { name: 'openrouter', base_url: 'https://openrouter.ai/api/v1', needs_key: true, sign_in: 'key' },
];

type SignIn = AIProviders['sign_ins'][number];

const SIGNED_OUT: SignIn = { provider: 'chatgpt', pending: false, state: 'signed_out' };
const SIGNED_IN: SignIn = {
  provider: 'chatgpt',
  pending: false,
  state: 'signed_in',
  email: 'ada@example.com',
};

/** A server whose sign-in the test finishes with finish. */
function fakeServer({
  signIn = SIGNED_OUT,
  here = true,
  revoked = true,
  provider = '',
}: { signIn?: SignIn; here?: boolean; revoked?: boolean; provider?: string } = {}) {
  let plan = signIn;
  const models = { ids: ['plan-large'], fail: false };
  let openRouter: SignIn = { provider: 'openrouter', pending: false };
  const sent: string[] = [];
  const change = (name: string, next: Partial<SignIn>) => {
    if (name === 'chatgpt') {
      plan = { ...plan, error: undefined, ...next };
    } else {
      openRouter = { ...openRouter, error: undefined, ...next };
    }
  };
  const settings = (): AISettings => ({
    provider,
    base_url: provider ? 'https://api.openai.com/v1' : '',
    model: '',
    fast_model: '',
    from_env: [],
    api_key:
      provider && plan.state === 'signed_in' ? { set: true, source: 'sign_in' } : { set: false },
    redact: true,
    remote_host: '',
    consent_required: false,
    daily_token_cap: 2000000,
    trace_runs: false,
    providers: PROVIDERS,
  });
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const { pathname: path, search } = new URL(readRequestUrl(input), 'http://localhost');
      const method = init?.method ?? 'GET';
      if (method !== 'GET') {
        sent.push(`${method} ${path}${search}`);
      }
      const name = path.split('/')[4];
      if (path.endsWith('/sign-in') && method === 'POST') {
        change(name, { pending: true });
        return jsonResponse({ authorize_url: AUTHORIZE_URL });
      }
      if (path.endsWith('/sign-in')) {
        change(name, { pending: false });
      }
      if (path.endsWith('/sign-out')) {
        change(name, { state: 'signed_out', email: undefined });
        return jsonResponse({ revoked });
      }
      if (path.endsWith('/models')) {
        return models.fail
          ? jsonResponse({ code: 'provider_error', message: 'try later' }, 502)
          : jsonResponse({ models: models.ids.map((id) => ({ id, name: id })) });
      }
      if (path === '/api/health') {
        return jsonResponse({ status: 'ok', version: 'test', ai: true });
      }
      if (path === '/api/ai/settings') {
        return jsonResponse(settings());
      }
      if (path.startsWith('/api/ai/providers')) {
        return jsonResponse({
          providers: PROVIDERS,
          keys: [],
          env_chat_key: false,
          sign_ins: [plan, openRouter],
          sign_in_here: here,
        });
      }
      return jsonResponse({ code: 'internal_error', message: 'Not part of these tests' }, 500);
    })
  );
  return { finish: change, models, sent };
}

/** The tab that the page opens for the provider. */
function stubTab() {
  const tab = { opener: window as Window | null, location: { href: '' }, close: vi.fn() };
  vi.stubGlobal('open', vi.fn(() => tab));
  return tab;
}

async function renderCard() {
  renderTraceRoutes(['/settings']);
  return within(await screen.findByRole('region', { name: 'ChatGPT plan' }));
}

const continueButton = { name: 'Continue with ChatGPT' };

afterEach(() => {
  vi.unstubAllGlobals();
  window.localStorage.clear();
  window.sessionStorage.clear();
});

describe('PlanSignIn', () => {
  it('signs in in another tab and shows the account', async () => {
    const user = userEvent.setup();
    const { finish, sent } = fakeServer();
    const tab = stubTab();
    const card = await renderCard();
    expect(card.getByRole('heading')).toHaveTextContent('Use your ChatGPT plan');
    expect(card.getByRole('button', continueButton)).toHaveAttribute('data-oai-siwc-button');

    await user.click(card.getByRole('button', continueButton));
    expect(await card.findByRole('status')).toHaveTextContent('Finish the sign-in in the other tab.');
    expect(tab.location.href).toBe(AUTHORIZE_URL);
    expect(tab.opener).toBeNull();
    expect(card.getByRole('link', { name: 'Open the sign-in page again' })).toHaveAttribute(
      'href',
      AUTHORIZE_URL
    );

    finish('chatgpt', { ...SIGNED_IN });
    expect(await card.findByText(/ada@example\.com/, {}, { timeout: 3000 })).toBeInTheDocument();
    expect(card.queryByRole('button', continueButton)).not.toBeInTheDocument();
    expect(card.getByRole('link', { name: 'Manage usage' })).toHaveAttribute(
      'href',
      'https://chatgpt.com/settings/usage'
    );
    expect(await screen.findByText(/You are signed in\. To use your plan/)).toBeInTheDocument();
    expect(sent).toEqual(['POST /api/ai/providers/chatgpt/sign-in']);
  });

  it('cancels a sign-in, and says nothing of a success', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer();
    stubTab();
    const card = await renderCard();
    await user.click(card.getByRole('button', continueButton));
    await user.click(await card.findByRole('button', { name: 'Cancel' }));

    await waitFor(() => expect(card.getByRole('button', continueButton)).toHaveFocus());
    expect(sent).toContain('DELETE /api/ai/providers/chatgpt/sign-in');
    expect(screen.queryByText(/You are signed in/)).not.toBeInTheDocument();
  });

  it('shows why a sign-in failed', async () => {
    const user = userEvent.setup();
    const { finish } = fakeServer();
    stubTab();
    const card = await renderCard();
    await user.click(card.getByRole('button', continueButton));
    await card.findByRole('status');
    finish('chatgpt', { pending: false, error: 'you did not allow the sign-in' });
    expect(await card.findByRole('alert', {}, { timeout: 3000 })).toHaveTextContent(
      'The sign-in failed: you did not allow the sign-in'
    );
    expect(card.getByRole('button', continueButton)).toHaveFocus();
    expect(screen.queryByText(/You are signed in/)).not.toBeInTheDocument();
  });

  it('claims no success when the account has no plan to use', async () => {
    const user = userEvent.setup();
    const { finish } = fakeServer();
    stubTab();
    const card = await renderCard();
    await user.click(card.getByRole('button', continueButton));
    await card.findByRole('status');
    finish('chatgpt', { ...SIGNED_IN, state: 'no_plan', message: 'You did not allow the plan.' });
    expect(
      await card.findByText('You did not allow the plan.', {}, { timeout: 3000 })
    ).toBeInTheDocument();
    expect(screen.queryByText(/You are signed in/)).not.toBeInTheDocument();
  });

  it.each(['expired', 'no_plan'] as const)('offers a new sign-in when the state is %s', async (state) => {
    fakeServer({ signIn: { ...SIGNED_IN, state, message: 'What the user has to do.' } });
    const card = await renderCard();
    expect(card.getByText('What the user has to do.')).toBeInTheDocument();
    expect(card.getByRole('button', continueButton)).toBeInTheDocument();
    expect(card.getByRole('button', { name: 'Sign out' })).toBeInTheDocument();
  });

  it('says when OpenAI did not confirm a sign-out', async () => {
    const user = userEvent.setup();
    fakeServer({ signIn: SIGNED_IN, revoked: false });
    const card = await renderCard();
    await user.click(card.getByRole('button', { name: 'Sign out' }));
    expect(await card.findByRole('button', continueButton)).toBeInTheDocument();
    expect(screen.getByText(/OpenAI did not confirm it/)).toBeInTheDocument();
  });

  it('offers another account when none is signed in', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({ signIn: { ...SIGNED_IN, registered: true } });
    stubTab();
    const card = await renderCard();
    const another = { name: 'Use another account' };
    expect(card.queryByRole('button', another)).not.toBeInTheDocument();
    await user.click(card.getByRole('button', { name: 'Sign out' }));
    await user.click(await card.findByRole('button', another));
    await card.findByRole('status');
    expect(sent).toContain('POST /api/ai/providers/chatgpt/sign-in?new_account=true');
  });

  it('offers no sign-in to a browser on another machine', async () => {
    fakeServer({ here: false });
    const card = await renderCard();
    expect(card.queryByRole('button')).not.toBeInTheDocument();
    expect(card.getByText(/Use an API key here/)).toBeInTheDocument();
  });

  it('signs in with OpenRouter from the dialog for a key', async () => {
    const user = userEvent.setup();
    const { finish, sent } = fakeServer();
    const tab = stubTab();
    await renderCard();
    await user.click(screen.getByRole('button', { name: 'Add a provider' }));
    const dialog = within(screen.getByRole('dialog', { name: 'Add a provider' }));
    await user.selectOptions(dialog.getByLabelText('Provider'), 'OpenAI');
    expect(dialog.queryByRole('button', { name: /Sign in/ })).not.toBeInTheDocument();
    await user.selectOptions(dialog.getByLabelText('Provider'), 'OpenRouter');
    await user.click(dialog.getByRole('button', { name: 'Sign in with OpenRouter' }));
    await dialog.findByRole('status');
    expect(tab.location.href).toBe(AUTHORIZE_URL);

    finish('openrouter', { pending: false, error: 'you did not allow the sign-in' });
    await waitFor(
      () => expect(dialog.getByRole('button', { name: 'Sign in with OpenRouter' })).toHaveFocus(),
      { timeout: 3000 }
    );
    await user.keyboard('{Enter}');
    await dialog.findByRole('status');
    finish('openrouter', { pending: false });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument(), {
      timeout: 3000,
    });
    expect(sent).toEqual(Array(2).fill('POST /api/ai/providers/openrouter/sign-in'));
  });

  it('shows who pays in the form, and asks for the models only when the user wants one', async () => {
    const user = userEvent.setup();
    const { sent } = fakeServer({ signIn: SIGNED_IN, provider: 'chatgpt' });
    await renderCard();
    const model = await screen.findByRole('combobox', { name: 'Model' });
    expect(screen.queryByLabelText('Base URL')).not.toBeInTheDocument();
    expect(screen.getByText('Using ChatGPT plan')).toBeInTheDocument();
    expect(sent).toEqual([]);

    await user.click(model);
    expect(await screen.findAllByText('Models of your plan: plan-large')).not.toHaveLength(0);
    expect(sent).toEqual(['POST /api/ai/providers/chatgpt/models']);
  });

  it('asks for the models again after an error, and after a change of account', async () => {
    const user = userEvent.setup();
    const { finish, models, sent } = fakeServer({ signIn: SIGNED_IN, provider: 'chatgpt' });
    stubTab();
    const card = await renderCard();
    models.fail = true;
    await user.click(await screen.findByRole('combobox', { name: 'Model' }));
    expect(await screen.findAllByText(/did not load/)).not.toHaveLength(0);
    models.fail = false;
    await user.tab();
    await user.click(screen.getByRole('combobox', { name: 'Model' }));
    expect(await screen.findAllByText('Models of your plan: plan-large')).not.toHaveLength(0);

    await user.click(card.getByRole('button', { name: 'Sign out' }));
    await user.click(await card.findByRole('button', continueButton));
    await card.findByRole('status');
    models.ids = ['plan-of-another-account'];
    finish('chatgpt', { ...SIGNED_IN });
    expect(await card.findByText(/ada@example\.com/, {}, { timeout: 3000 })).toBeInTheDocument();
    const calls = sent.length;
    await user.click(await screen.findByRole('combobox', { name: 'Model' }));
    expect(
      await screen.findAllByText('Models of your plan: plan-of-another-account')
    ).not.toHaveLength(0);
    expect(sent).toHaveLength(calls + 1);
  });
});
