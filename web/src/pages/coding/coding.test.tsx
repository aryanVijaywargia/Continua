import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {
  createMemoryRouter,
  createRoutesFromElements,
  Route,
  RouterProvider,
} from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';
import type { CodingApi, CodingCost, CodingFindingKind } from '../../api/coding';
import { CodingApiContext } from './CodingApiContext';
import { codingRoutes } from './codingRoutes';
import { CHANGE_TEXT } from './fixture/findings';
import { createSampleApi } from './fixture/sampleApi';
import { StartPage } from './StartPage';

// jsdom has no layout, so no way to scroll.
const scrollIntoView = vi.fn();
Element.prototype.scrollIntoView = scrollIntoView;

function open(path: string, api: CodingApi = createSampleApi()) {
  const router = createMemoryRouter(
    createRoutesFromElements(
      <>
        <Route path="/" element={<StartPage />} />
        <Route path="/traces" element={<p>The traces</p>} />
        {codingRoutes}
      </>
    ),
    { initialEntries: [path] }
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <CodingApiContext.Provider value={api}>
        <RouterProvider router={router} />
      </CodingApiContext.Provider>
    </QueryClientProvider>
  );
  return { api, client, router, user: userEvent.setup() };
}

const rowTitles = () =>
  screen.getAllByRole('row').flatMap((row) =>
    within(row)
      .queryAllByRole('link')
      .map((link) => link.textContent)
  );

async function idOf(api: CodingApi, title: string): Promise<string> {
  const { sessions } = await api.listSessions({ q: title });
  return sessions.find((session) => session.title?.includes(title))!.id;
}

async function findingOf(
  api: CodingApi,
  repository: string,
  kind: CodingFindingKind = 'unmarked_failures'
) {
  const { findings } = await api.listFindings();
  return findings.find(
    (finding) => finding.repository.name === repository && finding.kind === kind
  )!;
}

describe('the first visit', () => {
  it('reads nothing before the click, and then shows the sessions of the chosen agents', async () => {
    const api = createSampleApi({ firstVisit: true, importTickMs: 1 });
    const { user } = open('/agents', api);
    const listSessions = vi.spyOn(api, 'listSessions');
    expect(await screen.findByText(/deletes its own history after 30 days/)).toBeInTheDocument();
    expect(listSessions).not.toHaveBeenCalled();

    await user.click(screen.getByRole('checkbox', { name: /Codex/ }));
    await user.click(screen.getByRole('checkbox', { name: /Gemini CLI/ }));
    await user.click(screen.getByRole('button', { name: 'Read my sessions' }));

    expect(await screen.findByText('28 sessions')).toBeInTheDocument();
    expect(
      await screen.findByRole('region', { name: 'Found in your sessions' })
    ).toBeInTheDocument();
    expect(within(screen.getByLabelText('Agent')).queryByText(/Codex/)).not.toBeInTheDocument();
  });

  it('needs at least one agent', async () => {
    const { user } = open('/agents', createSampleApi({ firstVisit: true }));
    for (const agent of [/Claude Code/, /Codex/, /Gemini CLI/]) {
      await user.click(await screen.findByRole('checkbox', { name: agent }));
    }
    expect(screen.getByRole('button', { name: 'Read my sessions' })).toBeDisabled();
  });

  it('is not the start page until then', async () => {
    const before = open('/', createSampleApi({ firstVisit: true }));
    await waitFor(() => expect(before.router.state.location.pathname).toBe('/traces'));
    const after = open('/');
    await waitFor(() => expect(after.router.state.location.pathname).toBe('/agents'));
  });
});

describe('the session list', () => {
  it('finds the session with the longest wait', async () => {
    const { router, user } = open('/agents');
    await screen.findByText('44 sessions');
    await user.selectOptions(screen.getByLabelText('Order'), 'Longest wait first');
    await waitFor(() => expect(rowTitles()[0]).toBe('Build the radar view for the kiosk'));
    expect(screen.getByRole('columnheader', { name: 'Longest wait' })).toBeInTheDocument();
    expect(router.state.location.search).toBe('?sort=longest_wait');
  });

  it('shows the estimated cost, and never 0 for a model without a price', async () => {
    const { user } = open('/agents');
    await screen.findByText('44 sessions');
    await user.selectOptions(screen.getByLabelText('Order'), 'Highest cost first');
    const costs = () =>
      screen
        .getAllByRole('row')
        .slice(1)
        .map((row) => row.querySelector('td:nth-last-of-type(2)')?.textContent ?? '');
    await waitFor(() => {
      const dollars = costs().map((cost) => Number(cost.replace(/[$+]/g, '')));
      expect(dollars.length).toBeGreaterThan(10);
      expect(dollars).toEqual([...dollars].sort((a, b) => b - a));
    });
    expect(costs()[0]).toMatch(/^\$\d+\.\d\d$/);
    await user.selectOptions(screen.getByLabelText('Agent'), 'gemini_cli');
    await waitFor(() => expect(new Set(costs())).toEqual(new Set(['No price'])));
  });

  it('says when Continua can read another agent that the person has', async () => {
    const api = createSampleApi();
    const getStatus = api.getStatus.bind(api);
    api.getStatus = async () => {
      const status = await getStatus();
      return {
        ...status,
        agents: status.agents.map((source) => ({
          ...source,
          consented: source.agent === 'claude_code',
          found: source.agent !== 'gemini_cli',
        })),
      };
    };
    const { router, user } = open('/agents', api);
    await user.click(await screen.findByRole('link', { name: 'Continua can read Codex too' }));
    expect(router.state.location.pathname).toBe('/agents/reader');
    expect(screen.queryByText(/Gemini CLI too/)).not.toBeInTheDocument();
  });

  it('keeps its filters in the URL and says when nothing matches', async () => {
    const { router, user } = open('/agents?agent=codex');
    expect(await screen.findByText('10 sessions found')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /Blocked calls/ }));
    expect(await screen.findByText('1 session found')).toBeInTheDocument();
    expect(router.state.location.search).toBe('?agent=codex&fact=blocked_calls');

    await user.type(screen.getByLabelText('Search sessions'), 'nothing like this');
    expect(await screen.findByText('No session matches these filters.')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Clear the filters' }));
    expect(await screen.findByText('44 sessions')).toBeInTheDocument();
  });

  it('finds text inside the sessions and opens the place', async () => {
    const { router, user } = open('/agents');
    await user.type(await screen.findByLabelText('Search sessions'), 'explain the ROUNDING');
    expect(await screen.findByText('1 session found')).toBeInTheDocument();
    const row = screen.getAllByRole('row').at(-1)!;
    expect(row).toHaveTextContent('Prompt');
    expect(within(row).getByText('Explain the rounding').tagName).toBe('MARK');
    await user.click(within(row).getByRole('link'));
    expect(router.state.location.search).toBe('?request=3&q=explain%20the%20ROUNDING');
    const places = await screen.findByRole('region', { name: 'Places with the text' });
    expect(await within(places).findByText('1 place')).toBeInTheDocument();
    expect(within(places).getByRole('button')).toHaveAttribute('aria-current', 'true');
    const request = screen.getByRole('region', { name: 'Request 3' });
    const mark = await within(request).findByText('Explain the rounding');
    expect(scrollIntoView.mock.contexts).toContain(mark);
  });

  it('shows no old answer while a search runs', async () => {
    const api = createSampleApi();
    const listSessions = api.listSessions.bind(api);
    const { user } = open('/agents?q=nothing%20like%20this', api);
    expect(await screen.findByText('No session matches these filters.')).toBeInTheDocument();
    let answer = () => {};
    const signals: Array<AbortSignal | undefined> = [];
    api.listSessions = async (query, signal) => {
      signals.push(signal);
      if (query.q === 'rounding') await new Promise<void>((resolve) => (answer = resolve));
      return listSessions(query);
    };
    await user.clear(screen.getByLabelText('Search sessions'));
    await user.type(screen.getByLabelText('Search sessions'), 'rounding');
    expect(await screen.findByText('Searching')).toBeInTheDocument();
    expect(screen.queryByText('No session matches these filters.')).not.toBeInTheDocument();
    expect(signals.at(-1)).toBeInstanceOf(AbortSignal);
    act(() => answer());
    expect(await screen.findByText(/sessions? found/)).toBeInTheDocument();
  });

  it('loads more sessions page by page, also past the largest page', async () => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({ limit: 44 });
    const many = Array.from({ length: 260 }, (_, index) => ({
      ...sessions[index % 44],
      id: `s${index}`,
    }));
    const listSessions = api.listSessions.bind(api);
    api.listSessions = async (query) => {
      const offset = query.offset ?? 0;
      const page = many.slice(offset, offset + (query.limit ?? 50));
      return { ...(await listSessions(query)), sessions: page, total: many.length };
    };
    const { user } = open('/agents', api);
    await screen.findByText('260 sessions');
    for (const shown of [100, 150, 200, 250, 260]) {
      await user.click(screen.getByRole('button', { name: 'Show more' }));
      await waitFor(() =>
        expect(document.querySelectorAll('[data-session-row]')).toHaveLength(shown)
      );
    }
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });

  it('shows open findings only, and one fact on a row', async () => {
    open('/agents');
    const found = await screen.findByRole('region', { name: 'Found in your sessions' });
    expect(
      within(found)
        .getAllByRole('link')
        .map((link) => link.textContent)
    ).toEqual([
      expect.stringContaining('go test failed 18 times in quill-parser.'),
      expect.stringContaining('tsc failed 8 times in ferry-maps.'),
      expect.stringContaining('npm run db:seed failed in 5 sessions of tidepool-shop.'),
      'All 4 findings',
    ]);
    const row = (
      await screen.findByRole('link', { name: 'Keep map tiles for offline use' })
    ).closest('tr')!;
    expect(within(row).getAllByText('1 check failed without a mark')).not.toHaveLength(0);
    expect(within(row).queryByText(/took/)).not.toBeInTheDocument();
  });
});

describe('a session', () => {
  it('goes to a check that failed without a mark with one key', async () => {
    const api = createSampleApi();
    const { router, user } = open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    await screen.findByRole('heading', { level: 1, name: 'Accept nested tables in the parser' });
    await user.keyboard('n');
    const step = await screen.findByRole('region', { name: 'Open step' });
    expect(
      await within(step).findByText('The output shows a failure. The log has no error mark.')
    ).toBeInTheDocument();
    expect(within(step).getByText('no error mark')).toBeInTheDocument();
    expect(
      within(step).getByRole('link', { name: /11 times in quill-parser/ })
    ).toBeInTheDocument();
    expect(router.state.location.search).toMatch(/^\?step=\d+$/);
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('region', { name: 'Open step' })).not.toBeInTheDocument();
  });

  it('opens a link to a step of a nested subagent', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'one reader');
    const { subagents } = await api.getSession(id);
    const nested = subagents.find((subagent) => subagent.parent_subagent_id)!;
    open(`/agents/sessions/${id}?step=2&subagent=${nested.id}`, api);
    const step = await screen.findByRole('region', { name: 'Open step' });
    expect(await within(step).findByRole('heading', { name: 'Grep' })).toBeInTheDocument();
    await waitFor(() =>
      expect(document.querySelector('[data-step-row][aria-current]')).toHaveTextContent('Grep')
    );
  });

  it('folds quiet steps until they are asked for', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    const folded = await screen.findAllByRole('button', { name: /^\d+ steps:/ });
    expect(folded.length).toBeGreaterThan(3);
    await user.click(screen.getByRole('button', { name: 'Show every step' }));
    expect(screen.queryByRole('button', { name: /^\d+ steps:/ })).not.toBeInTheDocument();
  });

  it('keeps copied requests folded and names the session that they come from', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'ignore case');
    const { requests, session } = await api.getSession(id);
    const { user } = open(`/agents/sessions/${id}`, api);
    const list = await screen.findByRole('navigation', { name: 'Requests' });
    const more = within(list).getByRole('button', {
      name: /Continued from Add a search field to the shop/,
    });
    expect(more).toHaveTextContent(`Show ${session.continued_from!.inherited_steps} earlier steps`);
    const count = within(list).getAllByRole('listitem').length;
    await user.click(more);
    expect(within(list).getAllByRole('listitem')).toHaveLength(requests.length);
    expect(count).toBeLessThan(requests.length);
  });

  it('links to the earlier session when nothing of it is copied', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'ignore case');
    const getSession = api.getSession.bind(api);
    api.getSession = async (asked) => {
      const detail = await getSession(asked);
      if (asked !== id) return detail;
      const continued_from = { ...detail.session.continued_from!, inherited_steps: 0 };
      return { ...detail, session: { ...detail.session, continued_from } };
    };
    const { router, user } = open(`/agents/sessions/${id}`, api);
    const list = await screen.findByRole('navigation', { name: 'Requests' });
    expect(list).not.toHaveTextContent('earlier step');
    await user.click(within(list).getByRole('link', { name: /Add a search field to the shop/ }));
    expect(router.state.location.pathname).not.toContain(id);
  });

  it('lists the places of a text, and keeps them while a step is open', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'Fix the basket total');
    const { router, user } = open(`/agents/sessions/${id}`, api);
    await user.type(await screen.findByLabelText('Search in this session'), 'test');
    const places = await screen.findByRole('region', { name: 'Places with the text' });
    const { matches } = await api.listMatches(id, { q: 'test' });
    await waitFor(() => expect(within(places).getAllByRole('button')).toHaveLength(matches.length));
    const index = matches.findIndex((match) => match.step);
    await user.click(within(places).getAllByRole('button')[index]);
    expect(router.state.location.search).toBe(`?step=${matches[index].step!.seq}&q=test`);
    const inspector = await screen.findByRole('region', { name: 'Open step' });
    expect((await within(inspector).findAllByText(/^test$/i))[0].tagName).toBe('MARK');
    await user.keyboard('{Escape}');
    expect(router.state.location.search).toContain('q=test');

    await user.clear(screen.getByLabelText('Search in this session'));
    expect(await screen.findByRole('navigation', { name: 'Requests' })).toBeInTheDocument();
    await user.type(screen.getByLabelText('Search in this session'), 'a*b(');
    expect(
      await screen.findByText('Not found. What is copied from an earlier session is found there.')
    ).toBeInTheDocument();
  });

  it('shows the whole input when the text is not in the command', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'Fix the basket total');
    const { matches } = await api.listMatches(id, { q: 'test' });
    const { step } = matches.find((match) => match.step)!;
    const input = '{"command":"npm test","description":"Run the \\"unicorn\\" tests"}';
    const text = (value: string) => ({ state: 'stored' as const, text: value });
    api.getStepText = async () => ({ input: text(input), output: text('ok') });
    const steps = await api.listSteps(id, { limit: 500 });
    api.listSteps = async () => ({
      ...steps,
      steps: steps.steps.map((row) => ({ ...row, has_input: true, title: 'npm test' })),
    });
    const { router } = open(`/agents/sessions/${id}?step=${step!.seq}&q=npm`, api);
    expect(await screen.findByRole('heading', { name: 'Command' })).toBeInTheDocument();
    await act(() =>
      router.navigate(
        `/agents/sessions/${id}?step=${step!.seq}&q=${encodeURIComponent('"unicorn"')}`
      )
    );
    expect(await screen.findByRole('heading', { name: 'Input' })).toBeInTheDocument();
    expect(screen.getByText('\\"unicorn\\"').tagName).toBe('MARK');
  });

  it('searches again when the session goes on', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'Fix the basket total');
    const { client } = open(`/agents/sessions/${id}?q=zephyr`, api);
    expect(await screen.findByText(/^Not found/)).toBeInTheDocument();
    const detail = await api.getSession(id);
    const match = { in: 'answer' as const, before: 'The ', text: 'zephyr', after: ' is here.' };
    api.listMatches = async () => ({ matches: [match], total: 1 });
    const session = { ...detail.session, last_activity_at: new Date().toISOString() };
    api.getSession = async () => ({ ...detail, session });
    await act(() => client.invalidateQueries({ queryKey: ['coding', 'session'] }));
    expect(await screen.findByText('1 place')).toBeInTheDocument();
  });

  it('can be deleted after a second question', async () => {
    const api = createSampleApi();
    const { router, user } = open(`/agents/sessions/${await idOf(api, 'radar view')}`, api);
    await user.click(await screen.findByRole('button', { name: 'Delete from Continua' }));
    const dialog = screen.getByRole('dialog');
    expect(dialog).toHaveTextContent('The file of Claude Code stays as it is.');
    await user.click(within(dialog).getByRole('button', { name: 'Delete session' }));
    expect(await screen.findByText('43 sessions')).toBeInTheDocument();
    expect(router.state.location.pathname).toBe('/agents');
  });

  it('does not come back from memory once it is deleted', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const { client, router, user } = open(`/agents/sessions/${id}`, api);
    await user.click(await screen.findByRole('button', { name: /^2.*Two levels work now/s }));
    await user.type(screen.getByLabelText('Search in this session'), 'levels');
    await within(await screen.findByRole('region', { name: 'Places with the text' })).findAllByText(
      'levels'
    );
    await user.click(screen.getByRole('button', { name: 'Delete from Continua' }));
    await user.click(screen.getByRole('button', { name: 'Delete session' }));
    await screen.findByText('43 sessions');
    const inMemory = client.getQueryCache().getAll();
    expect(JSON.stringify(inMemory.map(({ state }) => state.data ?? null))).not.toContain('levels');
    await router.navigate(-1);
    expect(await screen.findByRole('heading', { name: 'Session not found' })).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent('Accept nested tables');
  });

  it('opens a subagent step whose start is on a later page', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'one reader');
    const { subagents } = await api.getSession(id);
    const listSteps = api.listSteps.bind(api);
    api.listSteps = (sessionId, query) => listSteps(sessionId, { ...query, limit: 3 });
    open(`/agents/sessions/${id}?step=9&subagent=${subagents[0].id}`, api);
    await waitFor(() =>
      expect(document.querySelector('[data-step-row][aria-current]')).toHaveAttribute(
        'data-first',
        '9'
      )
    );
  });

  it('opens the line of a subagent again for its next step', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'one reader');
    const { subagents } = await api.getSession(id);
    const listSteps = api.listSteps.bind(api);
    api.listSteps = (sessionId, query) => listSteps(sessionId, { ...query, limit: 3 });
    const { router, user } = open(`/agents/sessions/${id}?step=2&subagent=${subagents[0].id}`, api);
    const inspector = await screen.findByRole('region', { name: 'Open step' });
    await waitFor(() => expect(inspector).toHaveTextContent('Started'));
    const line = document
      .querySelector(`[data-step-row][data-subagent="${subagents[0].id}"]`)!
      .closest('ol')!
      .parentElement!.querySelector<HTMLElement>('button[aria-expanded="true"]')!;
    await user.click(line);
    expect(line).toHaveAttribute('aria-expanded', 'false');
    await act(() => router.navigate(`/agents/sessions/${id}?step=9&subagent=${subagents[0].id}`));
    await waitFor(() => expect(inspector).toHaveTextContent('Started'));
    expect(line).toHaveAttribute('aria-expanded', 'true');
    expect(document.querySelector('[data-step-row][aria-current]')).toHaveAttribute(
      'data-first',
      '9'
    );
  });

  it('asks once more only when the next steps do not load', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const listSteps = api.listSteps.bind(api);
    let failures = 0;
    api.listSteps = (sessionId, query) => {
      if (!query.after) return listSteps(sessionId, { ...query, limit: 3 });
      failures += 1;
      return Promise.reject(new Error('The disk is slow.'));
    };
    open(`/agents/sessions/${id}?step=30`, api);
    expect(await screen.findByText('The disk is slow.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Show more steps' })).toBeInTheDocument();
    expect(failures).toBe(1);
  });

  it('lists a subagent whose start is not in the history', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const getSession = api.getSession.bind(api);
    api.getSession = async (sessionId) => {
      const detail = await getSession(sessionId);
      const subagents = detail.subagents.map((subagent) => ({
        ...subagent,
        parent_step: undefined,
      }));
      return { ...detail, subagents };
    };
    const { subagents } = await api.getSession(id);
    open(`/agents/sessions/${id}?step=2&subagent=${subagents[0].id}`, api);
    const orphans = await screen.findByRole('region', { name: 'Subagents without a start' });
    await waitFor(() => expect(orphans.querySelector('[aria-current]')).toHaveTextContent('Grep'));
  });

  it('shows the first of many subagents without a start', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const getSession = api.getSession.bind(api);
    api.getSession = async (sessionId) => {
      const detail = await getSession(sessionId);
      const [subagent] = detail.subagents;
      const orphan = (n: number) => ({ ...subagent, id: `orphan-${n}`, parent_step: undefined });
      return {
        ...detail,
        subagents: [...detail.subagents, ...Array.from({ length: 30 }, (_, n) => orphan(n))],
      };
    };
    const { user } = open(`/agents/sessions/${id}`, api);
    const orphans = await screen.findByRole('region', { name: 'Subagents without a start' });
    const total = (await api.getSession(id)).subagents.length;
    expect(orphans).toHaveTextContent(`which step started 30 of the ${total} subagents.`);
    expect(within(orphans).getAllByRole('button', { expanded: false })).toHaveLength(20);
    await user.click(within(orphans).getByRole('button', { name: 'Show all 30' }));
    expect(within(orphans).getAllByRole('button', { expanded: false })).toHaveLength(30);
  });

  it('closes a folded line over the open step', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    const [fold] = await screen.findAllByRole('button', { name: /^\d+ steps:/ });
    await user.click(fold);
    expect(fold).toHaveAttribute('aria-expanded', 'true');
    await user.keyboard('j');
    await user.keyboard('j');
    const inspector = await screen.findByRole('region', { name: 'Open step' });
    await user.click(fold);
    expect(fold).toHaveAttribute('aria-expanded', 'false');
    expect(inspector).toBeInTheDocument();
    await user.click(fold);
    expect(fold).toHaveAttribute('aria-expanded', 'true');
  });

  it('moves through folded steps with J and K without filling the history', async () => {
    const api = createSampleApi();
    const { router, user } = open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    await screen.findAllByRole('button', { name: /^\d+ steps:/ });
    for (const seq of [1, 2, 3, 4]) {
      await user.keyboard('j');
      await waitFor(() => expect(router.state.location.search).toBe(`?step=${seq}`));
    }
    expect(router.state.historyAction).toBe('REPLACE');
    await user.keyboard('k');
    await waitFor(() => expect(router.state.location.search).toBe('?step=3'));
  });

  it('says when there is none', async () => {
    open('/agents/sessions/gone');
    expect(await screen.findByRole('heading', { name: 'Session not found' })).toBeInTheDocument();
  });
});

describe('the cost of a session', () => {
  const openWith = async (cost: CodingCost | undefined) => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({ limit: 1 });
    const detail = await api.getSession(sessions[0].id);
    const session = { ...detail.session, estimated_cost: cost };
    api.getSession = () => Promise.resolve({ ...detail, session });
    open(`/agents/sessions/${session.id}`, api);
    await screen.findByText('Longest wait');
  };

  it('says what the estimate is, and what it leaves out', async () => {
    await openWith({ usd: 1.5, partial: true, prices_from: '2026-12-22' });
    expect(screen.getByText('$1.50+')).toBeInTheDocument();
    expect(document.body).toHaveTextContent('list prices of the API on December 22, 2026');
    expect(document.body).toHaveTextContent('leaves out the answers of models without a known');
  });

  it('does not round a price down to nothing', async () => {
    await openWith({ usd: 0.000015, partial: false, prices_from: '2026-12-22' });
    expect(screen.getByText('<$0.0001')).toBeInTheDocument();
  });

  it('says that there is no price', async () => {
    await openWith(undefined);
    expect(screen.getByText('No price')).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent('The cost is an estimate');
  });
});

describe('a finding', () => {
  it('copies the exact change', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/findings/${(await findingOf(api, 'quill-parser')).id}`, api);
    const writeText = vi.spyOn(navigator.clipboard, 'writeText');
    await user.click(await screen.findByRole('button', { name: 'Copy the change' }));
    expect(writeText).toHaveBeenCalledWith(CHANGE_TEXT);
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  it('needs a reason for “Not useful”', async () => {
    const api = createSampleApi();
    const decide = vi.spyOn(api, 'decideFinding');
    const { user } = open(`/agents/findings/${(await findingOf(api, 'quill-parser')).id}`, api);
    await user.click(await screen.findByRole('button', { name: 'Not useful' }));
    await user.type(screen.getByLabelText('Why is this not useful?'), '   ');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Write a reason first.');
    expect(decide).not.toHaveBeenCalled();

    await user.type(screen.getByLabelText('Why is this not useful?'), 'I read the output myself');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(
      await screen.findByText(/Not useful for you: I read the output myself/)
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Take this back' }));
    expect(await screen.findByRole('button', { name: 'I applied this' })).toBeInTheDocument();
  });

  it('measures from the moment that the change was applied', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/findings/${(await findingOf(api, 'quill-parser')).id}`, api);
    await user.click(await screen.findByRole('button', { name: 'I applied this' }));
    expect(
      await screen.findByText('Still measuring: 0 of the 20 failed checks that a comparison needs.')
    ).toBeInTheDocument();
    expect(
      screen.getByText('11 of 18 failed checks had no error mark. The log marks the other 7.')
    ).toBeInTheDocument();
  });

  it.each([
    ['harbor-api', 'Seen again: 1 of 25 failed checks have no mark since the change.'],
    ['weather-kiosk', 'Not seen in 21 failed checks since the change.'],
  ])('tells the result for %s and never says that it is fixed', async (repository, sentence) => {
    const api = createSampleApi();
    open(`/agents/findings/${(await findingOf(api, repository)).id}`, api);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/fixed|solved/i);
  });
});

describe('the other kinds of findings', () => {
  it('counts the sessions where another command worked, and does not call it a fix', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'tidepool-shop', 'worked_instead');
    open(`/agents/findings/${id}`, api);
    expect(
      await screen.findByText(/In 4 of 5 sessions, another command worked within the next 3/)
    ).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/fix/i);
  });

  it('gives no advice for a problem that was not seen again', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'weather-kiosk', 'not_seen_again');
    open(`/agents/findings/${id}`, api);
    expect(
      await screen.findByText(/Not seen in the last 8 sessions that used/)
    ).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'Create an eval' })).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Create a skill' })).not.toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'I applied this' })).not.toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/fixed|solved/i);
  });

  it('asks why a finding is wrong', async () => {
    const api = createSampleApi();
    const review = vi.spyOn(api, 'reviewFinding');
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { user } = open(`/agents/findings/${id}`, api);
    await user.click(await screen.findByRole('button', { name: 'Wrong' }));
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(review).not.toHaveBeenCalled();
    await user.type(screen.getByLabelText('What is wrong here?'), 'Not one task');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(
      await screen.findByText(/You said that this is wrong: Not one task/)
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Change this' }));
    await user.click(screen.getByRole('button', { name: 'Wrong' }));
    expect(screen.getByLabelText('What is wrong here?')).toHaveValue('Not one task');
    await user.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.getByText(/You said that this is wrong/)).toBeInTheDocument();
  });

  it('counts the sessions that use the skill after the user made it', async () => {
    const api = createSampleApi();
    const decide = vi.spyOn(api, 'decideFinding');
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { user } = open(`/agents/findings/${id}`, api);
    await user.click(await screen.findByRole('button', { name: 'I made the skill' }));
    await waitFor(() =>
      expect(screen.getByLabelText('Name of the skill')).toHaveValue('start-work')
    );
    await user.click(screen.getByRole('button', { name: 'Save the name' }));
    expect(
      await screen.findByText('No session in this repository since the change.')
    ).toBeVisible();
    expect(decide).toHaveBeenCalledWith(id, { state: 'applied', skill: 'start-work' });
  });
});

describe('a draft', () => {
  it('keeps the changes of the user when text is only kept for longer', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { router, user } = open(`/agents/findings/${id}/skill`, api);
    const file = await screen.findByLabelText('.agents/skills/start-work/SKILL.md');
    fireEvent.change(file, { target: { value: '---\nname: begin\n---\n' } });
    await act(() => router.navigate('/agents/reader'));
    await user.click(await screen.findByRole('button', { name: 'For ever' }));
    await act(() => router.navigate(`/agents/findings/${id}/skill`));
    expect(await screen.findByLabelText('.agents/skills/begin/SKILL.md')).toBeInTheDocument();
  });

  it('goes away with the session that it quotes', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'quill-parser');
    const { cases } = await api.getFinding(id);
    const { files } = await api.getDraft(id, 'eval');
    const { router, user } = open(`/agents/findings/${id}/eval`, api);
    const prompt = files[0].text;
    expect(await screen.findByLabelText(/instruction\.md/)).toHaveValue(prompt);
    await router.navigate(`/agents/sessions/${cases[0].step.session_id}`);
    await user.click(await screen.findByRole('button', { name: 'Delete from Continua' }));
    await user.click(screen.getByRole('button', { name: 'Delete session' }));
    await screen.findByText('43 sessions');
    await router.navigate(`/agents/findings/${id}/eval`);
    expect(await screen.findByLabelText(/instruction\.md/)).not.toHaveValue(prompt);
  });

  const copied = () => vi.spyOn(navigator.clipboard, 'writeText');

  it('makes a skill that the user can change, in the folder of its name', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { user } = open(`/agents/findings/${id}`, api);
    const writeText = copied();
    await user.click(await screen.findByRole('link', { name: 'Create a skill' }));
    const file = await screen.findByLabelText('.agents/skills/start-work/SKILL.md');
    expect(file).toHaveDisplayValue(/2\. Run `uv sync`\./);
    fireEvent.change(file, { target: { value: '---\nname: begin\n---\n' } });
    expect(screen.getByLabelText('.agents/skills/begin/SKILL.md')).toBe(file);
    await user.click(screen.getByRole('button', { name: 'Copy the skill' }));
    expect(writeText).toHaveBeenCalledWith('---\nname: begin\n---\n');
    await user.click(screen.getByRole('link', { name: 'Create an eval' }));
    await screen.findByRole('group', { name: 'Files' });
    await user.click(screen.getByRole('link', { name: /The same 3 commands/ }));
    await user.click(await screen.findByRole('link', { name: 'Create a skill' }));
    expect(await screen.findByLabelText('.agents/skills/begin/SKILL.md')).toHaveDisplayValue(
      /name: begin/
    );
    await user.click(screen.getByRole('button', { name: 'Undo my changes' }));
    expect(screen.getByLabelText('.agents/skills/start-work/SKILL.md')).toHaveDisplayValue(
      /name: start-work/
    );
  });

  it('makes a Harbor task as an eval, and says what the user has to fill in', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'quill-parser');
    const { user } = open(`/agents/findings/${id}/eval`, api);
    const writeText = copied();
    expect(
      await screen.findByText(/Look for “FILL IN” in environment\/Dockerfile/)
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Copy the folder' }));
    const script = writeText.mock.lastCall![0];
    for (const path of ['instruction.md', 'task.toml', 'environment/Dockerfile', 'tests/test.sh']) {
      expect(script).toContain(`cat > evals/run-go-test/${path} <<'END_OF_FILE'`);
    }
    expect(script).toMatch(/^if \[ -e evals\/run-go-test \]; then\necho .*\nelse\n/);
    expect(script).toContain('# The check of this repository: go test ./...');
    expect(script).toContain('if FILL IN; then');
  });

  it('is off while the text of the sessions is hidden', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'quill-parser');
    await api.updateSettings({ hide_text: true });
    open(`/agents/findings/${id}`, api);
    expect(await screen.findByText(/Continua keeps no text of your sessions/)).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Create/ })).not.toBeInTheDocument();
  });
});

describe('the other pages', () => {
  it('lists what no session used, without advice to remove it', async () => {
    const { user } = open('/agents/extensions');
    const row = (await screen.findByRole('rowheader', { name: 'pdf-forms' })).closest('tr')!;
    expect(row).toHaveTextContent('No use seen in 28 sessions');
    expect(document.body).not.toHaveTextContent(/remove/i);
    await user.selectOptions(await screen.findByLabelText('Agent'), 'Codex');
    await waitFor(() =>
      expect(screen.queryByRole('rowheader', { name: 'pdf-forms' })).not.toBeInTheDocument()
    );
  });

  it('warns about an agent version that was not checked', async () => {
    open('/agents/reader');
    const gemini = await screen.findByRole('region', { name: 'Gemini CLI' });
    expect(gemini).toHaveTextContent('0.31.0 not checked yet');
    expect(gemini).toHaveTextContent('plan_update ×41');
  });

  it('deletes the text only after a second question, and then shows none', async () => {
    const api = createSampleApi();
    const { router, user } = open('/agents/reader', api);
    await user.click(
      await screen.findByRole('button', { name: 'Delete the text and store no more' })
    );
    await user.click(screen.getByRole('button', { name: 'Delete the text' }));
    expect(await screen.findByRole('button', { name: 'Store text again' })).toBeInTheDocument();
    await router.navigate('/agents');
    expect(await screen.findAllByText('Untitled session')).toHaveLength(44);
    expect(document.body).not.toHaveTextContent(/quill|tidepool/);
  });

  it('asks before it deletes older text, and not before it keeps text for longer', async () => {
    const api = createSampleApi();
    const update = vi.spyOn(api, 'updateSettings');
    const { user } = open('/agents/reader', api);
    await user.click(await screen.findByRole('button', { name: '30 days' }));
    expect(update).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Delete the older text' }));
    expect(update).toHaveBeenLastCalledWith({ keep_text_days: 30 });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await user.click(screen.getByRole('button', { name: 'For ever' }));
    expect(update).toHaveBeenLastCalledWith({ keep_text_days: 0 });
  });

  it('keeps reading the other agents when one more is added', async () => {
    const api = createSampleApi({ firstVisit: true, importTickMs: 0 });
    await api.giveConsent({ agents: ['claude_code', 'codex'] });
    const consent = vi.spyOn(api, 'giveConsent');
    const { user } = open('/agents/reader', api);
    await user.click(await screen.findByRole('button', { name: 'Read these too' }));
    expect(consent).toHaveBeenCalledWith({ agents: ['claude_code', 'codex', 'gemini_cli'] });
  });

  it('deletes everything and is back at the first visit', async () => {
    const { user } = open('/agents/reader');
    await user.click(await screen.findByRole('button', { name: 'Delete all sessions' }));
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete all sessions' })
    );
    expect(await screen.findByRole('button', { name: 'Read my sessions' })).toBeInTheDocument();
  });
});

describe('while an agent works', () => {
  it('reads the output of the open step when it comes', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const listSteps = api.listSteps.bind(api);
    let running = true;
    api.listSteps = async (...args) => {
      const page = await listSteps(...args);
      return {
        ...page,
        steps: page.steps.map((step) =>
          running && step.seq === 2
            ? { ...step, mark: undefined, ended_at: undefined, has_output: false }
            : step
        ),
      };
    };
    const getStepText = vi.spyOn(api, 'getStepText');
    const { client } = open(`/agents/sessions/${id}?step=2`, api);
    const inspector = await screen.findByRole('region', { name: 'Open step' });
    expect(await within(inspector).findByText('still running')).toBeInTheDocument();
    await waitFor(() => expect(getStepText).toHaveBeenCalledTimes(1));
    running = false;
    await act(() => client.refetchQueries({ queryKey: ['coding', 'steps'] }));
    await waitFor(() => expect(getStepText).toHaveBeenCalledTimes(2));
    expect(within(inspector).queryByText('still running')).not.toBeInTheDocument();
  });

  it('keeps what it shows when a later request fails', async () => {
    const api = createSampleApi();
    const { client } = open('/agents/findings', api);
    await screen.findByRole('heading', { name: 'Findings' });
    await screen.findAllByRole('link', { name: /sessions/ });
    vi.spyOn(api, 'getStatus').mockRejectedValue(new Error('gone'));
    vi.spyOn(api, 'listFindings').mockRejectedValue(new Error('gone'));
    await act(() => client.refetchQueries({ queryKey: ['coding'] }));
    expect(screen.getAllByRole('link', { name: /sessions/ })).not.toHaveLength(0);
    expect(screen.queryByText(/Could not load/)).not.toBeInTheDocument();
  });

  it('shows a new step of the open request', async () => {
    const api = createSampleApi();
    const id = await idOf(api, '');
    const { client } = open(`/agents/sessions/${id}`, api);
    await screen.findAllByRole('listitem');

    const detail = await api.getSession(id);
    const listSteps = vi.spyOn(api, 'listSteps');
    const last = detail.requests.find((request) => !request.inherited)!;
    vi.spyOn(api, 'getSession').mockResolvedValue({
      ...detail,
      requests: detail.requests.map((request) =>
        request === last ? { ...request, step_count: request.step_count + 1 } : request
      ),
    });
    await act(() => client.refetchQueries({ queryKey: ['coding', 'session'] }));
    await waitFor(() => expect(listSteps).toHaveBeenCalled());
  });
});
