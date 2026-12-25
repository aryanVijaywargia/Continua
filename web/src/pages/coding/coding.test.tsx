import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { priceOf } from './work/helper';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent, { type UserEvent } from '@testing-library/user-event';
import {
  createMemoryRouter,
  createRoutesFromElements,
  Route,
  RouterProvider,
} from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type {
  CodingApi,
  CodingClaim,
  CodingFindingKind,
  CodingLatestSessions,
  CodingStatus,
} from '../../api/coding';
import { ThemeProvider } from '../../hooks/ThemeProvider';
import { setMatchMediaMatches } from '../../test/matchMedia';
import { CodingApiContext } from './CodingApiContext';
import { codingRoutes } from './codingRoutes';
import { CHANGE_TEXT } from './fixture/findings';
import { REPOSITORIES } from './fixture/plans';
import { createSampleApi } from './fixture/sampleApi';
import { sampleSkillTests } from './fixture/skillTests';
import { StartPage } from './StartPage';
import { periodStart, type Period } from './view';
import {
  draftPath,
  findingPath,
  PATHS,
  plainSentence,
  sessionPath,
  serverPath,
  toDoPath,
  toolsPath,
  stepPath,
} from './words';
import { FAILING_SERVERS, SERVERS_OFF, SKILL_TESTS } from './suggestions/toDo';

// jsdom has no layout, so no way to scroll.
const scrollIntoView = vi.fn();
Element.prototype.scrollIntoView = scrollIntoView;
window.scrollTo = vi.fn();

/** The scope and the view that the browser keeps. The tests start with all there is to see. */
function keepView({
  advanced = true,
  ...scope
}: Partial<{ advanced: boolean; agent: string; period: Period; projects: string[] }> = {}) {
  localStorage.setItem('continua_coding_advanced', advanced ? '1' : '0');
  sessionStorage.setItem('continua_coding_scope', JSON.stringify({ period: 'all', ...scope }));
}
beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
  keepView();
});

/** The made-up sessions are some hours old, so how many a day has depends on the hour. */
const setClockToNoon = () => vi.setSystemTime(new Date().setHours(12, 0, 0, 0));
afterEach(() => vi.useRealTimers());

function open(path: string, api: CodingApi = createSampleApi()) {
  const router = createMemoryRouter(
    createRoutesFromElements(
      <>
        <Route path="/" element={<StartPage />} />
        <Route path="/traces" element={<p>The traces</p>} />
        <Route path="/agents">{codingRoutes}</Route>
      </>
    ),
    { initialEntries: [path] }
  );
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <ThemeProvider>
      <QueryClientProvider client={client}>
        <CodingApiContext.Provider value={api}>
          <RouterProvider router={router} />
        </CodingApiContext.Provider>
      </QueryClientProvider>
    </ThemeProvider>
  );
  return { api, client, router, user: userEvent.setup() };
}

/** Opens the list to choose projects from, in the side menu. */
async function openPicker(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole('button', { name: /^Projects: / }));
  return within(screen.getByRole('dialog', { name: 'Choose projects' }));
}

const rowTitles = () =>
  screen.getAllByRole('row').flatMap((row) =>
    within(row)
      .queryAllByRole('link')
      .map((link) => link.textContent)
  );

/** One of the four numbers of Home, as soon as it has this value. */
function findNumber(name: string, value: string) {
  return waitFor(() => {
    const cards = screen.getByRole('group', { name: 'What the chart shows' });
    const card = within(cards).getByRole('button', { name: new RegExp(`^${name}`) });
    within(card).getByText(value);
    return card;
  });
}

/** The chosen projects and period, which the bar above each page shows. */
function expectScope(projects: string, period: string) {
  const bar = screen.getByRole('group', { name: 'Period' }).parentElement!;
  expect(bar).toHaveTextContent(projects);
  expect(within(bar).getByRole('button', { name: period })).toHaveAttribute('aria-pressed', 'true');
}

/** How many sessions of today there are, which depends on the time of the day. */
const countToday = async (api: CodingApi) =>
  (await api.listSessions({ from: periodStart('today') })).total;

async function idOf(api: CodingApi, title: string): Promise<string> {
  const { sessions } = await api.listSessions({ q: title });
  return sessions.find((session) => session.title?.includes(title))!.id;
}

async function findingOf(
  api: CodingApi,
  repository: string,
  kind: CodingFindingKind = 'unmarked_failures'
) {
  const { findings } = await api.listFindings({});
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
    vi.mocked(window.scrollTo).mockClear();
    await user.click(screen.getByRole('button', { name: 'Read my sessions' }));

    expect(await findNumber('Sessions', '28')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /Codex/ })).not.toBeInTheDocument();
    expect(window.scrollTo).toHaveBeenCalledWith(0, 0);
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

describe('what is done', () => {
  const known = async () => screen.findByRole('region', { name: 'Did it help?' });
  const titles = { level: 3 };

  it('says for each change if it is better, with the numbers behind a click', async () => {
    const { user } = open(PATHS.done);
    const shown = await known();
    expect(screen.getByText('3 of 6 changes look better, and 1 worse in part')).toBeVisible();
    const rows = within(shown).getAllByRole('heading', titles);
    expect(rows.map((row) => row.textContent)).toEqual([
      'You switched off 7 skills such as logo-lab, slides-kit and tax-forms for all projects',
      'claude-opus-5-6 became the main model, after claude-sonnet-5-6',
      'You made a change because make lint failed',
      'tide-tables, chart-colors and 7 more things changed within 3 days',
      'The skill release-notes is new',
    ]);
    const openAt = async (index: number) => {
      const row = rows[index].closest('li')!;
      await user.click(within(row).getByRole('button', { name: 'Show the numbers' }));
      return row;
    };
    expect(await openAt(3)).toHaveTextContent('An agent changed AGENTS.md');
    expect(await openAt(0)).toHaveTextContent(
      'While these sessions ran, claude-opus-5-6 became the main model'
    );
    const lint = await openAt(2);
    expect(lint).toHaveTextContent('It is better since then: the problem is rarer.');
    expect(within(lint).getByText('quill-parser')).toBeInTheDocument();
    expect(within(lint).getAllByRole('listitem')[0]).toHaveTextContent(
      'Less than before: Before, make lint failed (a file was missing) in 11 of 20 sessions that ran it (55%), and since then in 1 of 16 (6%).'
    );
    expect(within(rows[4].closest('li')!).getByText('Some projects')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^1 change without a clear answer/ }));
    const early = screen.getByRole('heading', { name: 'An agent changed CLAUDE.md' }).closest('li');
    expect(early).toHaveTextContent('there were 4 since then');
  });

  it('shows those of the chosen project and those of all projects', async () => {
    keepView({ agent: 'claude_code', projects: ['r-4b1e07'], period: '7d' });
    const api = createSampleApi();
    const look = vi.spyOn(api, 'listEffects');
    open(PATHS.done, api);
    await known();
    expect(look.mock.lastCall?.[0]).toEqual({ agent: ['claude_code'], project: ['r-4b1e07'] });
    expect(screen.queryByRole('button', { name: /without a clear answer/ })).toBeNull();
  });

  it('gives a change without an answer no color that looks like one', async () => {
    const api = createSampleApi();
    const { changes, ...rest } = await createSampleApi().listEffects({});
    const better = changes.find(({ verdict }) => verdict === 'better')!;
    const early = { ...better, id: 'early', verdict: 'unknown' as const };
    api.listEffects = async () => ({ ...rest, changes: [better, early] });
    const { user } = open(PATHS.done, api);
    await known();
    await user.click(screen.getByRole('button', { name: /^1 change without a clear answer/ }));
    for (const button of screen.getAllByRole('button', { name: 'Show the numbers' })) {
      await user.click(button);
    }
    const good = '[style*="--ok"]';
    const [first, unclear] = screen
      .getAllByRole('heading', titles)
      .map((title) => title.closest('li')!);
    expect(first.querySelector(good)).not.toBeNull();
    expect(unclear).toHaveTextContent('Less than before');
    expect(unclear.querySelector(good)).toBeNull();
  });

  it('shows ten changes at a time, and folds those that nobody knows yet', async () => {
    const api = createSampleApi();
    const { changes, ...rest } = await createSampleApi().listEffects({});
    const better = changes.find(({ verdict }) => verdict === 'better')!;
    const early = changes.find(({ verdict }) => verdict === 'unknown')!;
    const many = (one: typeof better, count: number) =>
      Array.from({ length: count }, (_, index) => ({ ...one, id: `${one.id}-${index}` }));
    api.listEffects = async () => ({ ...rest, changes: [...many(better, 12), ...many(early, 25)] });
    const { user } = open(PATHS.done, api);
    await known();
    expect(screen.getAllByRole('heading', titles)).toHaveLength(10);
    await user.click(screen.getByRole('button', { name: 'Show 2 more' }));
    expect(screen.getAllByRole('heading', titles)).toHaveLength(12);
    expect(screen.getAllByRole('heading', titles)[10]).toHaveFocus();
    await user.click(screen.getByRole('button', { name: /^25 changes without a clear answer/ }));
    expect(screen.getAllByRole('heading', titles)).toHaveLength(22);
    await user.click(screen.getByRole('button', { name: 'Show 10 more' }));
    expect(screen.getAllByRole('heading', titles)).toHaveLength(32);
  });

  it('says what to do when no change has an answer', async () => {
    const api = createSampleApi();
    const { changes } = await createSampleApi().listEffects({});
    const early = changes.filter(({ verdict }) => verdict === 'unknown');
    const advice = 'No change has a clear answer. Change one thing.';
    api.listEffects = async () => ({ outdated: false, changes: early, advice });
    open(PATHS.done, api);
    expect(
      await screen.findByText('Your sessions can’t say yet if your changes helped')
    ).toBeVisible();
    expect(screen.getByText(advice)).toBeVisible();
  });

  it('says what makes a change show up when there is none', async () => {
    const api = createSampleApi();
    api.listEffects = async () => ({ outdated: false, changes: [] });
    open(PATHS.done, api);
    expect(await screen.findByText(/Continua knows of no change yet/)).toBeInTheDocument();
  });

  it('can try again', async () => {
    const api = createSampleApi();
    api.listEffects = vi
      .fn()
      .mockRejectedValueOnce(new Error('No answer'))
      .mockResolvedValue({ outdated: false, changes: [] });
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /try again/i }));
    expect(await screen.findByText(/Continua knows of no change yet/)).toBeInTheDocument();
  });
});

describe('what can be switched off', () => {
  const ticks = () =>
    screen
      .getAllByRole('checkbox', { checked: true })
      .map((box) => (box as HTMLInputElement).labels?.[0]?.textContent)
      .filter(Boolean);

  it('switches off what is ticked with one click, and brings it back', async () => {
    const { api, user } = open(toDoPath('tools', SERVERS_OFF));
    expect(await screen.findByRole('button', { name: 'Switch off 3' })).toBeEnabled();
    // What is in no file has no tick.
    expect(ticks()).toEqual(['whiteboard', 'calendar', 'design-kit']);
    const byHand = screen.getByRole('region', {
      name: 'Only you can switch these off',
    });
    expect(byHand).toHaveTextContent('/mcp');

    await user.click(screen.getByRole('checkbox', { name: 'design-kit' }));
    const change = vi.spyOn(api, 'changeSetup');
    await user.click(screen.getByRole('button', { name: 'Switch off 2' }));
    expect(await screen.findByRole('status')).toHaveTextContent(
      'Switched off 2. New sessions start without them.'
    );
    expect(change).toHaveBeenCalledWith({
      action: 'switch_off',
      ids: ['setup-whiteboard', 'setup-calendar'],
    });
    await user.click(screen.getByRole('link', { name: 'Done' }));
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    const off = screen.getByRole('region', { name: 'Switched off' });
    expect(within(off).getAllByRole('listitem')).toHaveLength(2);
    await user.click(within(off).getByRole('button', { name: 'Bring back: calendar' }));
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('It is back'));
    await user.click(screen.getByRole('link', { name: 'To do' }));
    await user.click(
      await screen.findByRole('button', {
        name: /^You could switch off 1 MCP|^You could switch off 2 MCP/,
      })
    );
    expect(screen.getByRole('checkbox', { name: 'calendar' })).toBeInTheDocument();
  });

  it('has an entry for each kind, and opens one for the old address', async () => {
    const { router, user } = open(PATHS.suggestions);
    await user.click(await screen.findByRole('button', { name: 'Show 1 more' }));
    await user.click(screen.getByRole('button', { name: /^You could remove 2 rules/ }));
    // A rule that can be corrected is not ticked.
    expect(ticks()).toEqual(['Run the linter before each commit and fix what it finds.']);
    expect(screen.queryByRole('checkbox', { name: 'calendar' })).not.toBeInTheDocument();
    await act(() => router.navigate('/agents/changes'));
    expect(router.state.location.pathname).toBe(PATHS.done);
    await act(() => router.navigate('/agents/clean-up'));
    expect(await screen.findByRole('checkbox', { name: 'pdf-forms' })).toBeVisible();
    expect(screen.getByRole('link', { name: 'To do' })).toHaveAttribute('aria-current', 'page');
  });

  it('takes the whole change back', async () => {
    const { api, user } = open(PATHS.switchOff);
    await user.click(await screen.findByRole('button', { name: 'Switch off 2' }));
    const change = vi.spyOn(api, 'changeSetup');
    await user.click(await screen.findByRole('button', { name: 'Undo' }));
    expect(await screen.findByRole('button', { name: 'Switch off 2' })).toBeInTheDocument();
    expect(change.mock.calls[0][0].ids[0]).toBe('change-setup-pdf-forms');
  });

  it('keeps what the person wants to keep', async () => {
    const { user } = open(PATHS.switchOff);
    await user.click(await screen.findByRole('button', { name: 'Keep pdf-forms' }));
    const saved = await screen.findByRole('status');
    expect(screen.queryByRole('checkbox', { name: 'pdf-forms' })).not.toBeInTheDocument();
    await user.click(within(saved).getByRole('link', { name: 'Done' }));
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    const kept = within(screen.getByRole('region', { name: 'You keep these' }));
    await user.click(kept.getByRole('button', { name: 'Suggest it again: pdf-forms' }));
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('It is back'));
  });

  it('does not say what is unused while it still reads', async () => {
    const api = createSampleApi();
    api.getCleanUp = async () => ({ reading: true, items: [], done: [] });
    open(PATHS.switchOff, api);
    expect(await screen.findByRole('status')).toHaveTextContent('still reading your sessions');
  });

  it('looks again after an error, because a part can be done', async () => {
    const api = createSampleApi();
    const look = vi.spyOn(api, 'getCleanUp');
    const { user } = open(PATHS.switchOff, api);
    await user.click(await screen.findByRole('button', { name: 'Keep pdf-forms' }));
    await screen.findByRole('status');
    api.changeSetup = async () => {
      throw new Error('The server is gone.');
    };
    const looks = look.mock.calls.length;
    await user.click(screen.getByRole('button', { name: 'Switch off 1' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('The server is gone.');
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
    await waitFor(() => expect(look.mock.calls.length).toBeGreaterThan(looks));
  });

  it('says what did not work', async () => {
    const api = createSampleApi();
    api.changeSetup = async ({ ids }) => ({
      results: ids.map((id) => ({
        id,
        name: 'calendar',
        done: false,
        problem: 'The file has other text there now, so Continua changed nothing.',
      })),
    });
    const { user } = open(PATHS.switchOff, api);
    await user.click(await screen.findByRole('button', { name: 'Switch off 2' }));
    const status = await screen.findByRole('status');
    expect(status).toHaveTextContent('Nothing is changed.');
    expect(status).toHaveTextContent('calendar: The file has other text there now');
    expect(within(status).queryByRole('button', { name: 'Undo' })).not.toBeInTheDocument();
  });

  it('shows only the setup of the chosen project and the whole one', async () => {
    keepView({ projects: ['r-91c2aa'] });
    const { user } = open(toDoPath('instructions'));
    await user.click(await screen.findByRole('button', { name: /^You could remove 1 rule/ }));
    expect(screen.getByRole('checkbox', { name: /db:seed/ })).not.toBeChecked();
    expect(screen.queryByRole('checkbox', { name: /linter/ })).not.toBeInTheDocument();
  });
});

describe('Home', () => {
  const never = () => new Promise<never>(() => {});

  it('shows the numbers while the search for suggestions still runs', async () => {
    const api = createSampleApi();
    api.listClaims = never;
    api.listFindings = never;
    open('/agents', api);
    expect(await findNumber('Sessions', '44')).toBeInTheDocument();
    expect(await screen.findByText(/sessions had a problem/)).toHaveTextContent(/^23 of 44/);
    expect(await screen.findByRole('group', { name: 'Sessions over time' })).toBeInTheDocument();
    expect(screen.queryByText(/Nothing to change right now/)).not.toBeInTheDocument();
  });

  it('shows what to do next while the numbers are still counted', async () => {
    const api = createSampleApi();
    api.getOverview = never;
    open('/agents', api);
    const next = await screen.findByRole('region', { name: 'Do next' });
    expect(await within(next).findAllByRole('link', { name: /^Open: / })).toHaveLength(4);
    expect(screen.queryByText(/sessions had a problem/)).not.toBeInTheDocument();
  });

  it('has the line of the weeks, the hours and the last problems behind one click', async () => {
    keepView({ advanced: false });
    const { user } = open('/agents');
    await screen.findByRole('group', { name: 'Sessions over time' });
    expect(screen.queryByText('When your agents worked')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Show more/ }));
    expect(await screen.findByText('When your agents worked')).toBeInTheDocument();
    expect(await screen.findByRole('table', { name: 'Sessions that need a look' })).toBeVisible();
  });

  it('shows the frame before anything is known', () => {
    const api = createSampleApi();
    api.getStatus = never;
    open('/agents', api);
    expect(screen.getByRole('main')).toHaveAttribute('aria-busy', 'true');
    expect(screen.getByRole('link', { name: 'Continua, coding agents' })).toBeInTheDocument();
  });

  it('says when the history of all time did not come, and asks again', async () => {
    const api = createSampleApi();
    const getActivity = api.getActivity.bind(api);
    let fails = true;
    api.getActivity = (query, signal) =>
      fails && query.step === 'week' && !query.from && !query.split
        ? Promise.reject(new Error('The file is busy.'))
        : getActivity(query, signal);
    const { user } = open(PATHS.home, api);
    const alert = (await screen.findByText(/Could not load the chart/)).closest('[role=alert]')!;
    fails = false;
    await user.click(within(alert as HTMLElement).getByRole('button', { name: 'Try again' }));
    expect(await screen.findByRole('group', { name: 'Sessions over time' })).toBeInTheDocument();
  });

  it('chooses the columns of all time only from the history of the present filter', async () => {
    const api = createSampleApi();
    const getActivity = api.getActivity.bind(api);
    const { user } = open(PATHS.home, api);
    await screen.findByRole('group', { name: 'Sessions over time' });
    const asked = vi.fn();
    api.getActivity = (query, signal) => {
      if (query.agent && query.split) asked();
      return query.agent && query.step === 'week' && !query.split && !query.from
        ? new Promise(() => {})
        : getActivity(query, signal);
    };
    await user.click(screen.getByRole('button', { name: 'Codex' }));
    await waitFor(() =>
      expect(
        screen.getByRole('group', { name: 'Sessions over time' }).closest('[aria-busy=true]')
      ).not.toBeNull()
    );
    expect(asked).not.toHaveBeenCalled();
  });

  it('goes on from the page after a click took a filter away', async () => {
    const { user } = open(`${PATHS.sessions}?model=claude-opus-5-6`);
    await user.click(await screen.findByRole('button', { name: /^Leave out the filter/ }));
    expect(screen.getByRole('main')).toHaveFocus();
  });

  it('goes back from a session to the list with its filters', async () => {
    const { router, user } = open(`${PATHS.sessions}?model=claude-opus-5-6`);
    const list = await screen.findByRole('table', { name: 'Sessions' });
    await user.click(within(list).getAllByRole('link')[1]);
    const back = `${PATHS.sessions}${router.state.location.search}`;
    expect(back).toMatch(/\?model=claude-opus-5-6&show=.+/);
    await user.click(await screen.findByRole('link', { name: 'Open session' }));
    expect(await screen.findByRole('link', { name: 'All sessions' })).toHaveAttribute('href', back);
    expect(screen.queryByRole('link', { name: 'Back' })).toBeNull();
    await user.click(screen.getByRole('link', { name: /^All sessions of / }));
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    expect(screen.getByRole('button', { name: /^Projects: / })).not.toHaveAccessibleName(
      'Projects: All projects'
    );
  });

  it('stops its requests when the person goes to another page', async () => {
    const api = createSampleApi();
    const signals: AbortSignal[] = [];
    api.getOverview = (_query, signal) => {
      signals.push(signal!);
      return never();
    };
    const { user } = open('/agents', api);
    await user.click(await screen.findByRole('link', { name: 'Skills' }));
    await screen.findByRole('heading', { level: 1, name: /Skills/ });
    expect(signals.map(({ aborted }) => aborted)).toEqual([true]);
  });

  it('asks again for suggestions that are from before the last work of an agent', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const api = createSampleApi();
    const list = await api.listClaims({ grouped: true });
    const listClaims = vi
      .spyOn(api, 'listClaims')
      .mockResolvedValueOnce({ claims: [], total: 0, outdated: true })
      .mockResolvedValue(list);
    await withoutSetup(api);
    keepView({ advanced: false, period: 'all' });
    open('/agents', api);
    expect(await screen.findByText(/Nothing to change right now/)).toBeInTheDocument();
    expect(screen.getByText('Updating')).toBeInTheDocument();
    await act(() => vi.advanceTimersByTimeAsync(5000));
    expect(await screen.findAllByRole('link', { name: /^Open: / })).toHaveLength(4);
    expect(screen.queryByText('Updating')).not.toBeInTheDocument();
    const asked = listClaims.mock.calls.length;
    await act(() => vi.advanceTimersByTimeAsync(10_000));
    expect(listClaims.mock.calls.length).toBe(asked);
  });

  it('loads its numbers again only after a change, and at most once a minute', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const api = createSampleApi();
    const getStatus = api.getStatus.bind(api);
    let revision = 'a';
    api.getStatus = async () => ({ ...(await getStatus()), revision });
    const getOverview = vi.spyOn(api, 'getOverview');
    const listClaims = vi.spyOn(api, 'listClaims');
    const later = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
    keepView({ advanced: false, period: 'all' });
    open('/agents', api);
    expect(await screen.findAllByRole('link', { name: /^Open: / })).toHaveLength(4);
    await later(1000);
    const asked = getOverview.mock.calls.length;
    const askedClaims = listClaims.mock.calls.length;
    await later(120_000);
    expect(getOverview).toHaveBeenCalledTimes(asked);
    revision = 'b';
    await later(16_000);
    await waitFor(() => expect(getOverview).toHaveBeenCalledTimes(asked + 1));
    expect(listClaims.mock.calls.length).toBeGreaterThan(askedClaims);
    revision = 'c';
    await later(16_000);
    revision = 'd';
    await later(16_000);
    expect(getOverview).toHaveBeenCalledTimes(asked + 1);
    await later(40_000);
    await waitFor(() => expect(getOverview).toHaveBeenCalledTimes(asked + 2));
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
    expect(router.state.location.pathname).toBe('/agents/settings');
    expect(screen.queryByText(/Gemini CLI too/)).not.toBeInTheDocument();
    const agents = await screen.findByRole('region', { name: 'Agents' });
    const names = within(agents).getAllByRole('heading');
    expect(names[0]).toHaveTextContent('Codex'); // It waits for the permission.
    expect(names.at(-1)).toHaveTextContent('Claude Code');
  });

  it('says that Continua reads only some projects', async () => {
    open('/agents', createSampleApi({ onlyProjects: ['harbor-api'] }));
    expect(
      await screen.findByRole('link', {
        name: 'Continua does not read all sessions of Claude Code, Codex, and Gemini CLI',
      })
    ).toBeInTheDocument();
  });

  it('counts the chosen time and compares it with the time before', async () => {
    setClockToNoon();
    keepView({ advanced: false, period: '7d' });
    const { api, user } = open('/agents');
    expect(await findNumber('Sessions', '29')).toHaveTextContent(
      '21 more than in the 7 days before'
    );
    expectScope('All projects', '7 days');
    expect(await findNumber('With a problem', '12')).toHaveTextContent(
      '41% of sessions, before 100%'
    );
    await user.click(screen.getByRole('button', { name: 'Today' }));
    expect(await findNumber('Sessions', `${await countToday(api)}`)).toBeInTheDocument();
  });

  it('shows only the projects that are chosen, on each page', async () => {
    const { user } = open('/agents');
    let picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'harbor-api' }));
    expect(await findNumber('Sessions', '10')).toBeInTheDocument();
    expectScope('harbor-api', 'All');
    picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'Also show ferry-maps' }));
    await user.keyboard('{Escape}');
    await user.click(screen.getByRole('link', { name: 'Sessions' }));
    expect(await screen.findByText('15 sessions')).toBeInTheDocument();
  });

  it('answers what went wrong with groups that lead to a proof', async () => {
    const { router, user } = open('/agents');
    await user.click(await screen.findByRole('button', { name: /^With a problem/ }));
    expect(router.state.location.search).toBe('?look=wrong');
    const titles = await screen.findAllByRole('heading', { level: 3 });
    expect(titles.map((title) => title.textContent)).toEqual([
      'A check failed, and the log did not say so',
      'Was stopped again and again',
      'Said that the tests pass, and no test run showed it',
      'The last run of a check still failed',
      'Kept running a command that failed',
    ]);
  });

  it('never shows a cost of 0 for a model without a price', async () => {
    const { user } = open('/agents?look=cost');
    expect(await findNumber('Estimated cost', '$16.00')).toHaveTextContent('or more');
    const models = await screen.findByRole('region', { name: 'By model' });
    const row = within(models).getByRole('rowheader', { name: 'gemini-3-pro' }).closest('tr')!;
    expect(row).toHaveTextContent('no known price');
    expect(row).not.toHaveTextContent('%');
    await user.click(screen.getByRole('button', { name: /Gemini CLI/ }));
    expect(await screen.findByText(/knows no list price/)).toBeInTheDocument();
    expect(await findNumber('Estimated cost', 'Not known')).toBeInTheDocument();
    expect(await screen.findByRole('group', { name: 'Tokens over time' })).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent('$0');
  });

  it('says what the tokens were for, the largest part first', async () => {
    const api = createSampleApi();
    const { spent } = await api.getOverview({});
    open('/agents?look=cost', api);
    const purposes = await screen.findByRole('region', { name: 'Where your tokens went' });
    const rows = within(purposes).getAllByRole('rowheader');
    expect(rows).toHaveLength(spent.by_purpose.length);
    expect(rows[0]).toHaveTextContent(/^Reading the conversation again.*Each answer reads all/);
    expect(rows[0].closest('tr')).toHaveTextContent('38%');
    expect(purposes).toHaveTextContent(
      /more than 200,000 tokens took \$[\d.,]+( or more)? \(31%\)/
    );
  });

  it('counts tokens where no model has a price', async () => {
    const api = createSampleApi();
    const overview = await api.getOverview({});
    vi.spyOn(api, 'getOverview').mockResolvedValue({
      ...overview,
      done: { ...overview.done, total: { ...overview.done.total, estimated_cost: undefined } },
      spent: {
        ...overview.spent,
        by_purpose: overview.spent.by_purpose.map(({ purpose, spent }) => ({
          purpose,
          spent: { tokens: purpose === 'subagents' ? 0 : spent.tokens },
        })),
        long_conversations: { tokens: 0 },
      },
    });
    open('/agents?look=cost', api);
    const purposes = await screen.findByRole('region', { name: 'Where your tokens went' });
    expect(within(purposes).getAllByRole('rowheader')).toHaveLength(5);
    expect(purposes).not.toHaveTextContent('$');
    expect(purposes).not.toHaveTextContent('200,000');
  });

  it('names a part without a price, and says that the others can be more', async () => {
    const api = createSampleApi();
    const overview = await api.getOverview({});
    const { total } = overview.done;
    vi.spyOn(api, 'getOverview').mockResolvedValue({
      ...overview,
      done: {
        ...overview.done,
        total: { ...total, estimated_cost: { ...total.estimated_cost!, partial: true } },
      },
      spent: {
        ...overview.spent,
        by_purpose: overview.spent.by_purpose.map(({ purpose, spent }) => ({
          purpose,
          spent: purpose === 'subagents' ? { tokens: 5_000_000 } : spent,
        })),
      },
    });
    open('/agents?look=cost', api);
    const purposes = await screen.findByRole('region', { name: 'Where your tokens went' });
    const row = within(purposes)
      .getByRole('rowheader', { name: /^Subagents/ })
      .closest('tr')!;
    expect(row).toHaveTextContent('no known price');
    expect(row).not.toHaveTextContent('%');
    expect(within(purposes).getAllByRole('rowheader')[0].closest('tr')).toHaveTextContent(
      'or more'
    );
  });

  it('compares today with yesterday until the same time', async () => {
    keepView({ period: 'today' });
    const api = createSampleApi();
    const overview = await api.getOverview({});
    vi.spyOn(api, 'getOverview').mockResolvedValue({
      ...overview,
      previous: { ...overview.done.total, sessions: 40, with_problems: 7, from: '', to: '' },
    });
    open('/agents', api);
    expect(await findNumber('Sessions', '44')).toHaveTextContent('+10% from this time yesterday');
    expect(await findNumber('With a problem', '23')).toHaveTextContent('yesterday 18%');
  });

  it('leads to the open suggestions', async () => {
    const { router, user } = open('/agents');
    const next = await screen.findByRole('region', { name: /Do next/ });
    expect(
      await within(next).findByText('A check fails, but your agent sees no error')
    ).toBeVisible();
    await user.click(within(next).getByRole('link', { name: /^All 9/ }));
    expect(router.state.location.pathname).toBe(PATHS.suggestions);
  });

  it('says the same number of things to do in the menu, on Home and on each page', async () => {
    keepView({ advanced: false });
    const { router } = open('/agents');
    expect(await screen.findByRole('link', { name: /^All 9/ })).toBeInTheDocument();
    const menu = within(screen.getByRole('navigation', { name: 'Sections' }));
    expect(menu.getByRole('link', { name: /^Suggestions/ })).toHaveTextContent('9');
    await act(() => router.navigate(PATHS.skills));
    const inSkills = await screen.findByRole('link', { name: /^To do ?3/ });
    expect(inSkills).toHaveAttribute('href', toDoPath('skills'));
    await act(() => router.navigate(PATHS.tools));
    expect(await screen.findByRole('link', { name: /^To do ?1/ })).toHaveAttribute(
      'href',
      toDoPath('tools')
    );
    await act(() => router.navigate(PATHS.suggestions));
    const about = await screen.findByRole('navigation', { name: 'What it is about' });
    expect(
      within(about)
        .getAllByRole('link')
        .map((link) => link.textContent)
    ).toEqual(['All 9', 'Skills 3', 'Tools and MCP 1', 'Instructions and habits 5']);
  });

  it('shows the suggestions without what could be switched off when that does not load', async () => {
    const api = createSampleApi();
    const { getCleanUp } = api;
    api.getCleanUp = async () => Promise.reject(new Error('Broken'));
    const { client } = open('/agents', api);
    expect(await screen.findAllByRole('link', { name: /^Open: / })).toHaveLength(4);
    expect(screen.queryByText(/^You could switch off/)).not.toBeInTheDocument();
    api.listClaims = async () => ({ claims: [], total: 0, outdated: false });
    api.getCleanUp = getCleanUp;
    await withoutSetup(api);
    api.getCleanUp = async () => ({ items: [], done: [], reading: true });
    await act(() => client.invalidateQueries());
    expect(
      await screen.findByText(/^Continua is still reading your sessions\. What/)
    ).toBeVisible();
    expect(screen.queryByText(/Nothing to change right now/)).not.toBeInTheDocument();
  });

  it('says so when the numbers do not come', async () => {
    const api = createSampleApi();
    const getOverview = vi.spyOn(api, 'getOverview').mockRejectedValueOnce(new Error('Busy.'));
    const { user } = open('/agents', api);
    expect(await screen.findByText('Could not count your sessions.')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await findNumber('Sessions', '44')).toBeInTheDocument();
    expect(getOverview).toHaveBeenCalledTimes(2);
  });
});

describe('the chosen projects, agent and time', () => {
  it('never shows the numbers of one time under the name of another', async () => {
    setClockToNoon();
    const api = createSampleApi();
    const { user } = open('/agents', api);
    expect(await findNumber('Sessions', '44')).toBeInTheDocument();
    let answer = () => {};
    const getOverview = api.getOverview.bind(api);
    api.getOverview = async (query) => {
      await new Promise<void>((resolve) => (answer = resolve));
      return getOverview(query);
    };
    await user.click(screen.getByRole('button', { name: 'Today' }));
    expectScope('All projects', 'Today');
    expect(screen.queryByText('44')).not.toBeInTheDocument();
    expect(screen.queryByText(/sessions had a problem/)).not.toBeInTheDocument();
    act(() => answer());
    expect(await findNumber('Sessions', `${await countToday(api)}`)).toBeInTheDocument();
  });

  it('lets go of a project and an agent that have no session any more', async () => {
    keepView({ agent: 'codex', projects: ['gone'] });
    const api = createSampleApi();
    const listSessions = api.listSessions.bind(api);
    api.listSessions = async (query, signal) => {
      const list = await listSessions(query, signal);
      const agents = list.facets.agents.filter(({ value }) => value !== 'codex');
      return { ...list, facets: { ...list.facets, agents } };
    };
    open('/agents', api);
    expect(await findNumber('Sessions', '44')).toBeInTheDocument();
    expectScope('All projects', 'All');
  });

  it('starts with everything when the browser holds something that it does not know', async () => {
    setClockToNoon();
    sessionStorage.setItem(
      'continua_coding_scope',
      JSON.stringify({ projects: 'harbor-api', period: 'century', agent: 'toString' })
    );
    open('/agents');
    expect(await findNumber('Sessions', '29')).toBeInTheDocument();
    expectScope('All projects', '7 days');
  });

  it('counts today by hour, however many sessions an hour has', async () => {
    setClockToNoon();
    keepView({ period: 'today' });
    const api = createSampleApi();
    const getActivity = api.getActivity.bind(api);
    api.getActivity = async (query, signal) => {
      const activity = await getActivity(query, signal);
      if (query.step !== 'hour') return activity;
      const values = { ...activity.values, sessions: activity.slots.map(() => 25) };
      return { ...activity, values };
    };
    open('/agents', api);
    const chart = await screen.findByRole('group', { name: 'Sessions over time' });
    expect(within(chart).getAllByRole('button', { name: /, \d+:00: 25$/ })).toHaveLength(24);
  });

  it('says so when the numbers of the chart do not come', async () => {
    const api = createSampleApi();
    const getActivity = api.getActivity.bind(api);
    let fails = true;
    api.getActivity = async (query, signal) => {
      if (fails && query.split) throw new Error('Busy.');
      return getActivity(query, signal);
    };
    const { user } = open('/agents', api);
    expect(await screen.findByText('Could not load the chart.')).toBeInTheDocument();
    expect(await findNumber('Sessions', '44')).toBeInTheDocument();
    fails = false;
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByRole('group', { name: 'Sessions over time' })).toBeInTheDocument();
  });
});

describe('the charts of Home', () => {
  const filtersOf = (search: string) => Object.fromEntries(new URLSearchParams(search));
  const findChart = (name: string) => screen.findByRole('group', { name: `${name} over time` });
  /** The last column in which something happened. */
  const lastColumn = (chart: HTMLElement) =>
    within(chart)
      .getAllByRole('button')
      .filter((column) => !/: (0|0 of 0)$/.test(column.getAttribute('aria-label')!))
      .at(-1)!;

  // Late in the evening, a session goes over midnight and is on both days.
  it.each([12, 23])('open the sessions of a day from its column, at %i:10', async (hour) => {
    vi.setSystemTime(new Date().setHours(hour, 10, 0, 0));
    keepView({ period: '30d' });
    const { router, user } = open('/agents');
    const column = lastColumn(await findChart('Sessions'));
    const count = /: (\d+)/.exec(column.getAttribute('aria-label')!)![1];
    await user.click(column);
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    const filters = filtersOf(router.state.location.search);
    expect(Object.keys(filters)).toEqual(['from', 'to']);
    expect(Date.parse(filters.to) - Date.parse(filters.from)).toBe(24 * 3_600_000);
    expect(await screen.findByText(new RegExp(`^${count} sessions? found$`))).toBeInTheDocument();
  });

  it('keep the number that is picked in the link of a column', async () => {
    setClockToNoon();
    const { router, user } = open('/agents?look=wrong');
    const wrong = await findChart('Sessions with a problem');
    await user.click(within(wrong).getAllByRole('button', { name: /: [1-9]\d* of \d+/ })[0]);
    expect(filtersOf(router.state.location.search)).toMatchObject({ problem: '1' });
    await act(() => router.navigate('/agents?look=cost'));
    await user.click(lastColumn(await findChart('Estimated cost')));
    expect(filtersOf(router.state.location.search)).toMatchObject({ sort: 'estimated_cost' });
  });

  it('lead from a kind and a model to their sessions', async () => {
    const { router, user } = open('/agents?look=wrong');
    const chart = await screen.findByRole('region', { name: 'Sessions with a problem' });
    await user.click(await within(chart).findByRole('link', { name: /^A check failed without/ }));
    expect(router.state.location.search).toBe('?fact=unmarked_failures');

    await act(() => router.navigate('/agents'));
    const sessions = await screen.findByRole('region', { name: 'Sessions' });
    await user.click(within(sessions).getByRole('button', { name: 'Model' }));
    await user.click(await within(sessions).findByRole('link', { name: /^Opus 5\.6/ }));
    expect(router.state.location.search).toBe('?model=claude-opus-5-6');
  });

  it('show only the project or the agent that is clicked, and split it by the next thing', async () => {
    const { user } = open('/agents');
    const chart = await screen.findByRole('region', { name: 'Sessions' });
    await user.click(await within(chart).findByRole('button', { name: /^harbor-api/ }));
    expect(await findNumber('Sessions', '10')).toBeInTheDocument();
    expectScope('harbor-api', 'All');
    expect(within(chart).queryByRole('button', { name: 'Project' })).not.toBeInTheDocument();
    expect(within(chart).getByRole('button', { name: 'Model' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it('say that there is no line of the weeks yet when the first session is new', async () => {
    const api = createSampleApi();
    const getActivity = api.getActivity.bind(api);
    api.getActivity = async (query, signal) => {
      const activity = await getActivity(query, signal);
      if (query.step !== 'week') return activity;
      const { sessions } = activity.values;
      const values = { ...activity.values, sessions: sessions.map(() => 0) };
      values.sessions[sessions.length - 1] = 4;
      values.with_problems = values.sessions.map((count) => count / 4);
      return { ...activity, values };
    };
    open('/agents', api);
    expect(await screen.findByText(/less than 3 weeks old/)).toHaveTextContent(
      'In the last 7 days, 1 of 4 sessions had a problem.'
    );
  });

  it('say what came after a change that the person made', async () => {
    open('/agents');
    const better = await screen.findByRole('region', { name: 'Is your setup getting better?' });
    expect(await within(better).findByText(/^Still measuring: \d+ of the 20/)).toBeInTheDocument();
  });

  it('leave that out without a change', async () => {
    const api = createSampleApi();
    const listFindings = api.listFindings.bind(api);
    api.listFindings = async (query) => {
      const list = await listFindings(query);
      return {
        ...list,
        findings: list.findings.filter(({ decision }) => decision.state === 'open'),
      };
    };
    open('/agents', api);
    await screen.findByRole('region', { name: 'Is your setup getting better?' });
    await screen.findAllByRole('link', { name: /^Open: / });
    expect(screen.queryByText('Did your change help?')).not.toBeInTheDocument();
  });
});

describe('the projects in the side menu', () => {
  const menu = async () => within(await screen.findByRole('group', { name: 'Projects' }));
  const trigger = () => screen.findByRole('button', { name: /^Projects: / });
  /** The projects of the list, in their order. The list is open only while this looks. */
  const names = async () => {
    fireEvent.click(await trigger());
    const list = screen.getByRole('dialog', { name: 'Choose projects' });
    const pins = within(list).queryAllByRole('button', { name: /^Pin / });
    const found = pins.map((pin) => pin.getAttribute('aria-label')!.replace('Pin ', ''));
    fireEvent.keyDown(list, { key: 'Escape' });
    return found;
  };

  /** The made-up sessions, where each project can be another one. */
  function changedApi(
    change: (project: CodingLatestSessions['projects'][number]) => void
  ): CodingApi {
    const api = createSampleApi();
    const listLatestSessions = api.listLatestSessions.bind(api);
    api.listLatestSessions = async (query, signal) => {
      const latest = structuredClone(await listLatestSessions(query, signal));
      latest.projects.forEach(change);
      return latest;
    };
    return api;
  }

  it('chooses with the keyboard, and gives the focus back', async () => {
    const { user } = open('/agents');
    const button = await trigger();
    button.focus();
    await user.keyboard('{Enter}');
    const picker = within(screen.getByRole('dialog', { name: 'Choose projects' }));
    expect(screen.getByRole('searchbox', { name: 'Search projects' })).toHaveFocus();
    await user.keyboard('{ArrowDown}{ArrowDown}');
    expect(picker.getByRole('button', { name: 'harbor-api' })).toHaveFocus();
    await user.keyboard('{ArrowUp}{ArrowUp}{ArrowUp}');
    expect(picker.getByRole('button', { name: 'ferry-maps' })).toHaveFocus();
    await user.keyboard('{Enter}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(button).toHaveFocus();
    expect(button).toHaveAccessibleName('Projects: ferry-maps');

    // The first one that is found is what Enter takes, and a letter goes to the field.
    await user.keyboard('{Enter}{ArrowDown}har');
    expect(screen.getByRole('searchbox')).toHaveValue('har');
    expect(screen.getByRole('searchbox')).toHaveAccessibleDescription(
      'Enter shows only harbor-api'
    );
    await user.keyboard('{Shift>}{Enter}{/Shift}');
    expect(screen.getByRole('dialog')).toBeInTheDocument();
    expect(button).toHaveAccessibleName('Projects: 2 projects');
    await user.keyboard('x');
    expect(screen.getAllByText('No matching projects.')[0]).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(button).toHaveFocus();
  });

  it('adds and takes out with Shift, and closes with a click outside', async () => {
    const { user } = open('/agents');
    const picker = await openPicker(user);
    const line = (name: string) => picker.getByRole('button', { name });
    expect(line('All projects')).toHaveAttribute('aria-pressed', 'true');
    await user.keyboard('{Shift>}');
    await user.click(line('harbor-api'));
    await user.click(line('quill-parser'));
    await user.click(line('ferry-maps'));
    await user.click(line('quill-parser'));
    await user.keyboard('{/Shift}');
    expect(line('harbor-api')).toHaveAttribute('aria-pressed', 'true');
    expect(line('ferry-maps')).toHaveAttribute('aria-pressed', 'true');
    expect(line('quill-parser')).toHaveAttribute('aria-pressed', 'false');
    await user.click(screen.getByRole('dialog').previousElementSibling!);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(await trigger()).toHaveAccessibleName('Projects: 2 projects');
    const again = await openPicker(user);
    await user.click(again.getByRole('button', { name: 'Leave out harbor-api' }));
    expect(await trigger()).toHaveAccessibleName('Projects: ferry-maps');
    await user.click(again.getByRole('button', { name: 'All projects' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(await trigger()).toHaveAccessibleName('Projects: All projects');
  });

  it('has no filter when each project is chosen one by one', async () => {
    const { user } = open('/agents');
    const picker = await openPicker(user);
    for (const button of picker.getAllByRole('button', { name: /^Also show / })) {
      await user.click(button);
    }
    expect(await trigger()).toHaveAccessibleName('Projects: All projects');
  });

  it('has the pinned projects first, also the next time', async () => {
    const { user } = open('/agents');
    const picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'Pin ferry-maps' }));
    // The lines stay where they are while the person looks at them.
    expect(picker.getAllByRole('button', { name: /^Pin / }).at(-1)).toHaveAccessibleName(
      'Pin ferry-maps'
    );
    await user.keyboard('{Escape}');
    expect((await names())[0]).toBe('ferry-maps');
    cleanup();
    open('/agents');
    await waitFor(async () => expect((await names())[0]).toBe('ferry-maps'));
  });

  it('is one line in the menu, whose list has only projects', async () => {
    const { user } = open('/agents');
    await trigger();
    expect((await menu()).getAllByRole('button')).toHaveLength(1);
    const picker = await openPicker(user);
    expect(picker.queryByRole('link')).toBeNull();
    await user.click(picker.getByRole('button', { name: 'harbor-api' }));
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(await trigger()).toHaveTextContent('harbor-api');
    expect((await menu()).getAllByText('harbor-api')).toHaveLength(1);
    expectScope('harbor-api', 'All');
  });

  it('opens the list of sessions when the page is about one session', async () => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({});
    const { router, user } = open(sessionPath(sessions[0].id), api);
    let picker = await openPicker(user);
    await user.keyboard('{Escape}');
    expect(router.state.location.pathname).toBe(sessionPath(sessions[0].id));
    picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'Also show harbor-api' }));
    await user.click(picker.getByRole('button', { name: 'Leave out harbor-api' }));
    await user.keyboard('{Escape}');
    expect(router.state.location.pathname).toBe(sessionPath(sessions[0].id));
    picker = await openPicker(user);
    // The list stays open for one more project.
    await user.click(picker.getByRole('button', { name: 'Also show harbor-api' }));
    await user.click(picker.getByRole('button', { name: 'Also show ferry-maps' }));
    expect(router.state.location.pathname).toBe(sessionPath(sessions[0].id));
    await user.keyboard('{Escape}');
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    expect(screen.getByRole('main')).toHaveFocus();
    expect(await trigger()).toHaveAccessibleName('Projects: 2 projects');
    expect(await screen.findByText('15 sessions')).toBeInTheDocument();
    // One press goes back.
    await act(() => router.navigate(-1));
    expect(router.state.location.pathname).toBe(sessionPath(sessions[0].id));
    picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'quill-parser' }));
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    await act(() => router.navigate(-1));
    expect(router.state.location.pathname).toBe(sessionPath(sessions[0].id));
  });

  it('keeps the order while the page is open, and puts a new project last', async () => {
    let turn = 0;
    const api = createSampleApi();
    const listLatestSessions = api.listLatestSessions.bind(api);
    api.listLatestSessions = async (query, signal) => {
      const { projects } = structuredClone(await listLatestSessions(query, signal));
      const [first, second, ...others] = projects;
      // Another project is used last each time, and one is new.
      return { projects: turn === 0 ? [second, ...others] : [first, ...others, second] };
    };
    const { client } = open('/agents', api);
    await waitFor(async () => expect(await names()).toHaveLength(4));
    const before = await names();
    turn = 1;
    await act(() => client.refetchQueries({ queryKey: ['coding', 'latest'] }));
    await waitFor(async () => expect(await names()).toHaveLength(5));
    expect((await names()).slice(0, 4)).toEqual(before);
    await act(() => client.refetchQueries({ queryKey: ['coding', 'latest'] }));
    expect((await names()).slice(0, 4)).toEqual(before);
    // The page loads anew.
    cleanup();
    open('/agents', api);
    await waitFor(async () => expect((await names()).at(-1)).toBe(before[0]));
  });

  it('keeps the place of a project that is gone for a moment', async () => {
    const api = createSampleApi();
    const { projects } = await api.listLatestSessions({ per_project: 1 });
    let shown = projects;
    api.listLatestSessions = async () => ({ projects: shown });
    const { client } = open('/agents', api);
    await waitFor(async () => expect(await names()).toHaveLength(5));
    const before = await names();
    const refetch = () => act(() => client.refetchQueries({ queryKey: ['coding', 'latest'] }));
    shown = projects.slice(1);
    await refetch();
    await waitFor(async () => expect(await names()).toEqual(before.slice(1)));
    shown = projects;
    await refetch();
    await waitFor(async () => expect(await names()).toEqual(before));
  });

  it.each(['importing', 'ready'] as const)(
    'sorts the projects once more after all sessions are read, from the state %s',
    async (start) => {
      const api = createSampleApi();
      const { projects } = await api.listLatestSessions({ per_project: 1 });
      const status = await api.getStatus();
      let shown = projects;
      let now: CodingStatus = {
        ...status,
        state: start,
        import: { ...status.import!, finished_at: undefined },
      };
      api.listLatestSessions = async () => ({ projects: shown });
      api.getStatus = async () => now;
      const { client } = open('/agents', api);
      const refetch = (key: string) =>
        act(() => client.refetchQueries({ queryKey: ['coding', key] }));
      await waitFor(async () => expect(await names()).toHaveLength(5));
      const before = await names();
      shown = [...projects].reverse();
      await refetch('latest');
      expect(await names()).toEqual(before);

      now = status;
      await refetch('status');
      const after = [...before].reverse();
      await waitFor(async () => expect(await names()).toEqual(after));
      // Another start of the server sorts nothing.
      shown = projects;
      now = { ...status, import: { ...status.import!, finished_at: undefined } };
      await refetch('status');
      now = status;
      await refetch('status');
      await refetch('latest');
      expect(await names()).toEqual(after);
    }
  );

  it('marks a project whose last session had a problem', async () => {
    const api = changedApi(({ repository, sessions }) => {
      sessions[0].facts = repository.name === 'harbor-api' ? [{ kind: 'ended_failing' }] : [];
    });
    const { user } = open('/agents', api);
    const picker = await openPicker(user);
    const problem = 'the last session had a problem';
    const line = (name: string) => picker.getByRole('button', { name });
    expect(line('harbor-api')).toHaveAttribute('aria-description', problem);
    expect(line('ferry-maps')).not.toHaveAttribute('aria-description');
  });

  it('has the projects that nobody used for 30 days behind one line', async () => {
    const old = new Date(Date.now() - 40 * 86_400_000).toISOString();
    const api = changedApi(({ repository, sessions }) => {
      if (['harbor-api', 'ferry-maps'].includes(repository.name)) {
        sessions[0].last_activity_at = old;
      }
    });
    const { user } = open('/agents', api);
    const picker = await openPicker(user);
    const line = (name: string) => picker.queryByRole('button', { name });
    expect(line('ferry-maps')).toBeNull();
    await user.type(picker.getByRole('searchbox'), 'ferry');
    expect(line('ferry-maps')).toHaveTextContent(/used .+ ago/);
    await user.clear(picker.getByRole('searchbox'));
    await user.click(picker.getByRole('button', { name: 'Show 2 not used for 30 days' }));
    expect(line('harbor-api')).toBeInTheDocument();
    // A chosen one stays in view, also when the list opens again.
    await user.click(picker.getByRole('button', { name: 'Also show ferry-maps' }));
    await user.click(picker.getByRole('button', { name: 'Hide 2 not used for 30 days' }));
    expect(line('harbor-api')).toBeNull();
    expect(line('ferry-maps')).toBeInTheDocument();
    expect(picker.getByRole('button', { name: 'Show 1 not used for 30 days' })).toHaveFocus();
    await user.keyboard('{Escape}');
    const again = await openPicker(user);
    expect(again.getByRole('button', { name: 'ferry-maps' })).toBeInTheDocument();
    expect(again.queryByRole('button', { name: 'harbor-api' })).toBeNull();
    // The keys still work when nothing is left to fold.
    await user.click(again.getByRole('button', { name: 'Show 1 not used for 30 days' }));
    await user.click(again.getByRole('button', { name: 'Pin harbor-api' }));
    await user.click(again.getByRole('button', { name: 'Hide 1 not used for 30 days' }));
    expect(again.queryByRole('button', { name: /not used for/ })).toBeNull();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('keeps a folded project in its place when it is used while the list is open', async () => {
    let last = new Date(Date.now() - 40 * 86_400_000).toISOString();
    const api = changedApi(({ repository, sessions }) => {
      if (repository.name === 'ferry-maps') sessions[0].last_activity_at = last;
    });
    const { client, user } = open('/agents', api);
    const picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'Show 1 not used for 30 days' }));
    const line = picker.getByRole('button', { name: 'ferry-maps' });
    line.focus();
    last = new Date().toISOString();
    await act(() => client.refetchQueries({ queryKey: ['coding', 'latest'] }));
    await waitFor(() => expect(line).not.toHaveTextContent('used'));
    expect(line).toHaveFocus();
  });

  it('has no fold when nobody used any project for 30 days', async () => {
    const old = new Date(Date.now() - 40 * 86_400_000).toISOString();
    const api = changedApi(({ sessions }) => (sessions[0].last_activity_at = old));
    const { user } = open('/agents', api);
    const picker = await openPicker(user);
    expect(picker.getAllByRole('button', { name: /^Pin / })).toHaveLength(5);
    await user.click(picker.getByRole('button', { name: 'harbor-api' }));
    const again = await openPicker(user);
    expect(again.getAllByRole('button', { name: /^Pin / })).toHaveLength(5);
    expect(again.queryByRole('button', { name: /not used for/ })).toBeNull();
  });

  it('adds a new project to the open list, below the others', async () => {
    const api = createSampleApi();
    const { projects } = await api.listLatestSessions({ per_project: 1 });
    let shown = projects.slice(1);
    api.listLatestSessions = async () => ({ projects: shown });
    const { client, user } = open('/agents', api);
    const picker = await openPicker(user);
    shown = projects;
    await act(() => client.refetchQueries({ queryKey: ['coding', 'latest'] }));
    const pins = await waitFor(() => {
      const found = picker.getAllByRole('button', { name: /^Pin / });
      expect(found).toHaveLength(5);
      return found;
    });
    expect(pins.at(-1)).toHaveAccessibleName(`Pin ${projects[0].repository.name}`);
  });

  it('keeps temporary folders in one folded line, and finds them by name', async () => {
    const api = changedApi(({ repository }) => {
      if (['harbor-api', 'ferry-maps'].includes(repository.name)) repository.temporary = true;
    });
    const { user } = open('/agents', api);
    const popover = await openPicker(user);
    expect(popover.queryByRole('button', { name: 'ferry-maps' })).not.toBeInTheDocument();
    await user.click(popover.getByRole('button', { name: 'Show 2 temporary folders' }));
    expect(popover.getByRole('button', { name: 'ferry-maps' })).toBeInTheDocument();
    // Its line stays where it is after a pin goes, so the keys still work.
    await user.click(popover.getByRole('button', { name: 'Pin ferry-maps' }));
    await user.click(popover.getByRole('button', { name: 'Pin ferry-maps' }));
    expect(popover.getByRole('button', { name: 'Pin ferry-maps' })).toHaveFocus();
    await user.click(popover.getByRole('button', { name: 'Hide 2 temporary folders' }));
    await user.type(popover.getByRole('searchbox'), 'ferry');
    expect(popover.getByRole('button', { name: 'ferry-maps' })).toBeInTheDocument();
  });

  it('opens the list of projects at its button, also where everything is drawn bigger', async () => {
    Object.defineProperty(Element.prototype, 'currentCSSZoom', { configurable: true, value: 1.2 });
    const place = vi
      .spyOn(Element.prototype, 'getBoundingClientRect')
      .mockReturnValue(new DOMRect(12, 96, 240, 36));
    try {
      const { user } = open('/agents');
      await openPicker(user);
      expect(screen.getByRole('dialog', { name: 'Choose projects' })).toHaveStyle({
        left: '10px',
        top: '114px',
      });
    } finally {
      place.mockRestore();
      delete (Element.prototype as { currentCSSZoom?: number }).currentCSSZoom;
    }
  });

  it('keeps the list of projects in the window, also where everything is drawn bigger', async () => {
    const { user } = open('/agents');
    // On the button, because jsdom does not hand such a value down.
    (await screen.findByRole('button', { name: /^Projects: / })).style.setProperty('--zoom', '1.2');
    await openPicker(user);
    // The 768 px of the window are 640 in the code, and 12 stay free below the list.
    expect(screen.getByRole('dialog', { name: 'Choose projects' })).toHaveStyle({
      maxHeight: '616px',
      top: '12px',
    });
  });

  it('stands above the sections of the menu', async () => {
    open('/agents');
    const projects = await screen.findByRole('group', { name: 'Projects' });
    const sections = screen.getByRole('navigation', { name: 'Sections' });
    expect(projects.compareDocumentPosition(sections)).toBe(Node.DOCUMENT_POSITION_FOLLOWING);
  });

  it('has every project, also one without a session in the chosen time', async () => {
    const api = createSampleApi();
    const listLatestSessions = api.listLatestSessions.bind(api);
    api.listLatestSessions = async (query, signal) =>
      query.from ? { projects: [] } : listLatestSessions(query, signal);
    keepView({ period: '7d' });
    open('/agents', api);
    expect(await names()).toHaveLength(5);
  });

  it('keeps the focus in the open list', async () => {
    const { user } = open('/agents');
    const picker = await openPicker(user);
    const search = picker.getByRole('searchbox');
    await user.tab({ shift: true });
    expect(picker.getAllByRole('button').at(-1)).toHaveFocus();
    await user.tab();
    expect(search).toHaveFocus();
    // Of the key that opened the list.
    fireEvent.keyDown(search, { key: 'Enter', repeat: true });
    expect(screen.getByRole('dialog', { name: 'Choose projects' })).toBeInTheDocument();
  });

  it('tells two projects of one name apart, also in the bar', async () => {
    const { user } = open('/agents', createSampleApi({ withCopy: true }));
    const picker = await openPicker(user);
    await user.click(picker.getByRole('button', { name: 'old/tidepool-shop' }));
    expect(await trigger()).toHaveAccessibleName('Projects: old/tidepool-shop');
    const inBar = screen.getByRole('button', { name: 'Leave out old/tidepool-shop' });
    expect(inBar).toHaveTextContent('tidepool-shopold');
  });
});

describe('two folders of one project', () => {
  const OLD = 'r-e8d315';
  const NOW = 'r-91c2aa';
  const kept = () => JSON.parse(sessionStorage.getItem('continua_coding_scope')!).projects;
  const card = async () => within(await screen.findByRole('region', { name: 'Projects' }));
  const join = async (user: UserEvent) => {
    const projects = await card();
    const first = await projects.findByRole('combobox', { name: 'First project', hidden: true });
    await user.selectOptions(first, OLD);
    const second = projects.getByRole('combobox', { name: 'Second project', hidden: true });
    await user.selectOptions(second, NOW);
    await user.click(projects.getByRole('button', { name: 'Join', hidden: true }));
  };

  it.each([PATHS.home, PATHS.settings])('ask nothing by themselves on %s', async (path) => {
    const { client } = open(path, createSampleApi({ withCopy: true }));
    await screen.findByRole('button', { name: /^Projects: / });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    expect(document.body).not.toHaveTextContent(/one project\?|join them|same repository/i);
    expect(screen.queryByRole('button', { name: /^(Join them|Keep apart)$/ })).toBeNull();
  });

  it('are joined and separated in the settings', async () => {
    const { user } = open(PATHS.settings, createSampleApi({ withCopy: true }));
    await join(user);
    const projects = await card();
    const button = await projects.findByRole('button', { name: 'Separate ~/old/tidepool-shop' });
    expect(projects.getByRole('status')).toHaveTextContent(/ is joined with /);
    expect(screen.getByRole('main')).toHaveFocus();
    await user.click(button);
    await waitFor(() =>
      expect(projects.queryByRole('button', { name: /^Separate/ })).not.toBeInTheDocument()
    );
    expect(projects.getByRole('status')).toHaveTextContent('is a project of its own again');
    expect(screen.getByRole('main')).toHaveFocus();
  });

  it('keep the filter when the answer comes after the person went to another page', async () => {
    keepView({ projects: [OLD] });
    const api = createSampleApi({ withCopy: true });
    const answerProject = api.answerProject.bind(api);
    let save = () => {};
    const saved = new Promise<void>((resolve) => (save = resolve));
    api.answerProject = async (...answer) => saved.then(() => answerProject(...answer));
    const { router, user } = open(PATHS.settings, api);
    await join(user);
    await act(() => router.navigate(PATHS.sessions));
    save();
    await screen.findByRole('button', { name: 'Projects: tidepool-shop' });
    expect(kept()).toEqual([NOW]);
  });

  it('are found by a search in a long list, and the rest shows after a click', async () => {
    const api = createSampleApi();
    const { projects, ...list } = await api.listProjects();
    const many = Array.from({ length: 30 }, (_, index) => ({
      ...projects[0],
      repository: { ...projects[0].repository, id: `many-${index}`, name: `shop-${index}` },
    }));
    api.listProjects = async () => ({ ...list, projects: many });
    const { user } = open(PATHS.settings, api);
    const settings = await card();
    const names = () => settings.queryAllByRole('heading', { name: /shop-\d/ });
    const search = await settings.findByRole('textbox', { name: 'Search projects' });
    expect(names()).toHaveLength(8);
    await user.click(settings.getByRole('button', { name: 'Show 20 of 22 more projects' }));
    await user.click(settings.getByRole('button', { name: 'Show 2 more projects' }));
    expect(names()).toHaveLength(30);
    await user.type(search, 'shop-29');
    await waitFor(() => expect(names()).toHaveLength(1));
    await user.clear(search);
    await user.type(search, 'boat');
    expect(await settings.findByText('No project matches “boat”.')).toBeInTheDocument();
  });

  it('say so when the answer is not saved', async () => {
    const api = createSampleApi({ withCopy: true });
    api.answerProject = () => Promise.reject(new Error('The disk is full.'));
    const { user } = open(PATHS.settings, api);
    await join(user);
    expect(await (await card()).findByRole('alert')).toHaveTextContent('The disk is full.');
  });

  /** The names of the two that nothing tells apart. */
  const bareNames = () => {
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    const bare: string[] = [];
    while (walker.nextNode()) {
      const text = walker.currentNode.textContent!;
      const beside = walker.currentNode.parentElement!.nextElementSibling?.textContent;
      if (!/(^|[^/])tidepool-shop/.test(text) || /^(old|projects)$/.test(beside ?? '')) continue;
      bare.push(text);
    }
    return bare;
  };

  it.each([
    ['Home', async () => PATHS.home],
    ['the problems of Home', async () => `${PATHS.home}?look=wrong`],
    ['the sessions', async () => PATHS.sessions],
    [
      'a session',
      async (api: CodingApi) =>
        sessionPath((await api.listSessions({ project: [OLD] })).sessions[0].id),
    ],
    ['the suggestions', async () => PATHS.suggestions],
    [
      'a finding',
      async (api: CodingApi) =>
        findingPath((await api.listFindings({ project: [NOW] })).findings[0].id),
    ],
    [
      'a draft',
      async (api: CodingApi) =>
        draftPath((await api.listFindings({ project: [NOW] })).findings[0].id, 'skill'),
    ],
    ['the evals', async () => PATHS.evals],
    ['What is done', async () => PATHS.done],
    ['the settings', async () => PATHS.settings],
  ])('have names that differ on %s', async (_page, pathIn) => {
    const api = createSampleApi({ withCopy: true });
    const { client, user } = open(await pathIn(api), api);
    await screen.findByRole('button', { name: /^Projects: / });
    await waitFor(() => expect(client.isFetching()).toBe(0));
    const main = screen.getByRole('main');
    const closed = within(main).queryByRole('button', {
      name: /more evals you could make|^What you decided/,
    });
    if (closed) await user.click(closed);
    await waitFor(() => expect(main).toHaveTextContent(/tidepool-shop/));
    expect(bareNames()).toEqual([]);
  });

  it('have names that differ where the person allowed only them', async () => {
    const api = createSampleApi({ withCopy: true });
    const getStatus = api.getStatus.bind(api);
    api.getStatus = async (signal) => ({
      ...(await getStatus(signal)),
      projects: [OLD, NOW].map((id) => ({ id, name: 'tidepool-shop' })),
    });
    open(PATHS.settings, api);
    for (const folder of ['old', 'projects']) {
      expect(
        await screen.findByRole('button', {
          name: `Take back the permission for ${folder}/tidepool-shop`,
        })
      ).toBeInTheDocument();
    }
  });

  it('can be any two, under the name of the last used one', async () => {
    const { api, user } = open(PATHS.settings);
    const answer = vi.spyOn(api, 'answerProject');
    const card = within(await screen.findByRole('region', { name: 'Projects' }));
    const first = await card.findByRole('combobox', { name: 'First project' });
    const button = card.getByRole('button', { name: 'Join' });
    await user.selectOptions(first, 'quill-parser');
    expect(button).toBeDisabled();
    const second = card.getByRole('combobox', { name: 'Second project' });
    expect(within(second).queryByRole('option', { name: 'quill-parser' })).toBeNull();
    await user.selectOptions(second, 'ferry-maps');
    await user.click(button);
    expect(answer).toHaveBeenCalledWith('r-c05d3e', { other: 'r-4b1e07', same: true });
    expect(
      await card.findByRole('button', { name: 'Separate ~/projects/ferry-maps' })
    ).toBeInTheDocument();
    expect(card.getByRole('combobox', { name: 'First project' })).toHaveValue('');
  });
});

describe('the simple view', () => {
  beforeEach(() => keepView({ advanced: false }));

  it('shows the steps of a session only from a proof', async () => {
    const api = createSampleApi();
    const id = await idOf(api, 'nested tables');
    const { router, user } = open(`/agents/sessions/${id}`, api);
    const problem = await screen.findByRole('region', {
      name: 'A check failed, and the log did not say so',
    });
    expect(
      within(problem).getByRole('heading', { name: '3 checks failed without a mark' })
    ).toBeVisible();
    expect(screen.queryByRole('navigation', { name: 'Requests' })).not.toBeInTheDocument();

    await user.click(within(problem).getAllByRole('link', { name: /go test/ })[0]);
    expect(router.state.location.search).toMatch(/^\?step=\d+$/);
    expect(await screen.findByRole('region', { name: 'Open step' })).toBeInTheDocument();
  });

  it('turns into the advanced view, and stays so', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/sessions/${await idOf(api, 'radar view')}`, api);
    await user.click(await screen.findByRole('button', { name: 'Show every step' }));
    expect(await screen.findByRole('navigation', { name: 'Requests' })).toBeInTheDocument();
    expect(screen.getByRole('switch', { name: 'Advanced view' })).toBeChecked();
    expect(localStorage.getItem('continua_coding_advanced')).toBe('1');
  });

  it('has the list of sessions too', async () => {
    const { user } = open(PATHS.home);
    const menu = await screen.findByRole('navigation', { name: 'Sections' });
    await user.click(within(menu).getByRole('link', { name: 'Sessions' }));
    expect(await screen.findByRole('table')).toBeInTheDocument();
  });
});

describe('the session list', () => {
  it('counts each choice as if no other one was chosen', async () => {
    const { user } = open(PATHS.sessions);
    const choices = within(await screen.findByRole('group', { name: 'Show' }));
    const named = () =>
      choices
        .getAllByRole('button')
        .slice(1)
        .map((button) => button.textContent);
    const problems = await choices.findByRole('button', { name: /^With a problem \d+$/ });
    const before = named();
    await user.click(problems);
    const count = /\d+$/.exec(problems.textContent!)![0];
    expect(await screen.findByText(`${count} sessions found`)).toBeInTheDocument();
    expect(named()).toEqual(before);
  });

  it('finds the session with the longest wait', async () => {
    const { router, user } = open(PATHS.sessions);
    await screen.findByText('44 sessions');
    await user.selectOptions(screen.getByLabelText('Order'), 'Longest wait first');
    await waitFor(() => expect(rowTitles()[0]).toBe('Build the radar view for the kiosk'));
    expect(screen.getByRole('columnheader', { name: 'Longest wait' })).toBeInTheDocument();
    expect(router.state.location.search).toBe('?sort=longest_wait');
  });

  it('sorts by a click on a column, and one more click brings back the newest first', async () => {
    const { router, user } = open(PATHS.sessions);
    await screen.findByText('44 sessions');
    const newest = rowTitles()[0];
    await user.click(screen.getByRole('button', { name: 'Worked' }));
    await waitFor(() => expect(router.state.location.search).toBe('?sort=length'));
    await user.click(screen.getByRole('button', { name: 'Cost' }));
    await waitFor(() => expect(router.state.location.search).toBe('?sort=estimated_cost'));
    expect(screen.getByRole('columnheader', { name: 'Cost' })).toHaveAttribute(
      'aria-sort',
      'descending'
    );
    expect(screen.getByRole('columnheader', { name: 'Worked' })).not.toHaveAttribute('aria-sort');
    expect(screen.getByLabelText('Order')).toHaveValue('estimated_cost');
    await waitFor(() => expect(rowTitles()[0]).not.toBe(newest));

    await user.click(screen.getByRole('button', { name: 'Cost' }));
    await waitFor(() => expect(rowTitles()[0]).toBe(newest));
    expect(router.state.location.search).toBe('');
  });

  it('keeps its filters in the URL and says when nothing matches', async () => {
    const { router, user } = open(PATHS.sessions);
    await user.click(await screen.findByRole('button', { name: /Codex/ }));
    expect(await screen.findByText('10 sessions')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Blocked calls/ }));
    expect(await screen.findByText('1 session found')).toBeInTheDocument();
    expect(router.state.location.search).toBe('?fact=blocked_calls');

    await user.type(screen.getByLabelText('Search inside sessions'), 'nothing like this');
    expect(await screen.findByText(/^No session matches/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Clear the search' }));
    expect(await screen.findByText('10 sessions')).toBeInTheDocument();
  });

  it('shows the time and the model of a link as filters that a click takes out', async () => {
    setClockToNoon();
    keepView({ period: 'today' });
    const now = new Date();
    const start = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 25);
    const link = `from=${start.toISOString()}&to=${now.toISOString()}&model=claude-opus-5-6`;
    const { api, router, user } = open(`${PATHS.sessions}?${link}`);
    const { total } = await api.listSessions({ model: 'claude-opus-5-6' });
    expect(total).toBeLessThan(44);
    expect(await screen.findByText(`${total} sessions found`)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Leave out the filter Opus 5.6' }));
    expect(await screen.findByText('44 sessions found')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Leave out the filter \d+ \w+ to \d+ / }));
    expect(await screen.findByText(`${await countToday(api)} sessions`)).toBeInTheDocument();
    expect(router.state.location.search).toBe('');
  });

  it('lets go of the time of a link when the person chooses a period', async () => {
    const { router, user } = open(`${PATHS.sessions}?from=2020-01-01&to=2020-01-02&problem=1`);
    expect(await screen.findByText(/^No session matches/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '30 days' }));
    expect(await screen.findByText('23 sessions found')).toBeInTheDocument();
    expect(router.state.location.search).toBe('?problem=1');
  });

  it('keeps the chosen problem in its list when no session has it', async () => {
    keepView({ period: 'today', agent: 'codex' });
    open(`${PATHS.sessions}?fact=compacted`);
    expect(await screen.findByText(/^No session matches/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Compacted 0' })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it('finds text inside the sessions and opens the place', async () => {
    const { router, user } = open(PATHS.sessions);
    await user.type(await screen.findByLabelText('Search inside sessions'), 'explain the ROUNDING');
    expect(await screen.findByText('1 session found')).toBeInTheDocument();
    const row = screen.getAllByRole('row').at(-1)!;
    expect(row).toHaveTextContent('Prompt');
    expect(within(row).getByText('Explain the rounding').tagName).toBe('MARK');
    await user.click(within(row).getByRole('link'));
    await user.click(screen.getByRole('link', { name: 'Open session' }));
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
    const { user } = open('/agents/sessions?q=nothing%20like%20this', api);
    expect(await screen.findByText(/^No session matches/)).toBeInTheDocument();
    let answer = () => {};
    const signals: Array<AbortSignal | undefined> = [];
    api.listSessions = async (query, signal) => {
      signals.push(signal);
      if (query.q === 'rounding') await new Promise<void>((resolve) => (answer = resolve));
      return listSessions(query);
    };
    await user.clear(screen.getByLabelText('Search inside sessions'));
    await user.type(screen.getByLabelText('Search inside sessions'), 'rounding');
    expect(await screen.findByText('Searching')).toBeInTheDocument();
    expect(screen.queryByText(/^No session matches/)).not.toBeInTheDocument();
    expect(signals.at(-1)).toBeInstanceOf(AbortSignal);
    act(() => answer());
    expect(await screen.findByText(/sessions? found/)).toBeInTheDocument();
  });

  it('shows only the sessions of a day after a click on its column, and all after another', async () => {
    const { router, user } = open(PATHS.sessions);
    const days = await screen.findByRole('group', { name: 'Sessions over time' });
    const day = within(days)
      .getAllByRole('button')
      .find((column) => !column.hasAttribute('disabled'))!;
    const [, count] = /: (\d+) sessions?,/.exec(day.getAttribute('aria-label')!)!;
    await user.click(day);
    expect(await screen.findByText(new RegExp(`^${count} sessions? found$`))).toBeInTheDocument();
    expect(router.state.location.search).toMatch(/^\?from=.+&to=.+/);
    await user.click(
      within(days).getByRole('button', { name: day.getAttribute('aria-label')!, pressed: true })
    );
    expect(await screen.findByText('44 sessions')).toBeInTheDocument();
    expect(router.state.location.search).toBe('');
  });

  it('shows a session beside the list, and opens it only from there', async () => {
    const { router, user } = open(PATHS.sessions);
    const list = await screen.findByRole('table', { name: 'Sessions' });
    const link = within(list).getAllByRole('link')[2];
    await user.click(link);
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    const peek = screen.getByRole('region', { name: `The session ${link.textContent}` });
    expect(await within(peek).findByRole('region', { name: 'What you asked' })).toBeInTheDocument();
    await user.keyboard('j');
    expect(screen.queryByRole('region', { name: `The session ${link.textContent}` })).toBeNull();
  });

  it('opens a session with Enter, also where a click only shows it', async () => {
    const { router } = open(PATHS.sessions);
    const list = await screen.findByRole('table', { name: 'Sessions' });
    const [first, second] = within(list).getAllByRole('link');
    expect(first).toHaveAttribute('aria-current', 'true');
    second.focus();
    // The focus alone changes nothing beside the list.
    expect(first).toHaveAttribute('aria-current', 'true');
    // As the browser does for the key.
    fireEvent.click(second, { detail: 0 });
    await waitFor(() => expect(router.state.location.pathname).not.toBe(PATHS.sessions));
  });

  it('keeps the session beside the list when a newer one comes in', async () => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({ limit: 5 });
    let shown = sessions.slice(1);
    vi.spyOn(api, 'listSessions').mockImplementation(async () => ({
      sessions: shown,
      total: shown.length,
      facets: { agents: [], facts: [], models: [], repositories: [] } as never,
    }));
    const { client } = open(PATHS.sessions, api);
    const name = { name: `The session ${sessions[1].title}` };
    expect(await screen.findByRole('region', name)).toBeInTheDocument();
    shown = sessions;
    await act(() => client.refetchQueries({ queryKey: ['coding'] }));
    expect(await screen.findByRole('link', { name: sessions[0].title })).toBeInTheDocument();
    expect(screen.getByRole('region', name)).toBeInTheDocument();
  });

  it('opens a session with one click where there is no room beside the list', async () => {
    setMatchMediaMatches(false);
    const { router, user } = open(PATHS.sessions);
    const list = await screen.findByRole('table', { name: 'Sessions' });
    expect(screen.queryByRole('region', { name: /^The session / })).not.toBeInTheDocument();
    await user.click(within(list).getAllByRole('link')[2]);
    expect(router.state.location.pathname).toMatch(/^\/agents\/sessions\/.+/);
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
    const { user } = open(PATHS.sessions, api);
    await screen.findByText('260 sessions');
    for (const shown of [100, 150, 200, 250, 260]) {
      await user.click(screen.getByRole('button', { name: 'Show more' }));
      await waitFor(() =>
        expect(document.querySelectorAll('[data-session-row]')).toHaveLength(shown)
      );
    }
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });
});

describe('the models in a row', () => {
  it('names the first of many, and says how many more there are', async () => {
    const api = createSampleApi();
    const { sessions, ...rest } = await api.listSessions({});
    const models = ['claude-opus-5-6', 'claude-sonnet-5-6', 'claude-haiku-5-5', 'claude-fable-5-2'];
    vi.spyOn(api, 'listSessions').mockResolvedValue({
      ...rest,
      sessions: [{ ...sessions[0], models }],
      total: 1,
    });
    open(PATHS.sessions, api);
    const more = await screen.findByText('+3');
    expect(more.closest('td')).toHaveTextContent(/Opus 5\.6.*and 3 more$/i);
    expect(more.closest('[title]')).toHaveAttribute('title', expect.stringMatching(/Fable 5\.2/i));
  });
});

describe('a session', () => {
  it('goes to a check that failed without a mark with one key', async () => {
    const api = createSampleApi();
    const { router, user } = open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    await screen.findByRole('heading', { level: 1, name: /Accept nested tables in the parser/ });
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

  it('says what the last test run showed when the agent said that the tests pass', async () => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({ fact: 'said_passed' });
    const { facts, id } = sessions[0];
    const step = facts.find(({ kind }) => kind === 'said_passed')!.step!;
    open(sessionPath(id));
    const problem = await screen.findByRole('region', {
      name: 'Said that the tests pass, and no test run showed it',
    });
    expect(problem).toHaveTextContent('Said that the tests pass, but no test ran');
    expect(within(problem).getByRole('link', { name: 'Open the step' })).toHaveAttribute(
      'href',
      stepPath(step)
    );
  });

  it('proves a command that kept failing with that row only', async () => {
    const api = createSampleApi();
    const { sessions } = await api.listSessions({ fact: 'failed_again' });
    const getSession = api.getSession.bind(api);
    api.getSession = async (id) => {
      const detail = await getSession(id);
      const { label, step } = detail.session.facts.find(({ kind }) => kind === 'failed_again')!;
      const at = detail.session.started_at;
      const same = (part: object) => ({
        kind: 'error' as const,
        at,
        title: label,
        step: { ...step!, ...part },
      });
      return {
        ...detail,
        problems: [
          same({ step_id: 'before', seq: step!.seq - 1 }),
          same({ step_id: 'other', seq: step!.seq + 1, subagent_id: 'a' }),
          same({}),
        ],
      };
    };
    open(`/agents/sessions/${sessions[0].id}`, api);
    const section = await screen.findByRole('region', {
      name: 'Kept running a command that failed',
    });
    expect(within(section).getAllByRole('link', { name: /^Open the step/ })).toHaveLength(1);
  });

  it('says that nobody typed a request', async () => {
    const api = createSampleApi();
    const getSession = api.getSession.bind(api);
    api.getSession = async (id) => {
      const detail = await getSession(id);
      const [first, ...others] = detail.requests;
      return { ...detail, requests: [{ ...first, automatic: true }, ...others] };
    };
    const page = `/agents/sessions/${await idOf(api, 'nested tables')}`;
    const { user } = open(page, api);
    expect(await screen.findByText('Not typed, a program asked for it')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Show every step' }));
    expect(await screen.findByText('Not typed, a program asked for it')).toBeInTheDocument();
  });

  it('does not show a 0 for tokens that the history leaves out', async () => {
    const api = createSampleApi();
    const none = { input: 0, cache_write: 0, cache_read: 0, output: 0 };
    const getSession = api.getSession.bind(api);
    api.getSession = async (id) => {
      const detail = await getSession(id);
      return {
        ...detail,
        session: { ...detail.session, estimated_cost: undefined, tokens: none },
        requests: detail.requests.map((request) => ({ ...request, tokens: none })),
      };
    };
    open(`/agents/sessions/${await idOf(api, 'nested tables')}`, api);
    const numbers = await screen.findByRole('group', { name: 'This session in numbers' });
    expect(numbers).toHaveTextContent('Claude Code kept no counts for it');
    expect(numbers).toHaveTextContent('without tokens there is no cost');
    expect(document.body).not.toHaveTextContent('0 output');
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
    expect(router.state.location.pathname).toBe(PATHS.sessions);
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

/** Leaves only what came up in the sessions, and nothing about the skills and the setup. */
async function withoutSetup(api: CodingApi) {
  const list = await api.listSkills({});
  vi.spyOn(api, 'listSkills').mockResolvedValue({ ...list, skills: [], notes: [] });
  vi.spyOn(api, 'getCleanUp').mockResolvedValue({ items: [], done: [], reading: false });
}

/** Leaves out what came up in the sessions. */
async function withoutClaims(api: CodingApi) {
  vi.spyOn(api, 'listClaims').mockResolvedValue({ claims: [], total: 0, outdated: false });
  const findings = await api.listFindings({});
  vi.spyOn(api, 'listFindings').mockResolvedValue({ ...findings, findings: [] });
}

/** The rows of the list, when the open one stands beside it. */
const toDecide = async () =>
  within(await screen.findByRole('region', { name: 'What you can do' }))
    .getAllByRole('button')
    .filter((button) => button.hasAttribute('aria-current'));

/** Those that are in view before the person asks for more. */
const FIRST = 8;

describe('the suggestions', () => {
  it('says how many problems there are, and shows the first ones', async () => {
    const api = createSampleApi();
    const list = await api.listClaims({ grouped: true });
    const long = list.claims.find(({ kind }) => kind === 'long_sessions')!;
    vi.spyOn(api, 'listClaims').mockResolvedValue({
      ...list,
      claims: [...list.claims, { ...long, id: 'claim_cache', kind: 'lost_cache' }],
    });
    const { user } = open(PATHS.suggestions, api);
    expect(await screen.findByText('10 things to improve')).toBeInTheDocument();
    expect(await toDecide()).toHaveLength(FIRST);
    await user.click(screen.getByRole('button', { name: 'Show 2 more' }));
    expect(await toDecide()).toHaveLength(10);
  });

  it('has a problem of several projects once, and the change of each of them', async () => {
    const { user } = open(PATHS.suggestions);
    const title = 'A check fails, but your agent sees no error';
    const row = await screen.findByRole('button', { name: new RegExp(title) });
    expect(row).toHaveTextContent('2 projects');
    await user.click(row);
    const item = within(screen.getByRole('article', { name: title }));
    const pick = item.getByRole('combobox', { name: /Each project needs its own change/ });
    const names = within(pick)
      .getAllByRole('option')
      .map((option) => option.textContent!);
    expect(names).toHaveLength(2);
    for (const name of names) {
      await user.selectOptions(pick, name);
      expect(item.getByRole('heading', { name: `What Continua saw in ${name}` })).toBeVisible();
    }
  });

  it('goes on with the next project of the same problem after a decision', async () => {
    const { user } = open(PATHS.suggestions);
    const name = 'A check fails, but your agent sees no error';
    await user.click(await screen.findByRole('button', { name: new RegExp(name) }));
    await user.click(
      within(screen.getByRole('article', { name })).getByRole('button', { name: 'I did this' })
    );
    await waitFor(() =>
      expect(screen.getByRole('button', { name: new RegExp(name) })).not.toHaveTextContent(
        '2 projects'
      )
    );
    const item = within(screen.getByRole('article', { name }));
    expect(item.queryByRole('combobox')).not.toBeInTheDocument();
  });

  it('keeps what was decided behind a closed line', async () => {
    const { user } = open(PATHS.suggestions);
    await toDecide();
    await user.click(within(screen.getByRole('article')).getByRole('button', { name: 'Dismiss' }));
    await user.type(screen.getByLabelText('Why is this not useful?'), 'I read the output myself');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(await screen.findByText('8 things to improve')).toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: 'Done' }));
    const line = await screen.findByRole('button', { name: /^What you decided/ });
    expect(screen.queryByRole('region', { name: 'Not useful for you' })).not.toBeInTheDocument();
    await user.click(line);
    expect(screen.getByRole('region', { name: 'Not useful for you' })).toHaveTextContent(
      'Your reason: I read the output myself'
    );
  });

  it('opens the one that a link names, with its proof', async () => {
    const api = createSampleApi();
    const { claims } = await api.listClaims({});
    const long = claims.find(({ kind }) => kind === 'long_sessions')!;
    open(`${PATHS.suggestions}#${long.id}`, api);
    await waitFor(() => expect(document.getElementById(long.id)).toHaveFocus());
    const item = within(document.getElementById(long.id)!);
    expect(item.getByRole('heading', { level: 2 })).toHaveTextContent(
      'Long sessions take a large part of the cost'
    );
    expect(item.getByRole('link', { name: 'Show the proof' })).toHaveAttribute(
      'href',
      `/agents/sessions/${long.proof[0].session_id}`
    );
  });

  it('opens one at a time beside the list', async () => {
    const { user } = open(PATHS.suggestions);
    const [first, second] = await toDecide();
    expect(first).toHaveAttribute('aria-current', 'true');
    for (let clicks = 0; clicks < 2; clicks += 1) {
      await user.click(second);
      expect(first).toHaveAttribute('aria-current', 'false');
      expect(second).toHaveAttribute('aria-current', 'true');
      const title = screen.getByRole('article').getAttribute('aria-label')!;
      expect(second).toHaveTextContent(title);
      expect(screen.getByRole('heading', { level: 2, name: title })).toBeInTheDocument();
      expect(screen.getAllByRole('heading', { name: /^What Continua saw/ })).toHaveLength(1);
    }
  });

  describe('without room beside the list', () => {
    beforeEach(() => setMatchMediaMatches(false));

    it('opens one at a time below its title, and closes it', async () => {
      const { user } = open(PATHS.suggestions);
      const list = within(await screen.findByRole('region', { name: 'What you can do' }));
      // The titles alone fit on a phone, so none is open at first.
      const closed = list.getAllByRole('button', { expanded: false });
      expect(closed).toHaveLength(FIRST);
      const [first, second] = closed;
      await user.click(first);
      expect(first).toHaveAttribute('aria-expanded', 'true');
      scrollIntoView.mockClear();
      await user.click(second);
      expect(second).toHaveAttribute('aria-expanded', 'true');
      expect(first).toHaveAttribute('aria-expanded', 'false');
      expect(second.closest('li')).toContainElement(screen.getByRole('article'));
      // What closed above it was as high as a screen.
      expect(scrollIntoView.mock.contexts).toEqual([second]);
      await user.click(second);
      expect(screen.queryByRole('article')).not.toBeInTheDocument();
      expect(second).toHaveFocus();
    });

    it('opens the one that a link names', async () => {
      const api = createSampleApi();
      const { claims } = await api.listClaims({});
      const { id } = claims.find(({ kind }) => kind === 'long_sessions')!;
      open(`${PATHS.suggestions}#${id}`, api);
      await waitFor(() => expect(document.getElementById(id)).toHaveFocus());
      expect(scrollIntoView.mock.contexts.at(-1)).toBe(document.getElementById(id)!.closest('li'));
    });
  });

  it('takes a decision about what has no finding, and takes it back', async () => {
    const api = createSampleApi();
    const decide = vi.spyOn(api, 'decide');
    const { claims } = await api.listClaims({ grouped: true });
    const { id, says } = claims.find(({ kind }) => kind === 'long_sessions')!;
    const name = 'Long sessions take a large part of the cost';
    const { user } = open(`${PATHS.suggestions}#${id}`, api);
    const item = within(await screen.findByRole('article', { name }));
    await user.click(item.getByRole('button', { name: 'I did this' }));
    await waitFor(() => expect(decide.mock.calls[0][0].ids).toEqual([id]));
    await user.click(screen.getByRole('link', { name: 'Done' }));
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    const done = within(screen.getByRole('region', { name: 'You made the change' }));
    await user.click(
      await done.findByRole('button', { name: `Take this back: ${plainSentence(says)}` })
    );
    await user.click(screen.getByRole('link', { name: 'To do' }));
    expect(await screen.findByRole('button', { name: new RegExp(name) })).toBeInTheDocument();
  });

  it('offers to undo a decision, and says where it went', async () => {
    const { user } = open(PATHS.suggestions);
    const [first] = await toDecide();
    const item = within(screen.getByRole('article'));
    const title = item.getByRole('heading', { level: 2 }).textContent!;
    expect(first).toHaveTextContent(title);
    await user.click(item.getByRole('button', { name: 'I did this' }));
    const saved = await screen.findByRole('status');
    expect(saved).toHaveTextContent('You find it under “Done”');
    expect(saved).toHaveFocus();
    expect(await screen.findByText('8 things to improve')).toBeInTheDocument();
    expect(screen.queryByRole('article', { name: title })).not.toBeInTheDocument();
    await user.click(within(saved).getByRole('button', { name: 'Undo' }));
    expect(await screen.findByText('9 things to improve')).toBeInTheDocument();
    expect((await toDecide())[0]).toHaveTextContent(title);
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('is as it was after a look at a proof', async () => {
    const { router, user } = open(PATHS.suggestions);
    await user.click((await toDecide())[1]);
    await user.click(screen.getByRole('link', { name: 'Show the proof' }));
    await waitFor(() => expect(router.state.location.pathname).not.toBe(PATHS.suggestions));
    await act(() => router.navigate(-1));
    expect((await toDecide())[1]).toHaveAttribute('aria-current', 'true');
  });

  it('says quietly that the list is from before the last work of an agent', async () => {
    const api = createSampleApi();
    const list = await api.listClaims({ grouped: true });
    vi.spyOn(api, 'listClaims').mockResolvedValue({ ...list, outdated: true });
    open(PATHS.suggestions, api);
    await toDecide();
    expect(screen.getByText('Updating')).toBeInTheDocument();
  });

  it('says what came back without a change to suggest', async () => {
    const api = createSampleApi();
    const { claims, total } = await api.listClaims({ grouped: true });
    const says = 'The skill `sql-review` failed 6 of 8 times, in 3 of the 5 sessions that used it.';
    vi.spyOn(api, 'listClaims').mockImplementation(async ({ decided }) =>
      decided
        ? { claims: [], total: 0, outdated: false }
        : {
            claims: [
              ...claims,
              {
                ...claims[0],
                id: 'claim_failing',
                kind: 'failing_extension',
                says,
                change: undefined,
                finding_id: undefined,
                extension: { kind: 'skill', name: 'sql-review' },
              },
            ],
            total: total + 1,
            outdated: false,
          }
    );
    const { user } = open(PATHS.suggestions, api);
    // It is no problem of the list, because there is nothing to do about it.
    expect(await screen.findByText('9 things to improve')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Also seen 1 thing/ }));
    expect(screen.getByText(/failed 6 of 8 times/)).toHaveTextContent('The skill sql-review');
  });

  it('has what no session used in the entry of what can go', async () => {
    const api = createSampleApi();
    const { claims } = await api.listClaims({ grouped: true });
    const { id } = claims.find(({ kind }) => kind === 'unused_extension')!;
    open(`${PATHS.suggestions}#${id}`, api);
    expect(
      await screen.findByRole('article', { name: '5 skills were never used' })
    ).toBeInTheDocument();
    expect(screen.getByRole('checkbox', { name: 'pdf-forms' })).toBeInTheDocument();
    expect((await toDecide()).filter((row) => /never used/.test(row.textContent!))).toHaveLength(1);
  });

  it('says only what is known when no problem is left', async () => {
    const api = createSampleApi();
    vi.spyOn(api, 'listClaims').mockResolvedValue({ claims: [], total: 0, outdated: false });
    await withoutSetup(api);
    const { client } = open(PATHS.suggestions, api);
    expect(await screen.findByText('Nothing to change right now')).toBeInTheDocument();

    vi.mocked(api.getCleanUp).mockResolvedValue({ items: [], done: [], reading: true });
    await act(() => client.invalidateQueries());
    expect(await screen.findByText('Nothing found so far')).toBeInTheDocument();
    expect(screen.getByText(/still reading your sessions/)).toBeInTheDocument();
  });

  it('says so when it cannot load what the person decided', async () => {
    const api = createSampleApi();
    const { getCleanUp } = api;
    api.getCleanUp = async () => Promise.reject(new Error('Broken'));
    const { user } = open(PATHS.done, api);
    expect(await screen.findByText('Could not load all that you decided.')).toBeInTheDocument();
    api.getCleanUp = getCleanUp;
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.queryByText(/^Could not load/)).not.toBeInTheDocument());
  });

  it('keeps the focus on the tab, and shows one message at a time', async () => {
    const { user } = open(PATHS.suggestions);
    await toDecide();
    await user.click(await screen.findByRole('button', { name: /^5 skills were never used/ }));
    await user.click(screen.getByRole('button', { name: 'Keep pdf-forms' }));
    expect(await screen.findByRole('status')).toHaveTextContent('Saved.');
    await user.click((await toDecide())[0]);
    await user.click(
      within(screen.getByRole('article')).getByRole('button', { name: 'I did this' })
    );
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Undo'));
    expect(screen.getAllByRole('status')).toHaveLength(1);
    const tab = screen.getByRole('link', { name: 'Done' });
    await user.click(tab);
    expect(await screen.findByRole('region', { name: 'Did it help?' })).toBeInTheDocument();
    expect(tab).toHaveFocus();
  });

  it('names a second case of a project in short', async () => {
    const api = createSampleApi();
    const list = await api.listClaims({ grouped: true });
    const [first, second] = list.claims.filter(({ kind }) => kind === 'unmarked_failures');
    const says = `The tool ${'search '.repeat(12)}returned about 20,000 tokens each time.`;
    const output = { ...first, kind: 'large_output' as const, finding_id: undefined, says };
    vi.spyOn(api, 'listClaims').mockResolvedValue({
      claims: [
        {
          ...output,
          id: 'claim_1',
          says: 'It is long.',
          same_change: [{ id: 'claim_2', about: 'More.' }],
        },
        { ...output, id: 'claim_3' },
        { ...output, id: 'claim_4', repository: second.repository },
      ],
      total: 3,
      outdated: false,
    });
    await withoutSetup(api);
    open(PATHS.suggestions, api);
    expect(await screen.findByText('1 thing to improve')).toBeInTheDocument();
    expect((await toDecide())[0]).toHaveTextContent('2 projects, 4 cases');
    const options = screen.getAllByRole('option').map((option) => option.textContent!);
    expect(options).toHaveLength(3);
    expect(options[0]).toMatch(/, 1 of 2: It is long, and 1 more like it$/);
    expect(options[1]).toMatch(/, 2 of 2: The tool search .+…$/);
    for (const option of options) expect(option.length).toBeLessThan(80);
  });

  it('offers a prompt, and no line for the file, when the change is a task', async () => {
    const api = createSampleApi();
    const [first] = (await api.listClaims({ grouped: true })).claims;
    const claim: CodingClaim = {
      ...first,
      kind: 'refused_command',
      finding_id: undefined,
      same_change: undefined,
      says: 'A hook blocked `git push`.',
      change: 'Write one line into CLAUDE.md that says what the hook asks for.',
      where: undefined,
      can_add: false,
    };
    vi.spyOn(api, 'listClaims').mockResolvedValue({ claims: [claim], total: 1, outdated: false });
    await withoutSetup(api);
    const { user } = open(PATHS.suggestions, api);
    const writeText = vi.spyOn(navigator.clipboard, 'writeText');
    await user.click(await screen.findByRole('button', { name: 'Copy prompt' }));
    expect(writeText).toHaveBeenCalledWith(
      expect.stringContaining('A hook blocked `git push`. Write one line into CLAUDE.md')
    );
    expect(screen.queryByRole('button', { name: 'Copy the change' })).not.toBeInTheDocument();
    expect(screen.queryByText('CLAUDE.md')).not.toBeInTheDocument();
  });

  it('lets the agent write the line, and adds it only after a yes', async () => {
    const api = createSampleApi({ fullSetup: true, helper: 'ready', repairMs: 0 });
    const { claims } = await api.listClaims({ grouped: true });
    const { id } = claims.find(({ kind }) => kind === 'refused_command')!;
    const { user } = open(`${PATHS.suggestions}#${id}`, api);
    const article = within(
      await screen.findByRole('article', { name: /a command that is refused/ })
    );
    expect(await article.findByText(/You see the line before it is added/)).toHaveTextContent(
      'uses a part of your plan’s limit'
    );
    const changeSetup = vi.spyOn(api, 'changeSetup');
    const write = { name: 'Let Claude Code write the line' };
    await user.click(article.getByRole('button', write));
    const add = { name: 'Add it to CLAUDE.md' };
    await article.findByRole('button', add, { timeout: 5000 });
    expect(article.getByText(/Claude Code wrote this line/)).toHaveTextContent('I saw that in');
    expect(changeSetup).not.toHaveBeenCalled();
    await user.click(article.getByRole('button', { name: 'Discard the line' }));

    await user.click(await article.findByRole('button', write));
    await user.click(await article.findByRole('button', add, { timeout: 5000 }));
    expect(changeSetup).toHaveBeenCalledWith({
      action: 'add_advice',
      ids: [id],
      shown: expect.stringContaining('open a pull request'),
    });
  });

  it('shows at once that the agent works, also with an old answer on its way', async () => {
    const api = createSampleApi({ fullSetup: true, helper: 'ready', repairMs: 60_000 });
    const { claims } = await api.listClaims({ grouped: true });
    const { id } = claims.find(({ kind }) => kind === 'refused_command')!;
    const { client, user } = open(`${PATHS.suggestions}#${id}`, api);
    const button = await screen.findByRole('button', { name: 'Let Claude Code write the line' });
    const wait: { over?: () => void } = {};
    const until = () => new Promise<void>((resolve) => (wait.over = resolve));
    const start = api.startRepair.bind(api);
    vi.spyOn(api, 'startRepair').mockImplementationOnce(async (body) => {
      await until();
      return start(body);
    });
    await user.click(button);
    expect(await screen.findByRole('button', { name: 'Starting…' })).toBeInTheDocument();
    let answer = () => {};
    vi.spyOn(api, 'listRepairs').mockImplementationOnce(
      () => new Promise((resolve) => (answer = () => resolve({ repairs: [] })))
    );
    void client.invalidateQueries({ queryKey: ['coding', 'repairs'] });
    wait.over!();
    expect(await screen.findByText('Claude Code works on it')).toBeInTheDocument();
    await act(async () => {
      answer();
      await new Promise((resolve) => setTimeout(resolve, 50));
    });
    expect(screen.getByText('Claude Code works on it')).toBeInTheDocument();
  });

  it('lets the agent write a skill for work that comes back', async () => {
    const api = createSampleApi({ helper: 'ready', repairMs: 0 });
    const { claims } = await api.listClaims({ grouped: true });
    const { finding_id, id } = claims.find(({ kind }) => kind === 'repeated')!;
    const { user } = open(`${PATHS.suggestions}#${id}`, api);
    const write = await screen.findByRole('button', { name: 'Let Claude Code write the skill' });
    expect(screen.getByText(/You see the file before it is saved/)).toHaveTextContent(
      'uses a part of your plan’s limit'
    );
    expect(screen.getByRole('link', { name: 'Write it yourself' })).toBeInTheDocument();
    await user.click(write);
    const save = await screen.findByRole('button', { name: 'Save the skill' }, { timeout: 5000 });
    expect(screen.getByText(/^Read it before you save it/)).toBeInTheDocument();
    expect(await screen.findByText(/^# Start the local setup$/)).toBeInTheDocument();
    await user.click(save);
    expect(
      await screen.findByText(
        'Saved. New sessions can use the skill. Continua changed ~/code/harbor-api/.agents/skills/start-local-setup/SKILL.md.'
      )
    ).toBeInTheDocument();
    const state = async () => (await api.getFinding(finding_id!)).finding.decision.state;
    expect(await state()).toBe('applied');
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(async () => expect(await state()).toBe('open'));
  });

  it('has a way on when the written line is not there', async () => {
    const api = createSampleApi({ fullSetup: true, helper: 'ready', repairMs: 0 });
    const list = await api.listClaims({ grouped: true });
    const { id } = list.claims.find(({ kind }) => kind === 'refused_command')!;
    vi.spyOn(api, 'listClaims').mockResolvedValue(list);
    const { user } = open(`${PATHS.suggestions}#${id}`, api);
    const write = { name: 'Let Claude Code write the line' };
    await user.click(await screen.findByRole('button', write));
    expect(
      await screen.findByText(/Continua can’t show it here/, {}, { timeout: 5000 })
    ).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Discard the line' }));
    expect(await screen.findByRole('button', write)).toBeInTheDocument();
  });

  describe('with one change for several checks', () => {
    /** The checks of all projects, as if they were of one. */
    async function sameChange() {
      const api = createSampleApi();
      const { claims } = await api.listClaims({});
      const checks = claims.filter(({ kind }) => kind === 'unmarked_failures');
      const [first, ...others] = checks;
      vi.spyOn(api, 'listClaims').mockResolvedValue({
        claims: [
          {
            ...first,
            same_change: others.map(({ finding_id, id, says }) => ({
              id,
              about: says,
              finding_id,
            })),
          },
        ],
        total: 1,
        outdated: false,
      });
      await withoutSetup(api);
      return {
        api,
        count: checks.length,
        title: 'A check fails, but your agent sees no error',
      };
    }

    it('names the change once, and each check below it', async () => {
      const { api, count, title } = await sameChange();
      expect(count).toBeGreaterThan(1);
      open(PATHS.suggestions, api);
      const item = within(await screen.findByRole('article', { name: title }));
      expect(item.getAllByText(new RegExp(CHANGE_TEXT.slice(0, 30)))).toHaveLength(1);
      expect(item.getAllByRole('listitem')).toHaveLength(count);
      expect(await toDecide()).toHaveLength(1);
    });

    it('takes one decision for all of them', async () => {
      const { api, count, title } = await sameChange();
      const decide = vi.spyOn(api, 'decide');
      const { user } = open(PATHS.suggestions, api);
      const item = within(await screen.findByRole('article', { name: title }));
      await user.click(item.getByRole('button', { name: 'I did this' }));
      await waitFor(() => expect(screen.queryByRole('article')).not.toBeInTheDocument());
      expect(await screen.findByText('Nothing to change right now')).toBeInTheDocument();
      await user.click(screen.getByRole('link', { name: 'Done' }));
      await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
      const done = screen.getByRole('region', { name: 'You made the change' });
      await waitFor(() =>
        expect(within(done).getAllByText(/the agent got no error/).length).toBeGreaterThanOrEqual(
          count
        )
      );
      expect(decide).toHaveBeenCalledTimes(1);
      expect(decide.mock.calls[0][0].ids).toHaveLength(count);
      const entry = within(done)
        .getAllByRole('listitem')
        .find((one) => within(one).getAllByRole('link').length === count)!;
      await user.click(within(entry).getByRole('button', { name: /^Take this back/ }));
      await user.click(screen.getByRole('link', { name: 'To do' }));
      expect(await screen.findByRole('article', { name: title })).toBeInTheDocument();
      expect(decide.mock.lastCall![0].ids).toHaveLength(count);
    });

    it('leaves out a check that the person decided about', async () => {
      const { api, count } = await sameChange();
      const { findings } = await api.listFindings({});
      const one = findings.find(({ kind }) => kind === 'unmarked_failures')!;
      await api.decide({ ids: [one.id], state: 'rejected', reason: 'I know' });
      open(PATHS.suggestions, api);
      const [item] = await screen.findAllByRole('article');
      expect(within(item).queryAllByRole('listitem')).toHaveLength(count === 2 ? 0 : count - 1);
    });

    it('leads from Home to the place in the list', async () => {
      const { api, title } = await sameChange();
      const { router, user } = open('/agents', api);
      await user.click(await screen.findByRole('link', { name: `Open: ${title}` }));
      expect(router.state.location.pathname).toBe(PATHS.suggestions);
      await waitFor(() => expect(screen.getByRole('article', { name: title })).toHaveFocus());
    });
  });
});

describe('a finding', () => {
  it('copies the exact change', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/suggestions/${(await findingOf(api, 'quill-parser')).id}`, api);
    const writeText = vi.spyOn(navigator.clipboard, 'writeText');
    await user.click(await screen.findByRole('button', { name: 'Copy the change' }));
    expect(writeText).toHaveBeenCalledWith(CHANGE_TEXT);
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  it('needs a reason for “Not useful”', async () => {
    const api = createSampleApi();
    const decide = vi.spyOn(api, 'decide');
    const { user } = open(`/agents/suggestions/${(await findingOf(api, 'quill-parser')).id}`, api);
    const writes = () => screen.queryByText(/^Continua (writes into this|makes this new) file/);
    const notUseful = await screen.findByRole('button', { name: 'Not useful' });
    expect(writes()).toHaveTextContent(/CLAUDE\.md$/);
    await user.click(notUseful);
    await user.type(screen.getByLabelText('Why is this not useful?'), '   ');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Write a reason first.');
    expect(decide).not.toHaveBeenCalled();

    await user.type(screen.getByLabelText('Why is this not useful?'), 'I read the output myself');
    await user.click(screen.getByRole('button', { name: 'Save the reason' }));
    expect(
      await screen.findByText(/Not useful for you: I read the output myself/)
    ).toBeInTheDocument();
    expect(writes()).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Take this back' }));
    expect(await screen.findByRole('button', { name: 'I applied this' })).toBeInTheDocument();
  });

  it('measures from the moment that the change was applied', async () => {
    const api = createSampleApi();
    const { user } = open(`/agents/suggestions/${(await findingOf(api, 'quill-parser')).id}`, api);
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
    open(`/agents/suggestions/${(await findingOf(api, repository)).id}`, api);
    expect(await screen.findByText(sentence)).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent(/fixed|solved/i);
  });
});

describe('the other kinds of findings', () => {
  it('counts the sessions where another command worked, and does not call it a fix', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'tidepool-shop', 'worked_instead');
    open(`/agents/suggestions/${id}`, api);
    expect(
      await screen.findByText(/In 4 of 5 sessions, another command worked within the next 3/)
    ).toBeInTheDocument();
    expect(screen.getByText(/^This folder is on the branch/)).toHaveTextContent(
      'cart-total, so other worktrees get the line only after you commit and merge it.'
    );
    expect(document.body).not.toHaveTextContent(/fix/i);
  });

  it('gives no advice for a problem that was not seen again', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'weather-kiosk', 'not_seen_again');
    open(`/agents/suggestions/${id}`, api);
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
    const { user } = open(`/agents/suggestions/${id}`, api);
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
    const decide = vi.spyOn(api, 'decide');
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { user } = open(`/agents/suggestions/${id}`, api);
    await user.click(await screen.findByRole('button', { name: 'I made the skill' }));
    await waitFor(() =>
      expect(screen.getByLabelText('Name of the skill')).toHaveValue('start-work')
    );
    await user.click(screen.getByRole('button', { name: 'Save the name' }));
    expect(
      await screen.findByText('No session in this repository since the change.')
    ).toBeVisible();
    expect(decide).toHaveBeenCalledWith({ ids: [id], state: 'applied', skill: 'start-work' });
  });
});

describe('a draft', () => {
  it('keeps the changes of the user when text is only kept for longer', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { router, user } = open(`/agents/suggestions/${id}/skill`, api);
    const file = await screen.findByLabelText('.agents/skills/start-work/SKILL.md');
    fireEvent.change(file, { target: { value: '---\nname: begin\n---\n' } });
    await act(() => router.navigate('/agents/settings'));
    await user.click(await screen.findByRole('button', { name: 'For ever' }));
    await act(() => router.navigate(`/agents/suggestions/${id}/skill`));
    expect(await screen.findByLabelText('.agents/skills/begin/SKILL.md')).toBeInTheDocument();
  });

  it('goes away with the session that it quotes', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'quill-parser');
    const { cases } = await api.getFinding(id);
    const { files } = await api.getDraft(id, 'eval');
    const { router, user } = open(`/agents/suggestions/${id}/eval`, api);
    const prompt = files[0].text;
    expect(await screen.findByLabelText(/instruction\.md/)).toHaveValue(prompt);
    await router.navigate(`/agents/sessions/${cases[0].step.session_id}`);
    await user.click(await screen.findByRole('button', { name: 'Delete from Continua' }));
    await user.click(screen.getByRole('button', { name: 'Delete session' }));
    await screen.findByText('43 sessions');
    await router.navigate(`/agents/suggestions/${id}/eval`);
    expect(await screen.findByLabelText(/instruction\.md/)).not.toHaveValue(prompt);
  });

  const copied = () => vi.spyOn(navigator.clipboard, 'writeText');

  it('makes a skill that the user can change, in the folder of its name', async () => {
    const api = createSampleApi();
    const { id } = await findingOf(api, 'harbor-api', 'repeated');
    const { user } = open(`/agents/suggestions/${id}`, api);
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
    const { user } = open(`/agents/suggestions/${id}/eval`, api);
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
    open(`/agents/suggestions/${id}`, api);
    expect(await screen.findByText(/Continua keeps no text of your sessions/)).toBeInTheDocument();
    expect(screen.queryByRole('link', { name: /Create/ })).not.toBeInTheDocument();
  });
});

describe('the other pages', () => {
  it('has what to do with the skills in Suggestions, and all of them in a table', async () => {
    const { router, user } = open(toDoPath('skills'));
    expect(
      await screen.findByText('1 skill needs a repair, and you could remove 5')
    ).toBeInTheDocument();
    const repair = within(
      screen.getByRole('article', { name: 'The skill release-notes needs a repair' })
    );
    expect(repair.getByText(/^It says to run/)).toHaveTextContent(
      'It says to run npm run changelog, which failed.'
    );
    const writeText = vi.spyOn(navigator.clipboard, 'writeText');
    await user.click(repair.getByRole('button', { name: /^Copy repair prompt/ }));
    expect(writeText.mock.calls[0][0]).toMatch(/^This is about my skill release-notes \(.+\)\. /);
    expect(writeText.mock.calls[0][0]).toContain('correct the skill');

    // Skills with the same fault are one thing to do.
    await user.click(screen.getByRole('button', { name: /^5 skills were never used/ }));
    const remove = within(screen.getByRole('article', { name: '5 skills were never used' }));
    expect(remove.getByRole('checkbox', { name: 'pdf-forms' })).toBeChecked();
    // Those of a plugin only go with all of it, so no button here can switch them off.
    expect(remove.getByRole('link', { name: 'design-kit:icons' })).toBeInTheDocument();
    expect(remove.queryByRole('button', { name: /^Switch (it|them) off/ })).toBeNull();
    expect(remove.getByRole('link', { name: 'Look at the plugin' })).toHaveAttribute(
      'href',
      toDoPath('tools', SERVERS_OFF)
    );

    await act(() => router.navigate(PATHS.skills));
    await user.click(await screen.findByRole('link', { name: /^All skills/ }));
    const all = within(screen.getByRole('table', { name: 'All skills' }));
    expect(all.getAllByRole('rowheader')).toHaveLength(7);
    const row = all.getByRole('link', { name: 'pdf-forms' }).closest('tr')!;
    expect(within(row).getByRole('link', { name: /^Never used/ })).toHaveAttribute(
      'href',
      toDoPath('skills', 'skills-unused')
    );
    await user.type(screen.getByRole('textbox', { name: 'Find a skill' }), 'SQL');
    await waitFor(() => expect(all.getAllByRole('rowheader')).toHaveLength(1));
    await user.click(all.getByRole('link', { name: 'sql-review' }));
    expect(router.state.location.pathname).toBe('/agents/skills/sql-review');
    // The table stays as it is beside the skill, with the focus.
    expect(all.getAllByRole('rowheader')).toHaveLength(1);
    expect(all.getByRole('link', { name: 'sql-review' })).toHaveFocus();
  });

  it('leads to the plugin of a skill that no session used', async () => {
    const api = createSampleApi();
    const cleanUp = await api.getCleanUp({});
    const items = cleanUp.items.filter(({ kind }) => kind === 'plugin');
    api.getCleanUp = async () => ({ ...cleanUp, items });
    const { user } = open('/agents/skills/design-kit:icons', api);
    await user.click(await screen.findByRole('link', { name: 'Switch the plugin off' }));
    const plugin = await screen.findByRole('article', { name: 'You could switch off 1 plugin' });
    expect(within(plugin).getByRole('checkbox', { name: 'design-kit' })).toBeChecked();
  });

  it('keeps what it knows in view when a part does not load', async () => {
    const api = createSampleApi();
    api.listClaims = async () => Promise.reject(new Error('It broke'));
    open(PATHS.suggestions, api);
    expect(await screen.findByText('Could not load all suggestions.')).toBeVisible();
    const rows = await toDecide();
    expect(rows.length).toBeGreaterThan(1);
    expect(screen.getByRole('link', { name: `Suggestions ${rows.length}` })).toBeInTheDocument();
  });

  it('opens with a hash that is no text', async () => {
    open(`${PATHS.suggestions}#100%`);
    expect((await toDecide()).length).toBeGreaterThan(1);
  });

  it('does not say that one project only uses a skill when others are left out', async () => {
    const projects = [REPOSITORIES.harbor.id, REPOSITORIES.quill.id];
    sessionStorage.setItem('continua_coding_scope', JSON.stringify({ projects }));
    open(PATHS.skills);
    expect(await screen.findByRole('region', { name: 'What is broken?' })).toBeInTheDocument();
    expect(screen.queryByRole('region', { name: 'Which belong in one project?' })).toBeNull();
  });

  it('does not say 0 while it still looks for what can go', async () => {
    const api = createSampleApi();
    const listSkills = api.listSkills.bind(api);
    let answer = () => {};
    const wait = new Promise<void>((resolve) => (answer = resolve));
    api.listSkills = async (query) => {
      await wait;
      return listSkills(query);
    };
    open(PATHS.tools, api);
    const tile = await screen.findByRole('link', { name: /could be switched off/ });
    expect(tile).toHaveTextContent('–');
    await act(async () => answer());
    await waitFor(() => expect(tile).toHaveTextContent(/[1-9]/));
  });

  it('sorts a table by each column, and shows only what comes from one place', async () => {
    const { router, user } = open(toolsPath('all'));
    const table = within(await screen.findByRole('table', { name: 'MCP servers' }));
    const names = () => table.getAllByRole('rowheader').map((cell) => cell.textContent);
    const all = names();
    // What asks for something is first.
    expect(all[0]).toBe('calendar');
    await user.click(table.getByRole('button', { name: 'Server' }));
    expect(names()).toEqual([...all].sort((a, b) => a!.localeCompare(b!)));
    expect(table.getByRole('columnheader', { name: 'Server' })).toHaveAttribute(
      'aria-sort',
      'ascending'
    );
    await user.click(table.getByRole('button', { name: 'Server' }));
    expect(names()).toEqual([...all].sort((a, b) => b!.localeCompare(a!)));
    // What nobody knows is at the end, both ways.
    for (let clicks = 0; clicks < 2; clicks += 1) {
      await user.click(table.getByRole('button', { name: 'Last use' }));
      expect(table.getAllByRole('row').at(-1)!.querySelectorAll('td')[4]).toHaveTextContent('–');
    }
    await user.click(screen.getByRole('button', { name: /^Provider/ }));
    expect(names()).toContain('browser');
    expect(names()).not.toContain('calendar');
    // The way back from another page finds it as it was.
    expect(router.state.location.search).toContain('from=provider');
    await act(() => router.navigate(PATHS.home));
    await act(() => router.navigate(-1));
    await screen.findByRole('table', { name: 'MCP servers' });
    expect(screen.getByRole('button', { name: /^Provider/ })).toHaveAttribute(
      'aria-pressed',
      'true'
    );
  });

  it.each([
    [`${PATHS.skills}?show=to-do`, 'skills'],
    [`${PATHS.tools}?show=to-do`, 'tools'],
  ] as const)('leads from the old address %s to Suggestions', async (path, area) => {
    const { router } = open(path);
    await waitFor(() => expect(router.state.location.pathname).toBe(PATHS.suggestions));
    expect(router.state.location.search).toBe(`?about=${area}`);
  });

  it('shows the picked skill beside the page when there is room', async () => {
    const api = createSampleApi();
    const listExtensions = vi.spyOn(api, 'listExtensions');
    const { user } = open(`${PATHS.skills}?show=all`, api);
    const link = await screen.findByRole('link', { name: 'release-notes' });
    expect(screen.queryByRole('region', { name: /^The skill / })).not.toBeInTheDocument();
    await user.click(link);
    const card = await screen.findByRole('region', { name: 'The skill release-notes' });
    expect(card).toHaveTextContent('This skill needs a repair.');
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Skills');
    const asked = listExtensions.mock.calls.length;
    await user.click(
      within(screen.getByRole('table', { name: 'All skills' })).getByRole('link', {
        name: 'pdf-forms',
      })
    );
    expect(screen.getByRole('region', { name: 'The skill pdf-forms' })).toHaveTextContent(
      'No session used this skill.'
    );
    expect(listExtensions).toHaveBeenCalledTimes(asked);
  });

  it('gives a skill a page of its own where there is no room beside the list', async () => {
    setMatchMediaMatches(false);
    const { router, user } = open(`${PATHS.skills}?show=all&q=notes`);
    await user.click(await screen.findByRole('link', { name: 'release-notes' }));
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('release-notes');
    expect(screen.queryByRole('table', { name: 'All skills' })).not.toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: 'Skills' }));
    expect(router.state.location.pathname).toBe(PATHS.skills);
    expect(await screen.findByRole('textbox', { name: 'Find a skill' })).toHaveValue('notes');
  });

  it('leads from a skill to its proof and to the sessions that used it', async () => {
    setMatchMediaMatches(false);
    const { router, user } = open('/agents/skills/release-notes');
    expect(await screen.findByRole('link', { name: 'See it in a session' })).toHaveAttribute(
      'href',
      expect.stringMatching(/^\/agents\/sessions\//)
    );
    await user.click(screen.getByRole('button', { name: /^How it is used/ }));
    expect(screen.getByRole('table', { name: 'Opened on each model' })).toHaveTextContent(
      /\d of \d+ sessions/
    );
    const last = screen.getByRole('region', { name: 'Last sessions with it' });
    await user.click(await within(last).findByRole('link', { name: /^All \d+$/ }));
    expect(router.state.location.pathname).toBe(PATHS.sessions);
    const total = Number(/^All (\d+)/.exec(last.textContent!.replace(/.*?(All)/, '$1'))![1]);
    await screen.findByText(`${total} ${total === 1 ? 'session' : 'sessions'} found`);
    await user.click(screen.getByRole('button', { name: /^Leave out the filter Skill / }));
    expect(router.state.location.search).toBe('');
  });

  it('starts with pictures of the skills, and leads from each number to its list', async () => {
    keepView({ advanced: false });
    const { router, user } = open(PATHS.skills);
    const used = within(await screen.findByRole('region', { name: 'Which skills are used?' }));
    expect(used.getAllByRole('link').length).toBeGreaterThan(1);
    // A bar says in words what it shows.
    expect(used.getAllByRole('img')[0]).toHaveAccessibleName(
      /^Started by the agent in \d+ sessions?, by you in \d+$/
    );
    for (const title of [
      'Which ones get no use, and what do they cost?',
      'What is broken?',
      'Do they help?',
      'Which belong in one project?',
    ]) {
      expect(screen.getByRole('region', { name: title })).toBeInTheDocument();
    }
    await user.click(screen.getByRole('link', { name: /needs? a repair/ }));
    expect(router.state.location.pathname).toBe(PATHS.suggestions);
    expect(router.state.location.search).toBe('?about=skills');
    expect(
      await screen.findByRole('article', { name: 'The skill release-notes needs a repair' })
    ).toBeInTheDocument();
  });

  it('asks for the chosen time in the pictures, and not in the lists', async () => {
    keepView({ advanced: false, period: '7d' });
    const api = createSampleApi();
    const uses = vi.spyOn(api, 'listSkillUses');
    const { user } = open(PATHS.skills, api);
    await screen.findByRole('region', { name: 'What is broken?' });
    // What belongs in one project is about all time.
    expect(uses.mock.calls.map(([{ from }]) => Boolean(from)).sort()).toEqual([false, true]);
    expect(screen.getByRole('link', { name: /used in the last 7 days$/ })).toBeInTheDocument();
    const period = within(screen.getByRole('group', { name: 'Period' }));
    await user.click(period.getByRole('button', { name: 'All' }));
    expect(await screen.findByRole('link', { name: /of \d+ skills used$/ })).toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: /^All skills/ }));
    expect(screen.queryByRole('group', { name: 'Period' })).not.toBeInTheDocument();
    expect(screen.getByText('All time')).toBeInTheDocument();
  });

  it('asks what belongs in one project only while no project is chosen', async () => {
    keepView({ advanced: false, projects: ['r-91c2aa'] });
    open(PATHS.skills);
    expect(await screen.findByRole('region', { name: 'What is broken?' })).toBeInTheDocument();
    expect(
      screen.queryByRole('region', { name: 'Which belong in one project?' })
    ).not.toBeInTheDocument();
  });

  it.each([
    ['the list of the skills', 'listSkills'],
    ['the uses', 'listSkillUses'],
  ] as const)(
    'asks for its numbers at once, and only once, when %s comes last',
    async (_, last) => {
      keepView({ advanced: false, period: '7d' });
      const api = createSampleApi();
      let answer = () => {};
      const isTime = new Promise<void>((resolve) => (answer = resolve));
      const list = api.listSkills.bind(api);
      const use = api.listSkillUses.bind(api);
      const signals: Array<AbortSignal | undefined> = [];
      const skills = vi.spyOn(api, 'listSkills').mockImplementation(async (query) => {
        if (last === 'listSkills') await isTime;
        return list(query);
      });
      const uses = vi.spyOn(api, 'listSkillUses').mockImplementation(async (query, signal) => {
        signals.push(signal);
        if (last === 'listSkillUses') await isTime;
        return use(query);
      });
      open(PATHS.skills, api);
      await waitFor(() => expect(uses).toHaveBeenCalledTimes(2));
      // What answers first is on the page, and nothing that is on its way ends for that.
      if (last === 'listSkillUses') await screen.findByRole('link', { name: /^All skills \d+/ });
      answer();
      expect(await screen.findByRole('region', { name: 'Do they help?' })).toBeInTheDocument();
      expect(skills).toHaveBeenCalledTimes(1);
      expect(uses).toHaveBeenCalledTimes(2);
      expect(signals.some((signal) => signal?.aborted)).toBe(false);
    }
  );

  it('says so when the uses do not load', async () => {
    const api = createSampleApi();
    const uses = vi.spyOn(api, 'listSkillUses').mockRejectedValue(new Error('Broken'));
    const { user } = open(PATHS.skills, api);
    expect(await screen.findByText('Could not look at how your skills are used.')).toBeVisible();
    uses.mockRestore();
    await user.click(screen.getByRole('button', { name: /again/i }));
    expect(await screen.findByRole('region', { name: 'What is broken?' })).toBeInTheDocument();
  });

  it('has the uses and the models over time only in the advanced view', async () => {
    const { user } = open(PATHS.skills);
    await user.click(await screen.findByRole('link', { name: 'Over time' }));
    expect(await screen.findByText('How often your skills were opened')).toBeInTheDocument();
    expect(screen.getByText('Which model opens which skill')).toBeInTheDocument();
    await user.click(screen.getByRole('switch', { name: /Advanced/ }));
    expect(screen.queryByText('How often your skills were opened')).not.toBeInTheDocument();
    expect(screen.queryByRole('link', { name: 'Over time' })).not.toBeInTheDocument();
    expect(await screen.findByRole('region', { name: 'What is broken?' })).toBeInTheDocument();
  });

  it.each([
    [PATHS.home, 'How is it going with your coding agents?'],
    [PATHS.sessions, 'What did your agents do?'],
    [PATHS.skills, 'Do your skills help your agent?'],
    [PATHS.tools, 'Do your agent’s tools work, and does it need them all?'],
    [PATHS.evals, 'Which skills make the work better?'],
    [PATHS.suggestions, 'What can you change, so that your agents work better?'],
    [PATHS.connect, 'Let your agent ask Continua'],
    [PATHS.settings, 'What may Continua read, keep and change?'],
  ])('says on %s what the page is for, before any number', async (path, purpose) => {
    open(path);
    // Two pages have another branch for the time before their list is there.
    if (path === PATHS.skills) await screen.findByRole('region', { name: 'What is broken?' });
    if (path === PATHS.tools) await screen.findByRole('region', { name: /^Which servers work/ });
    const text = await screen.findByText(purpose);
    // Nothing on the page itself stands before it.
    const page = text.parentElement!.parentElement!;
    expect(page.previousElementSibling).toBeNull();
  });

  it('starts with the servers in one list, those with a next step first', async () => {
    keepView({ advanced: false });
    const { router, user } = open(PATHS.tools);
    const servers = within(await screen.findByRole('region', { name: /^Which servers work/ }));
    const rows = servers.getAllByRole('listitem');
    expect(rows[0]).toHaveTextContent('Not used: calendar');
    expect(rows.at(-1)).not.toHaveTextContent('Not used');
    expect(await screen.findByRole('region', { name: /^Which commands fail/ })).toBeInTheDocument();
    expect(screen.getByRole('region', { name: /own tools fail\?$/ })).toBeInTheDocument();
    expect(servers.getByRole('link', { name: /^Not used ?: calendar/ })).toHaveAttribute(
      'href',
      toDoPath('tools', SERVERS_OFF)
    );
    await user.click(servers.getByRole('link', { name: 'calendar' }));
    expect(await screen.findByRole('region', { name: 'The server calendar' })).toBeInTheDocument();
    // It stands where the commands were.
    expect(screen.queryByRole('region', { name: /^Which commands fail/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: 'Back to commands and tools' }));
    expect(await screen.findByRole('region', { name: /^Which commands fail/ })).toBeInTheDocument();
    await user.click(screen.getByRole('link', { name: /could be switched off/ }));
    expect(router.state.location.pathname).toBe(PATHS.suggestions);
    expect(await screen.findByRole('checkbox', { name: 'calendar' })).toBeInTheDocument();
  });

  it('asks for the chosen time in the overview of the tools, and not in the lists', async () => {
    keepView({ advanced: false, period: '7d' });
    const api = createSampleApi();
    const tools = vi.spyOn(api, 'listTools');
    const { user } = open(PATHS.tools, api);
    await screen.findByRole('region', { name: /^Which commands fail/ });
    expect(tools.mock.lastCall![0].from).toBeDefined();
    await user.click(screen.getByRole('link', { name: 'All tools' }));
    expect(await screen.findByRole('table', { name: 'MCP servers' })).toBeInTheDocument();
    expect(screen.queryByRole('group', { name: 'Period' })).not.toBeInTheDocument();
    expect(screen.getByText('All time')).toBeInTheDocument();
  });

  it('shows the commands that fail most and the built-in tools', async () => {
    const api = createSampleApi();
    const listTools = api.listTools.bind(api);
    const fail = vi.spyOn(api, 'listTools').mockRejectedValueOnce(new Error('Broken'));
    const { router, user } = open(toolsPath('all'), api);
    // One part that fails does not hide the others.
    expect(await screen.findByRole('table', { name: 'MCP servers' })).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^Built-in tools/ }));
    await user.click(await screen.findByRole('button', { name: /again/i }));
    expect(fail).toHaveBeenCalledTimes(2);
    const { built_in, commands } = await listTools({});
    const tools = await screen.findByRole('table', { name: 'Built-in tools' });
    expect(within(tools).getAllByRole('rowheader')[0]).toHaveTextContent(built_in[0].name);
    await user.click(screen.getByRole('button', { name: /^Commands/ }));
    const list = within(screen.getByRole('table', { name: 'Commands that failed' }));
    const [first] = list.getAllByRole('link');
    expect(first).toHaveTextContent(commands[0].name);
    await user.click(first);
    expect(router.state.location.pathname).toContain(PATHS.sessions);
    expect(router.state.location.search).toContain('step=');
  });

  it('says what is so for the whole list, and which skill nobody knows about', async () => {
    const api = createSampleApi();
    const list = await api.listSkills({});
    // Agents open the first one often too, but nothing says that it is worth a test.
    const [often, skill] = list.skills;
    const seen = [{ ...skill.seen[0], sessions: 20, opened_sessions: 11, by_agent: 6, by_user: 5 }];
    api.listSkills = async () => ({
      ...list,
      reading: true,
      notes: [
        { kind: 'only_name', agent: 'claude_code', says: 'Only the name of 3 skills.', do: 'Go.' },
      ],
      skills: [
        { ...often, group: 'fine' },
        {
          ...skill,
          group: 'worth_a_test',
          facts: [{ kind: 'not_tested', agent: seen[0].agent, says: 'A long sentence.' }],
          seen,
        },
      ],
    });
    const { router, user } = open(toDoPath('skills', SKILL_TESTS), api);
    const toTest = within(
      await screen.findByRole('article', { name: 'Find out if 1 skill helps' })
    );
    expect(toTest.getAllByRole('listitem')).toHaveLength(1);
    expect(toTest.getByText('Used in 11 of 20 sessions')).toBeInTheDocument();
    expect(await toTest.findByRole('link', { name: /^How to test it/ })).toHaveAttribute(
      'href',
      `/agents/skills/${skill.name}`
    );
    await user.click(screen.getByRole('button', { name: /does not see all that your skills say/ }));
    expect(screen.getByText('Only the name of 3 skills.')).toBeInTheDocument();
    expect(screen.getByText(/still reading your sessions/)).toBeInTheDocument();

    // The page of the evals counts the same skill.
    await act(() => router.navigate(PATHS.evals));
    const listSkills = api.listSkills;
    api.listSkills = async () => Promise.reject(new Error('Broken'));
    await user.click(screen.getByRole('button', { name: /Claude Code/ }));
    const again = await screen.findByRole('button', { name: /again/i });
    api.listSkills = listSkills;
    await user.click(again);
    expect(await screen.findByText(/^1 (more )?skill is used often and not tested/)).toBeVisible();
    expect(screen.getByRole('link', { name: 'See it in Suggestions' })).toHaveAttribute(
      'href',
      toDoPath('skills', SKILL_TESTS)
    );
  });

  it('calls it no fault that Codex shows only the names of skills', async () => {
    const api = createSampleApi();
    const list = await api.listSkills({});
    const skills = list.skills.filter(({ group }) => group === 'fine');
    const note = { kind: 'only_name', says: 'Only the names.', do: 'Pick good names.' } as const;
    api.listSkills = async () => ({ ...list, skills, notes: [{ ...note, agent: 'codex' }] });
    await withoutClaims(api);
    api.getCleanUp = async () => ({ items: [], done: [], reading: false });
    const { router, user } = open(toDoPath('skills'), api);
    expect(
      await screen.findByText('Nothing to change in your skills right now')
    ).toBeInTheDocument();
    await act(() => router.navigate(`${PATHS.skills}?show=all`));
    await user.click(await screen.findByRole('button', { name: 'Good to know' }));
    expect(screen.getByText(/^Only the names\./)).toBeInTheDocument();
  });

  it('does not say that all is well when Claude Code cuts the list of skills', async () => {
    const api = createSampleApi();
    const list = await api.listSkills({});
    const skills = list.skills.filter(({ group }) => group === 'fine');
    const note = { kind: 'only_name', says: 'Only the names.', do: 'Make room.' } as const;
    api.listSkills = async () => ({ ...list, skills, notes: [{ ...note, agent: 'claude_code' }] });
    open(toDoPath('skills'), api);
    expect(await screen.findByText(/does not see all that your skills say/)).toBeInTheDocument();
    expect(screen.queryByText(/found no fault/)).not.toBeInTheDocument();
  });

  it('says what the tests of the skills showed, the answer first', async () => {
    setMatchMediaMatches(false);
    const api = createSampleApi({ manySkills: true });
    const { router, user } = open('/agents/skills/commit-message', api);
    const card = (name: string) => screen.findByRole('region', { name: `The skill ${name}` });
    expect(await card('commit-message')).toHaveTextContent(
      'Keep this skill.In the test, the results were better with it.'
    );
    const page = screen.getByRole('main');
    // How the test went is behind a closed line.
    expect(page).not.toHaveTextContent('Likely difference');
    await user.click(screen.getByRole('button', { name: /^The test/ }));
    expect(page).toHaveTextContent('Likely difference+31 to +72 points');
    expect(page).toHaveTextContent('1 run broke');
    // Calls that the lock refused are a detail as long as they change nothing.
    expect(page).not.toHaveTextContent('refused');
    const tasks = screen.getByRole('table', { name: 'Tasks of the test' });
    expect(within(tasks).getAllByRole('row')).toHaveLength(5);
    await user.click(screen.getByRole('button', { name: 'Show 4 more' }));
    expect(within(tasks).getAllByRole('row')).toHaveLength(9);
    expect(page).toHaveTextContent('Opened in 10 of 12 runs when the request needs it');
    expect(page).toHaveTextContent('With a paid API key these runs would cost about $9.40.');
    expect(page).toHaveTextContent('refused 29 calls of the agent. The answer does not');
    // The name of a task means nothing to a person who did not write the test.
    expect(page).not.toHaveTextContent('is now called');
    await user.click(within(tasks).getByRole('button', { name: 'breaking-change' }));
    expect(tasks).toHaveTextContent('Commit the change in src/api.ts.');
    await user.click(within(tasks).getByRole('button', { name: 'breaking-change' }));
    expect(tasks).not.toHaveTextContent('Commit the change in src/api.ts.');
    // The long test is the surer one, and the small one is still there.
    expect(page).toHaveTextContent(/There is also a small test \(.+, 22 runs\): Helps\./);
    await user.click(screen.getByRole('button', { name: 'Show the small test' }));
    expect(page).toHaveTextContent('Of 8 tasks:4 right without it3 more with it');
    expect(page).toHaveTextContent(/There is also a long test/);
    await user.click(screen.getByRole('button', { name: 'Show the long test' }));
    expect(page).toHaveTextContent('Likely difference');
    await user.click(screen.getByRole('button', { name: 'Sonnet 5.6' }));
    await user.click(screen.getByRole('button', { name: 'Show 4 more' }));
    // A small test: tasks instead of a size, how sure it is, and the way to the long test.
    expect(page).toHaveTextContent('test commit-message --model claude-sonnet-5-6 --again');
    expect(page).toHaveTextContent(
      '4 right without it3 more with it1 wrong with it and without it'
    );
    expect(page).not.toHaveTextContent('There is also');
    expect(page).not.toHaveTextContent('Likely difference');
    expect(page).toHaveTextContent('Could this be luck? Hardly');
    expect(page).toHaveTextContent('--model claude-sonnet-5-6 --thorough');

    await act(() => router.navigate('/agents/skills/review-diff'));
    expect(await card('review-diff')).toHaveTextContent('You may not need this skill.');
    expect(await card('review-diff')).toHaveTextContent('in all your projects');
    await user.click(screen.getByRole('button', { name: /^The test/ }));
    expect(page).toHaveTextContent('Before you delete a skill that you like');
    expect(page).toHaveTextContent('test review-diff --model claude-opus-5-6 --thorough');
    expect(screen.getAllByText('not tried').length).toBeGreaterThan(0);

    await act(() => router.navigate('/agents/skills/changelog'));
    expect(await card('changelog')).toHaveTextContent('The skill was changed after its test');
    await act(() => router.navigate('/agents/skills/database-change'));
    expect(await card('database-change')).toHaveTextContent(
      'Switch this skill off.In the test, the results were worse with it.'
    );
    await act(() => router.navigate('/agents/skills/go-tests'));
    expect(await card('go-tests')).toHaveTextContent('13 of at most 29 runs are done');
    expect(await card('go-tests')).toHaveTextContent('continua skills test go-tests');
  });

  it('has the results of all skills on the page of the evals', async () => {
    open(PATHS.evals, createSampleApi({ manySkills: true }));
    expect(
      await screen.findByText(
        '4 skills tested: 1 to remove, 1 you may not need, 1 to test again, 1 to keep'
      )
    ).toBeVisible();
    const rows = within(screen.getByRole('region', { name: 'Results' }))
      .getAllByRole('listitem')
      .map((row) => row.textContent);
    expect(rows[0]).toMatch(/^database-changeRemove itHow to remove it.*42%.*92%/);
    expect(rows[2]).toBe('changelogTest it againThe skill was changed after this test.');
    expect(screen.getByRole('region', { name: 'Not finished' })).toHaveTextContent(
      'go-tests13 runs done, 29 at most.Go on with the test'
    );
  });

  it('names a test that nobody started, or that can’t start, on the page of the evals', async () => {
    const api = createSampleApi();
    const test = { command: 'continua skills test', results: [] };
    api.listSkillTests = async () => ({
      tests: [
        { ...test, name: 'notes', skill: 'release-notes', state: 'invalid', why: 'it has no task' },
        { ...test, name: 'sql', skill: 'sql-review', state: 'ready' },
      ],
    });
    open(PATHS.evals, api);
    const waiting = await screen.findByRole('region', { name: 'Not finished' });
    expect(waiting).toHaveTextContent('The test can’t start: it has no task.');
    expect(within(waiting).getByRole('link', { name: /^Start the test/ })).toHaveAttribute(
      'href',
      '/agents/skills/sql-review'
    );
  });

  it('says the same about a test on all pages, also for a skill with a fault', async () => {
    setMatchMediaMatches(false);
    const api = createSampleApi();
    const list = await api.listSkills({});
    const [notes] = list.skills;
    const [helps, , hurts] = sampleSkillTests();
    const is = (kind: 'command_fails' | 'gone' | 'unused' | 'test_helps' | 'test_hurts') => ({
      kind,
      agent: 'claude_code' as const,
      says: `It says ${kind}.`,
    });
    api.listSkills = async () => ({
      ...list,
      skills: [
        {
          ...notes,
          facts: [is('command_fails'), is('gone'), is('test_hurts')],
          tests: ['bad', 'more'],
        },
        {
          ...notes,
          name: 'Has a name',
          group: 'try_without',
          facts: [is('unused'), is('test_helps')],
          tests: ['good'],
        },
      ],
    });
    api.listSkillTests = async () => ({
      tests: [
        { ...hurts, name: 'bad', skill: 'release-notes' },
        {
          ...helps,
          name: 'more',
          skill: 'release-notes',
          state: 'started',
          results: [],
          runs_done: 2,
        },
        // The folder of a skill can have another name.
        { ...helps, name: 'good', skill: 'folder' },
      ],
    });
    const { router, user } = open(toDoPath('skills'), api);
    expect(await screen.findByText('1 skill needs a repair')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /release-notes needs a repair/ }));
    expect(screen.getByRole('article').closest('li')).toHaveTextContent('It has 1 more fault');
    expect(screen.queryByText(/could remove|may not need/)).not.toBeInTheDocument();

    await user.click(screen.getByRole('link', { name: 'release-notes' }));
    const card = await screen.findByRole('region', { name: 'The skill release-notes' });
    expect(card).toHaveTextContent(/needs a repair.*command_fails.*It says gone.*Or do without it/);
    expect(card).toHaveTextContent('A test has started: 2 of');

    await act(() => router.navigate(PATHS.evals));
    expect(await screen.findByText('2 skills tested: 1 to remove, 1 to keep')).toBeVisible();
    expect(screen.getByRole('link', { name: 'Has a name' })).toHaveAttribute(
      'href',
      '/agents/skills/Has%20a%20name'
    );
    expect(screen.queryByText(/used often and not tested/)).not.toBeInTheDocument();
  });

  it('offers to try again when the tests of the skills do not come', async () => {
    setMatchMediaMatches(false);
    const api = createSampleApi();
    const listSkillTests = api.listSkillTests.bind(api);
    api.listSkillTests = () => Promise.reject(new Error('Busy.'));
    const { router, user } = open('/agents/skills/release-notes', api);
    expect(await screen.findByText('Could not load what is known about this skill.')).toBeVisible();
    await act(() => router.navigate(PATHS.evals));
    expect(await screen.findByText('Could not load the tests of your skills.')).toBeVisible();
    api.listSkillTests = listSkillTests;
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByText(/^No skill is tested yet/)).toBeVisible();
  });

  it('says how to get a test for a skill, also when its test has a fault', async () => {
    const api = createSampleApi();
    const list = await api.listSkills({});
    const [{ seen }] = list.skills;
    const named = (name: string, can_test: boolean) => ({
      ...list.skills.find((skill) => skill.name === name)!,
      group: 'worth_a_test' as const,
      facts: [{ kind: 'not_tested' as const, agent: seen[0].agent, says: 'Often.' }],
      can_test,
    });
    const skills = [named('release-notes', true), named('design-kit:icons', false)];
    api.listSkills = async () => ({ ...list, skills });
    setMatchMediaMatches(false);
    const { router } = open('/agents/skills/release-notes', api);
    const card = () => screen.findByRole('region', { name: /^The skill / });
    expect(await card()).toHaveTextContent('Write a Continua test for my skill release-notes.');
    await act(() => router.navigate('/agents/skills/design-kit%3Aicons'));
    expect(await card()).toHaveTextContent('Continua can’t test it yet');

    api.listSkills = async () => ({ ...list, skills: [{ ...skills[0], tests: ['notes'] }] });
    api.listSkillTests = async () => ({
      tests: [
        {
          name: 'notes',
          state: 'invalid',
          why: 'the project is gone',
          command: 'continua skills check notes',
          skill: 'release-notes',
          results: [],
        },
      ],
    });
    cleanup();
    open('/agents/skills/release-notes', api);
    expect(await card()).toHaveTextContent('The test notes can’t start: the project is gone');
    expect(await card()).toHaveTextContent('continua skills check notes');

    // Its skill is switched off, so there is no advice for it.
    const tests = sampleSkillTests()
      .slice(0, 1)
      .map((test) => ({ ...test, skill: 'release-notes' }));
    api.listSkillTests = async () => ({ tests });
    api.listSkills = async () => ({
      ...list,
      skills: [],
      other_tests: tests.map(({ name }) => name),
    });
    cleanup();
    open('/agents/skills/release-notes', api);
    expect(await card()).toHaveTextContent('Keep this skill.');
  });

  it('says on which models a skill was opened, also when nobody opened it lately', async () => {
    setMatchMediaMatches(false);
    keepView({ period: '7d' });
    const api = createSampleApi();
    const list = await api.listSkills({});
    const skill = list.skills.find(({ name }) => name === 'pdf-forms')!;
    const models = [{ model: 'claude-opus-5-6', sessions: 9, opened_sessions: 4 }];
    api.listSkills = async () => ({
      ...list,
      skills: [{ ...skill, seen: [{ ...skill.seen[0], models }] }],
    });
    const { user } = open('/agents/skills/pdf-forms', api);
    await user.click(await screen.findByRole('button', { name: /^How it is used/ }));
    expect(screen.getByRole('table', { name: 'Opened on each model' })).toHaveTextContent(
      '4 of 9 sessions'
    );
  });

  it('says what is wrong with a skill that no session had, also on a narrow screen', async () => {
    setMatchMediaMatches(false);
    const api = createSampleApi();
    const list = await api.listSkills({});
    const says = 'It sends the agent to the file `a.md`, and that file is not there.';
    api.listSkills = async () => ({
      ...list,
      skills: [
        {
          ...list.skills[0],
          name: 'brand-new',
          facts: [{ kind: 'gone', agent: 'codex', says }],
          seen: [],
        },
      ],
    });
    const { user } = open(toDoPath('skills'), api);
    const row = await screen.findByRole('button', { name: /brand-new needs a repair/ });
    expect(row).toHaveTextContent('It points to a.md, which is not there.');
    await user.click(row);
    await user.click(screen.getByRole('link', { name: 'brand-new' }));
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent('brand-new');
    expect(screen.getByRole('region', { name: 'The skill brand-new' })).toHaveTextContent(
      'the file a.md, and that file is not there'
    );
  });

  it('asks if a skill would have helped with a request, and only then', async () => {
    setMatchMediaMatches(false);
    const api = createSampleApi();
    api.listMissed = async (name) => ({
      looked: 9,
      requests:
        name === 'pdf-forms'
          ? [
              {
                session_id: 'one',
                at: '2026-12-01T10:00:00Z',
                prompt: 'Fill the form',
                words: ['form'],
              },
            ]
          : [],
    });
    const { router, user } = open('/agents/skills/release-notes', api);
    await user.click(await screen.findByRole('button', { name: /^How it is used/ }));
    expect(screen.queryByRole('list', { name: 'Requests that it may fit' })).toBeNull();
    await act(() => router.navigate('/agents/skills/pdf-forms'));
    await screen.findByRole('region', { name: 'The skill pdf-forms' });
    await user.click(screen.getByRole('button', { name: /^How it is used/ }));
    const requests = await screen.findByRole('list', { name: 'Requests that it may fit' });
    expect(within(requests).getByRole('link', { name: 'Fill the form' })).toHaveAttribute(
      'href',
      '/agents/sessions/one'
    );
    expect(requests).toHaveTextContent('same words: form');
  });

  it('shows a skill that only older sessions name, with the numbers of all time', async () => {
    setMatchMediaMatches(false);
    keepView({ period: '7d' });
    const api = createSampleApi();
    const { listExtensions } = api;
    api.listExtensions = async (query) =>
      query.from ? { extensions: [], session_count: 0 } : listExtensions.call(api, query);
    const { user } = open('/agents/skills/release-notes', api);
    await user.click(await screen.findByRole('button', { name: /^How it is used/ }));
    expect(screen.getByRole('region', { name: 'Use over time' })).toBeInTheDocument();
    expect(await screen.findByRole('region', { name: 'Last sessions with it' })).toBeVisible();
  });

  it('says so when no session names the skill of a link', async () => {
    setMatchMediaMatches(false);
    open('/agents/skills/no-such-skill');
    expect(
      await screen.findByText(/^No session that you are looking at has this skill/)
    ).toBeInTheDocument();
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('no-such-skill');
  });

  it('says who added each server, and has the rest behind its name', async () => {
    keepView({ advanced: false });
    const { user } = open(toolsPath('all'));
    const table = within(await screen.findByRole('table', { name: 'MCP servers' }));
    const row = (name: string) => table.getByRole('link', { name }).closest('tr');
    expect(row('calendar')).toHaveTextContent('Yours');
    expect(row('browser')).toHaveTextContent('Provider');
    await user.click(table.getByRole('link', { name: 'tracker' }));
    const server = await screen.findByRole('region', { name: 'The server tracker' });
    expect(server).toHaveTextContent(/Used in \d+ of \d+ sessions/);
    expect(server).toHaveTextContent('It is in the setup of a project.');
  });

  it('names the agent that never used a server beside the sessions of the others', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const { items } = await api.getCleanUp({});
    const calendar = items.find(({ name }) => name === 'calendar')!;
    const idle = { ...calendar, id: 'idle', name: 'tracker', agent: 'codex' as const };
    api.getCleanUp = async () => ({ items: [idle], done: [], reading: false });
    open(toolsPath('all'), api);
    const state = await screen.findByRole('link', { name: /^Not used by Codex ?: tracker/ });
    expect(state.closest('tr')).toHaveTextContent(/tracker.*Claude Code.*\d+ of \d+/);
  });

  it('shows the last sessions with a server also when all are from before the chosen period', async () => {
    keepView({ advanced: false, period: '7d' });
    const api = createSampleApi();
    const { listSessions } = api;
    api.listSessions = async (query, signal) => {
      const page = await listSessions.call(api, query, signal);
      return query.from ? { ...page, sessions: [], total: 0 } : page;
    };
    open(`${PATHS.tools}?server=tracker`, api);
    const last = await screen.findByRole('region', { name: 'Last sessions with it' });
    expect((await within(last).findAllByRole('listitem')).length).toBeGreaterThan(0);
    expect(within(last).queryByRole('link', { name: /^All / })).not.toBeInTheDocument();
  });

  it('has servers without a name, and those of temporary folders, last and by themselves', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const { listExtensions } = api;
    const id = '3f0c2a91-5b7d-4e18-9a46-d2c8e1b07f35';
    api.listExtensions = async (query) => {
      const list = await listExtensions.call(api, query);
      const row = list.extensions.find(({ name }) => name === 'browser')!;
      const more = [
        { ...row, name: id, origin: 'provider' as const },
        { ...row, name: 'fake', origin: undefined, only_temporary: true },
        { ...row, name: 't3-code', origin: 'other_app' as const },
      ];
      return { ...list, extensions: [...list.extensions, ...more] };
    };
    const { user } = open(toolsPath('all'), api);
    const table = within(await screen.findByRole('table', { name: 'MCP servers' }));
    const names = () => table.getAllByRole('rowheader').map((cell) => cell.textContent);
    expect(names().slice(-2)).toEqual(['claude.ai connector 3f0c2a91…', 'fake']);
    expect(table.getByRole('link', { name: 't3-code' }).closest('tr')).toHaveTextContent(
      'Another app'
    );
    await user.click(screen.getByRole('button', { name: /^Without a name/ }));
    expect(names()).toEqual(['claude.ai connector 3f0c2a91…']);
    await user.click(screen.getByRole('button', { name: /^Temporary folders/ }));
    expect(names()).toEqual(['fake']);
  });

  it('calls no server unused before all sessions are read', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const { getCleanUp } = api;
    const { client, router } = open(toDoPath('tools'), api);
    expect(
      await screen.findByRole('button', { name: /^You could switch off 3 MCP servers/ })
    ).toBeInTheDocument();
    api.getCleanUp = async (query) => ({
      ...(await getCleanUp.call(api, query)),
      items: [],
      reading: true,
    });
    await act(() => client.invalidateQueries());
    expect(await screen.findByText('Nothing found so far')).toBeInTheDocument();
    expect(screen.queryByText(/^You could switch off/)).not.toBeInTheDocument();
    await act(() => router.navigate(PATHS.tools));
    expect(await screen.findByText(/can’t say yet which ones/)).toBeInTheDocument();
  });

  it('names no server that is switched off already, and counts a plugin with its server', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const { items } = await api.getCleanUp({});
    const calendar = items.find(({ name }) => name === 'calendar')!;
    const others = items.filter(({ kind }) => kind === 'mcp_server' || kind === 'plugin');
    const { listExtensions } = api;
    api.listExtensions = async (query) => {
      const list = await listExtensions.call(api, query);
      const row = list.extensions.find(({ name }) => name === 'calendar')!;
      const plugin = { ...row, name: 'plugin_my_kit_boards', origin: 'plugin' as const };
      return { ...list, extensions: [...list.extensions, plugin] };
    };
    await api.changeSetup({ action: 'switch_off', ids: [calendar.id] });
    await api.changeSetup({ action: 'keep', ids: others.map(({ id }) => id) });
    const { getCleanUp } = api;
    const { client, router } = open(toDoPath('tools'), api);
    expect(
      await screen.findByText('Nothing to change in your tools right now')
    ).toBeInTheDocument();
    api.getCleanUp = async (query) => ({
      ...(await getCleanUp.call(api, query)),
      items: [{ ...calendar, id: 'setup-kit', kind: 'plugin', name: 'my.kit@shop' }],
    });
    await act(() => client.invalidateQueries());
    const row = await screen.findByRole('button', { name: /^You could switch off 1 plugin/ });
    expect(row).toHaveTextContent('my.kit@shop');
    await act(() => router.navigate(toolsPath('all')));
    expect(
      await screen.findByRole('link', { name: /^Not used by Claude Code ?: my kit boards/ })
    ).toHaveAttribute('href', toDoPath('tools', SERVERS_OFF));
  });

  it('shows the servers and what to switch off at once, so that no list is pushed down', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const cleanUp = await api.getCleanUp({});
    // The list of the skills looks at the setup too.
    const answers: Array<() => void> = [];
    const looking = vi
      .spyOn(api, 'getCleanUp')
      .mockImplementation(() => new Promise((resolve) => answers.push(() => resolve(cleanUp))));
    const { client } = open(PATHS.tools, api);
    await waitFor(() => {
      expect(looking).toHaveBeenCalled();
      expect(
        client.isFetching({ predicate: ({ queryKey }) => queryKey.includes('extensions') })
      ).toBe(0);
    });
    expect(screen.queryByRole('region', { name: /^Which servers work/ })).toBeNull();
    act(() => answers.forEach((answer) => answer()));
    expect(await screen.findByRole('region', { name: /^Which servers work/ })).toBeInTheDocument();
    expect(screen.getByRole('link', { name: /^Not used ?: calendar/ })).toBeInTheDocument();
  });

  it('keeps the servers in view while a part that failed is tried again', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    const looking = vi.spyOn(api, 'getCleanUp').mockRejectedValue(new Error('Broken'));
    const { user } = open(toolsPath('all'), api);
    const retry = await screen.findByRole('button', { name: 'Try again' });
    const before = looking.mock.calls.length;
    looking.mockImplementation(() => new Promise(() => {}));
    await user.click(retry);
    await waitFor(() => expect(looking.mock.calls.length).toBeGreaterThan(before));
    expect(screen.getByRole('table', { name: 'MCP servers' })).toBeInTheDocument();
  });

  it('says of no server that it has no fault when that is not known', async () => {
    keepView({ advanced: false });
    const api = createSampleApi();
    api.listClaims = async () => Promise.reject(new Error('Broken'));
    api.getCleanUp = async () => Promise.reject(new Error('Broken'));
    open(serverPath('gone', 'all'), api);
    expect(await screen.findByText('Could not look for servers that fail.')).toBeInTheDocument();
    expect(screen.getByText('Could not look for servers that are never used.')).toBeInTheDocument();
    expect(screen.queryByText(/no fault/i)).not.toBeInTheDocument();
    expect(screen.getByText(/^gone is in no session/)).toBeInTheDocument();
  });

  it('shows one server on a page of its own without room beside the list', async () => {
    setMatchMediaMatches(false);
    const { user } = open(toolsPath('all'));
    const own = within(await screen.findByRole('table', { name: 'MCP servers' }));
    await user.click(own.getByRole('link', { name: 'tracker' }));
    expect(await screen.findByRole('heading', { level: 1, name: 'tracker' })).toHaveFocus();
    await user.click(screen.getByRole('link', { name: 'All servers' }));
    const again = within(await screen.findByRole('table', { name: 'MCP servers' }));
    expect(again.getByRole('link', { name: 'tracker' })).toHaveFocus();
  });

  it('is back at a server without a name, in the same part of the table', async () => {
    keepView({ advanced: false });
    setMatchMediaMatches(false);
    const api = createSampleApi();
    const { listExtensions } = api;
    api.listExtensions = async (query) => {
      const list = await listExtensions.call(api, query);
      const row = list.extensions.find(({ name }) => name === 'browser')!;
      const name = '3f0c2a91-5b7d-4e18-9a46-d2c8e1b07f35';
      return { ...list, extensions: [...list.extensions, { ...row, name }] };
    };
    const { user } = open(toolsPath('all'), api);
    await user.click(await screen.findByRole('button', { name: /^Without a name/ }));
    await user.click(screen.getByRole('link', { name: /3f0c2a91/ }));
    await user.click(await screen.findByRole('link', { name: 'All servers' }));
    expect(await screen.findByRole('link', { name: /3f0c2a91/ })).toHaveFocus();
    expect(screen.getAllByRole('rowheader')).toHaveLength(1);
  });

  it('marks a server that fails often, and links to the proof', async () => {
    const api = createSampleApi();
    const [claim] = (await api.listClaims({})).claims;
    api.listClaims = async () => ({
      claims: [
        {
          ...claim,
          kind: 'failing_extension' as const,
          still_true: 'yes' as const,
          says: '4 of 9 calls failed.',
          change: undefined,
          finding_id: undefined,
          switch_off: { change: 'Continua switches it off in a file.', all_projects: false },
          extension: { kind: 'mcp_server' as const, name: 'tracker' },
          proof: [{ session_id: 'one', at: '2026-12-01T10:00:00Z' }],
        },
      ].flatMap((one) => [
        one,
        {
          ...one,
          id: 'other',
          agent: 'codex' as const,
          switch_off: { change: 'And in another one.', all_projects: true },
        },
      ]),
      total: 1,
      outdated: false,
    });
    const change = vi
      .spyOn(api, 'changeSetup')
      .mockResolvedValue({ results: [{ id: claim.id, done: true, change: 'change-1' }] });
    const { router, user } = open(serverPath('tracker', 'all'), api);
    const server = await screen.findByRole('region', { name: 'The server tracker' });
    expect((await within(server).findAllByText(/4 of 9 calls failed/))[0]).toBeInTheDocument();
    expect(server).toHaveTextContent(`In ${claim.repository!.name}, with Claude Code: 4 of 9`);
    expect(within(server).getAllByRole('link', { name: 'Show the proof' })[0]).toHaveAttribute(
      'href',
      sessionPath('one')
    );
    expect(screen.getByRole('link', { name: /^Fails in .+: tracker/ })).toHaveAttribute(
      'href',
      toDoPath('tools', FAILING_SERVERS)
    );
    expect(server).toHaveTextContent('Continua switches it off in a file. And in another one.');
    await user.click(within(server).getByRole('button', { name: 'Switch it off' }));
    expect(change).toHaveBeenLastCalledWith({
      action: 'switch_off_servers',
      ids: [claim.id, 'other'],
    });
    expect(
      await screen.findByText(/^tracker is switched off\. New sessions start without it\./)
    ).toBeVisible();

    await act(() => router.navigate(toDoPath('tools', FAILING_SERVERS)));
    const todo = await screen.findByRole('article', { name: 'The MCP server tracker fails often' });
    expect(within(todo).getByRole('link', { name: 'tracker' })).toBeInTheDocument();
    expect(within(todo).getByRole('button', { name: /^Copy repair prompt/ })).toBeVisible();
    expect(within(todo).getByRole('button', { name: /^Switch it off ?: tracker/ })).toBeVisible();
    expect(todo).toHaveTextContent('Continua switches it off in a file. And in another one.');
  });

  it('says for which projects it switches a server off', async () => {
    const { user } = open(toDoPath('tools', SERVERS_OFF));
    const box = await screen.findByRole('checkbox', { name: 'calendar' });
    const row = box.closest('li')!;
    expect(row).toHaveTextContent('Your whole setup · Claude Code');
    await user.click(within(row).getByText('Details'));
    expect(row).toHaveTextContent('Continua switches it off in ~/.claude/settings.json.');
    // Beside the button too, where nobody has to open something, and only for what is ticked.
    const file = 'Continua writes into this file: ~/.claude/settings.json';
    const says = screen.getByText(/^Nothing is deleted/).closest('div')!;
    expect(says).toHaveTextContent(file);
    for (const ticked of screen.getAllByRole('checkbox', { checked: true })) {
      await user.click(ticked);
    }
    expect(says).not.toHaveTextContent('Continua writes');
  });

  it('switches off a server that nobody used, and brings it back', async () => {
    const { user } = open(`${PATHS.tools}?server=calendar`);
    const server = await screen.findByRole('region', { name: 'The server calendar' });
    await user.click(await within(server).findByRole('button', { name: 'Switch it off' }));
    expect(
      await screen.findByText(
        /^calendar is switched off\. .+ Continua changed ~\/\.claude\/settings\.json\.$/
      )
    ).toBeVisible();
    await waitFor(() =>
      expect(within(server).queryByRole('button', { name: 'Switch it off' })).toBeNull()
    );
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(await within(server).findByRole('button', { name: 'Switch it off' })).toBeVisible();
  });

  it('has the command for each agent, and says that Continua does not ask again', async () => {
    const { user } = open(PATHS.connect);
    expect(await screen.findByText(/^claude mcp add --scope user/)).toHaveTextContent(
      /-- continua mcp serve --tools coding/
    );
    expect(screen.getAllByText('/mcp__continua__check_up')).not.toHaveLength(0);
    expect(await screen.findByText(/so it does not ask again/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Codex' }));
    expect(screen.getByText(/^codex mcp add continua -- continua mcp serve/)).toBeInTheDocument();
    expect(screen.queryByText(/mcp__continua__/)).not.toBeInTheDocument();
    // No number on this page depends on the filters.
    expect(screen.queryByRole('group', { name: 'Agent' })).not.toBeInTheDocument();
    expect(screen.queryByRole('group', { name: 'Period' })).not.toBeInTheDocument();
  });

  it('copies the command, and each question by itself', async () => {
    const { user } = open(PATHS.connect);
    await user.click(await screen.findByRole('button', { name: 'Copy the command' }));
    expect(await navigator.clipboard.readText()).toMatch(/^claude mcp add .* --tools coding/);
    await user.click(
      screen.getByRole('button', { name: 'Copy “How did we solve this error before?”' })
    );
    expect(await navigator.clipboard.readText()).toBe('How did we solve this error before?');
  });

  it('says which agents Continua reads already', async () => {
    const api = createSampleApi();
    await api.giveConsent({ agents: ['claude_code'] });
    const { user } = open(PATHS.connect, api);
    expect(await screen.findByText(/the sessions of Claude Code already/)).toBeInTheDocument();
    expect(screen.queryByText(/does not read those of/)).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Codex' }));
    expect(screen.getByText(/It does not read those of Codex/)).toBeInTheDocument();
  });

  it('says that Continua asks first, when it may read only some projects', async () => {
    open(PATHS.connect, createSampleApi({ onlyProjects: ['harbor-api'] }));
    expect(await screen.findByRole('heading', { name: 'Say yes or no' })).toBeInTheDocument();
    expect(screen.getByText(/Without your yes it reads nothing/)).toBeInTheDocument();
  });

  it('says what no page has', async () => {
    open('/agents/findings');
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeInTheDocument();
  });

  it('warns about an agent version that was not checked', async () => {
    open('/agents/settings');
    const agents = await screen.findByRole('region', { name: 'Agents' });
    const name = await within(agents).findByRole('heading', { name: /Gemini CLI/ });
    const gemini = name.parentElement!.parentElement!.parentElement!;
    expect(gemini).toHaveTextContent('0.31.0 not checked yet');
    expect(gemini).toHaveTextContent('plan_update ×41');
    // Only the agent with a warning starts open.
    expect(within(agents).getByText(/marked “numbers not checked”/)).toBeVisible();
    expect(within(agents).getByText(/1 broken line left out/)).not.toBeVisible();
  });

  it('says so when the projects do not come, and shows the other settings', async () => {
    const api = createSampleApi();
    vi.spyOn(api, 'listProjects').mockRejectedValue(new Error('locked'));
    open('/agents/settings', api);
    const projects = await screen.findByRole('region', { name: 'Projects' });
    expect(await within(projects).findByRole('alert')).toHaveTextContent('locked');
    expect(screen.getByRole('button', { name: 'Delete all sessions' })).toBeInTheDocument();
  });

  it('deletes the text only after a second question, and then shows none', async () => {
    const api = createSampleApi();
    const { router, user } = open('/agents/settings', api);
    await user.click(
      await screen.findByRole('button', { name: 'Delete the text and store no more' })
    );
    await user.click(screen.getByRole('button', { name: 'Delete the text' }));
    expect(await screen.findByRole('button', { name: 'Store text again' })).toBeInTheDocument();
    await router.navigate(PATHS.sessions);
    expect(await screen.findAllByRole('link', { name: 'Untitled session' })).toHaveLength(44);
    expect(document.body).not.toHaveTextContent(/quill|tidepool/);
  });

  it('says why an old session has no title', async () => {
    const api = createSampleApi();
    const real = api.listSessions.bind(api);
    vi.spyOn(api, 'listSessions').mockImplementation(async (...args) => {
      const list = await real(...args);
      const [first, second, ...rest] = list.sessions;
      const old = new Date(Date.now() - 91 * 86_400_000).toISOString();
      return {
        ...list,
        sessions: [
          { ...first, title: undefined, last_activity_at: old },
          { ...second, title: undefined, last_activity_at: new Date().toISOString() },
          ...rest,
        ],
      };
    });
    open(PATHS.sessions, api);
    const old = await screen.findAllByRole('link', { name: /Text deleted after 90 days/ });
    expect(old.length).toBeGreaterThan(0);
    expect(screen.getAllByRole('link', { name: /Untitled session/ }).length).toBeGreaterThan(0);
  });

  it('asks before it deletes older text, and not before it keeps text for longer', async () => {
    const api = createSampleApi();
    const update = vi.spyOn(api, 'updateSettings');
    const { user } = open('/agents/settings', api);
    const choices = within(await screen.findByRole('group', { name: 'Keep text for' }));
    await user.click(choices.getByRole('button', { name: '30 days' }));
    expect(update).not.toHaveBeenCalled();
    await user.click(screen.getByRole('button', { name: 'Delete the older text' }));
    expect(update).toHaveBeenLastCalledWith({ keep_text_days: 30 });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await user.click(choices.getByRole('button', { name: 'For ever' }));
    expect(update).toHaveBeenLastCalledWith({ keep_text_days: 0 });
  });

  it('keeps reading the other agents when one more is added', async () => {
    const api = createSampleApi({ firstVisit: true, importTickMs: 0 });
    await api.giveConsent({ agents: ['claude_code', 'codex'] });
    const consent = vi.spyOn(api, 'giveConsent');
    const { user } = open('/agents/settings', api);
    await user.click(await screen.findByRole('button', { name: 'Read all sessions' }));
    expect(consent).toHaveBeenCalledWith({ agents: ['claude_code', 'codex', 'gemini_cli'] });
  });

  it('takes back the permission to read one project', async () => {
    const api = createSampleApi({ onlyProjects: ['quill-parser', 'harbor-api'] });
    const { user } = open('/agents/settings', api);
    await user.click(
      await screen.findByRole('button', { name: 'Take back the permission for quill-parser' })
    );
    await waitFor(() =>
      expect(screen.queryByText('Only the project quill-parser')).not.toBeInTheDocument()
    );
    expect(screen.getByText('Only the project harbor-api')).toBeInTheDocument();
    expect((await api.getStatus()).projects?.map(({ name }) => name)).toEqual(['harbor-api']);
    await user.click(
      screen.getByRole('button', { name: 'Take back the permission for harbor-api' })
    );
    await waitFor(() => expect(screen.queryByText(/^Only the project/)).not.toBeInTheDocument());
    expect(screen.getAllByText(/not read\.$/)).toHaveLength(3);
  });

  it('deletes everything and is back at the first visit', async () => {
    const { user } = open('/agents/settings');
    await user.click(await screen.findByRole('button', { name: 'Delete all sessions' }));
    await user.click(
      within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete all sessions' })
    );
    expect(await screen.findByRole('button', { name: 'Read my sessions' })).toBeInTheDocument();
  });
});

describe('the buttons that do it here', () => {
  it('has a prompt without an agent, and repairs here after the person gave a key', async () => {
    const api = createSampleApi({ helper: 'signed_out', repairMs: 0 });
    const { user } = open(toDoPath('skills'), api);
    const repairs = await screen.findByRole('article', { name: /release-notes needs a repair/ });
    expect(within(repairs).getAllByRole('button', { name: /^Copy repair prompt/ })).not.toEqual([]);
    expect(within(repairs).queryByRole('button', { name: /^Repair / })).not.toBeInTheDocument();
    await user.click(await within(repairs).findByRole('button', { name: 'Do it here instead' }));
    const dialog = screen.getByRole('dialog', { name: 'Let Claude Code do it here' });
    expect(dialog).toHaveTextContent('Each run then costs money.');
    await user.click(within(dialog).getByRole('button', { name: 'I signed in' }));
    expect(await within(dialog).findByText('Not signed in yet.')).toBeVisible();
    await user.type(within(dialog).getByLabelText('API key of Anthropic'), 'sk-ant-1234');
    await user.click(within(dialog).getByRole('button', { name: 'Save the key' }));
    await waitFor(() =>
      expect(repairs).toHaveTextContent(
        'It runs Sonnet and costs money with your API key. Continua stops it at $5'
      )
    );
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    expect(within(repairs).getAllByRole('button', { name: /^Repair / })).not.toEqual([]);
  });

  it('shows the changes of a repair, saves what the person chose, and undoes it', async () => {
    const api = createSampleApi({
      helper: 'ready',
      repairMs: 0,
      manySkills: true,
      fullSetup: true,
    });
    const changeRepair = vi.spyOn(api, 'changeRepair');
    const { client, user } = open(toDoPath('skills'), api);
    const repairs = await screen.findByRole('article', { name: /have no description/ });
    await waitFor(() =>
      expect(repairs).toHaveTextContent('It runs Sonnet and uses a part of your plan’s limit.')
    );
    const [several] = within(repairs).getAllByRole('button', { name: /^Repair (both|all)/ });
    const startRepair = vi.spyOn(api, 'startRepair');
    await user.click(several);
    // The person sees the files first.
    expect(
      await within(repairs).findByText(/will work on a copy of these \d+ files/)
    ).toBeVisible();
    expect(repairs).toHaveTextContent(
      'Git does not have the present text of these files. Only Undo'
    );
    await user.click(within(repairs).getByRole('button', { name: 'Cancel' }));
    expect(within(repairs).queryByText(/will work on a copy/)).not.toBeInTheDocument();
    expect(startRepair).not.toHaveBeenCalled();
    await user.click(several);
    await user.click(await within(repairs).findByRole('button', { name: 'Start' }));
    const save = await screen.findByRole(
      'button',
      { name: /^Save \d+ repairs$/ },
      { timeout: 4000 }
    );
    expect(repairs).toHaveTextContent('Nothing is changed before you save it.');
    const [leave] = within(repairs).getAllByRole('checkbox');
    await user.click(leave);
    await user.click(save);
    await waitFor(() => expect(changeRepair).toHaveBeenCalled());
    const [id, { action, skills }] = changeRepair.mock.calls[0];
    expect(action).toBe('save');
    expect(skills!.length).toBeLessThan((await api.getRepair(id)).skills.length);
    const notice = (
      await screen.findByText(/^Saved\. New sessions use it\. Continua changed \d+ files\.$/)
    ).parentElement!;
    await user.click(within(notice).getByRole('button', { name: 'Undo' }));
    expect(await screen.findByText('Undone. It is as it was before.')).toBeVisible();
    expect(changeRepair).toHaveBeenLastCalledWith(id, { action: 'undo' });

    // Later, the way back is under "Done".
    await api.changeRepair(id, { action: 'save', skills });
    await act(() => client.invalidateQueries());
    await user.click(screen.getByRole('link', { name: 'Done' }));
    await user.click(await screen.findByRole('button', { name: /^Repaired here/ }));
    expect(await screen.findByText(/Undo changes/)).toHaveTextContent(
      /Undo changes ~\/.+\/SKILL\.md/
    );
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: /^Repaired here/ })).not.toBeInTheDocument()
    );
  });

  it('says that it still looks if Git has the text of a skill', async () => {
    const api = createSampleApi({ helper: 'ready' });
    const { listRepairFiles } = api;
    let answer: () => void = () => {};
    api.listRepairFiles = async (names) => {
      await new Promise<void>((resolve) => (answer = resolve));
      return listRepairFiles.call(api, names);
    };
    open('/agents/skills/release-notes', api);
    const card = await screen.findByRole('region', { name: 'The skill release-notes' });
    expect(await within(card).findByRole('button', { name: 'Repair it' })).toBeVisible();
    expect(card).toHaveTextContent('Looking at the file…');
    act(() => answer());
    await waitFor(() => expect(card).toHaveTextContent('Git does not have the present text'));
    expect(card).not.toHaveTextContent('Looking at the file…');
  });

  it('says when it can’t tell if Git has the text of a skill', async () => {
    const api = createSampleApi({ helper: 'ready' });
    api.listRepairFiles = () => Promise.reject(new Error('no answer'));
    open('/agents/skills/release-notes', api);
    const card = await screen.findByRole('region', { name: 'The skill release-notes' });
    await waitFor(() =>
      expect(card).toHaveTextContent('Continua could not find out if Git has the present text')
    );
    expect(within(card).getByRole('button', { name: 'Repair it' })).toBeVisible();
  });

  it('says why an agent changed nothing, and can stop one', async () => {
    const api = createSampleApi({ helper: 'ready' });
    const { user } = open('/agents/skills/release-notes', api);
    const region = await screen.findByRole('region', { name: 'The skill release-notes' });
    const card = within(region);
    await waitFor(() =>
      expect(region).toHaveTextContent('Git does not have the present text of the file. Only Undo')
    );
    await user.click(await card.findByRole('button', { name: 'Repair it' }));
    await user.click(await card.findByRole('button', { name: 'Stop' }));
    expect(await card.findByRole('button', { name: 'Repair it' })).toBeVisible();
    cleanup();

    const listRepairs = api.listRepairs.bind(api);
    api.listRepairs = async () => ({
      repairs: (await listRepairs()).repairs.map((repair) => ({
        ...repair,
        state: 'failed' as const,
        problem: 'Your plan is at its limit.',
      })),
    });
    open('/agents/skills/release-notes', api);
    const again = within(await screen.findByRole('region', { name: 'The skill release-notes' }));
    expect(await again.findByText('Your plan is at its limit.')).toBeVisible();
    expect(again.getByRole('button', { name: 'Try again' })).toBeVisible();
    expect(again.getByRole('button', { name: 'Copy prompt' })).toBeVisible();
  });

  it('switches off a skill with no agent, and says what went wrong', async () => {
    const api = createSampleApi({ manySkills: true });
    const { user } = open('/agents/skills/review-diff', api);
    const change = vi.spyOn(api, 'changeSetup');
    change.mockResolvedValueOnce({
      results: [{ id: 'x', done: false, problem: 'The file was changed.' }],
    });
    await user.click(await screen.findByRole('button', { name: 'Switch it off' }));
    expect(await screen.findByText('The file was changed.')).toBeVisible();
    change.mockResolvedValueOnce({
      results: [
        { id: 'review-diff', done: true, change: 'skill-review-diff' },
        { id: 'review-diff', done: false, problem: 'It came with a plugin.' },
      ],
    });
    await user.click(screen.getByRole('button', { name: 'Switch it off' }));
    expect(await screen.findByText('Done in part. It came with a plugin.')).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Close' }));
    await user.click(screen.getByRole('button', { name: 'Switch it off' }));
    expect(
      await screen.findByText(
        'review-diff is switched off. Continua changed ~/.claude/settings.json.'
      )
    ).toBeVisible();
    expect(change).toHaveBeenLastCalledWith({ action: 'switch_off_skills', ids: ['review-diff'] });
    await user.click(screen.getByRole('button', { name: 'Undo' }));
    expect(await screen.findByText('Undone. It is as it was before.')).toBeVisible();
  });

  it('adds a sentence to CLAUDE.md, and has it once in what the person decided', async () => {
    const api = createSampleApi();
    const { router, user } = open(PATHS.suggestions, api);
    const adds = () => screen.queryAllByRole('button', { name: /^Add it to / });
    await screen.findAllByRole('button', { name: /^Details|^Show/ }).catch(() => undefined);
    for (const row of screen.queryAllByRole('button', { expanded: false })) {
      if (adds().length > 0) break;
      await user.click(row);
    }
    // Several copies of a project can have the same name, so the path is there before and after.
    const says = screen.getByText(/^Continua (writes into this|makes this new) file:$/);
    const [, path] = says.textContent!.match(/file: (~\/projects\/.+\/(?:CLAUDE|AGENTS)\.md)$/)!;
    await user.click(adds()[0]);
    expect(await screen.findByText(`Added to ${path}.`)).toBeVisible();
    await act(() => router.navigate(PATHS.done));
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    const added = await screen.findByRole('region', { name: 'Added to your instructions' });
    expect(within(added).getAllByRole('listitem')).toHaveLength(1);
    expect(added).toHaveTextContent(`Continua added it to ${path}.`);
    const text = within(added)
      .getByRole('button', { name: /^Undo: / })
      .ariaLabel!.slice(6);
    const others = screen.getByRole('region', { name: 'You made the change' });
    expect(others).not.toHaveTextContent(text);
    await user.click(within(added).getByRole('button', { name: /^Undo: / }));
    await waitFor(() => expect(added).not.toBeInTheDocument());
  });

  /** An API where Continua added one line for an agent. */
  const withLine = async (agent: 'claude_code' | 'codex') => {
    const api = createSampleApi();
    const list = api.listClaims.bind(api);
    api.listClaims = async (query) => {
      const found = await list(query);
      return { ...found, claims: found.claims.map((claim) => ({ ...claim, agent })) };
    };
    const { claims } = await api.listClaims({});
    await api.changeSetup({ action: 'add_advice', ids: [claims.find(({ where }) => where)!.id] });
    return api;
  };
  const answer = {
    headline: 'The line works: the problem was gone, and the earlier tasks still work',
    tone: 'good',
    finished_at: new Date().toISOString(),
  } as const;

  it('offers a test right after a line is added, and says first how many runs it takes', async () => {
    const api = createSampleApi();
    const list = api.listClaims.bind(api);
    api.listClaims = async (query) => {
      const found = await list(query);
      return { ...found, claims: found.claims.map((one) => ({ ...one, agent: 'claude_code' })) };
    };
    const { user } = open(PATHS.suggestions, api);
    await user.click((await screen.findAllByRole('button', { name: /^Add it to / }))[0]);
    await user.click(await screen.findByRole('link', { name: 'Test it' }));
    const added = await screen.findByRole('region', { name: 'Added to your instructions' });
    expect(await within(added).findByText('8 runs, at most 24.')).toBeVisible();
    expect(within(added).getByText('continua changes test change_12')).toBeVisible();
    expect(added).toHaveTextContent('4 earlier tasks are done again in copies');
    expect(within(added).getAllByRole('link', { name: /^Your first request of / })).toHaveLength(2);
    expect(added).toHaveTextContent('Commit 91f2a3bc: Show the tax below the price');
    expect(screen.queryByRole('link', { name: 'Test it' })).not.toBeInTheDocument();
  });

  it('says before the start that the runs will most likely not show a rare problem', async () => {
    const api = await withLine('claude_code');
    const getTest = api.getChangeTest.bind(api);
    const unseen =
      'The problem came up in 3 of 16 earlier sessions. They say if earlier work still succeeds.';
    api.getChangeTest = async (id) => ({ ...(await getTest(id)), shows_problem: false, unseen });
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    await user.click(await screen.findByRole('button', { name: /^Test it/ }));
    expect(await screen.findByText(/came up in 3 of 16 earlier sessions/)).toBeVisible();
    expect(screen.queryByText(/The last start came to no run/)).not.toBeInTheDocument();
    expect(screen.queryByText(/You see if the problem is gone/)).not.toBeInTheDocument();
  });

  it('leads from an added line to its test only when that can show the problem', async () => {
    const api = createSampleApi();
    const getTest = api.getChangeTest.bind(api);
    const looked = vi.fn(async (id: string) => ({ ...(await getTest(id)), shows_problem: false }));
    api.getChangeTest = looked;
    const { user } = open(PATHS.suggestions, api);
    await user.click((await screen.findAllByRole('button', { name: /^Add it to / }))[0]);
    expect(await screen.findByRole('button', { name: 'Undo' })).toBeVisible();
    await waitFor(() => expect(looked).toHaveBeenCalled());
    await act(async () => {
      await looked.mock.results[0].value;
      await new Promise((done) => setTimeout(done, 20));
    });
    expect(screen.queryByRole('link', { name: 'Test it' })).not.toBeInTheDocument();
  });

  it('says why the last start of a test came to no run', async () => {
    const api = await withLine('claude_code');
    const getTest = api.getChangeTest.bind(api);
    const no_start = 'The last start came to no run, because only 2 of 6 tasks were left.';
    api.getChangeTest = async (id) => ({ ...(await getTest(id)), no_start });
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    await user.click(await screen.findByRole('button', { name: /^Test it/ }));
    expect(await screen.findByText(no_start)).toBeVisible();
    expect(screen.getByText('continua changes test change_12')).toBeVisible();
  });

  it('says it for a second test too, and which tasks it would do', async () => {
    const api = await withLine('claude_code');
    const getTest = api.getChangeTest.bind(api);
    const result = { answer, says: [], right_means: '', model: 'm', runs: 8, requests: [] };
    const unseen = 'These few runs will most likely not show it.';
    api.getChangeTest = async (id) => ({
      ...(await getTest(id)),
      shows_problem: false,
      unseen,
      result,
    });
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    await user.click(await screen.findByRole('button', { name: /^Test it/ }));
    expect(
      await screen.findByText(/most likely not show it\. To test it again, start it/)
    ).toBeVisible();
    expect(screen.getByText('Commit 91f2a3bc: Show the tax below the price')).toBeInTheDocument();
  });

  it('shows what the test of a line came to', async () => {
    const api = await withLine('claude_code');
    const cleanUp = api.getCleanUp.bind(api);
    api.getCleanUp = async (query) => {
      const found = await cleanUp(query);
      return { ...found, done: found.done.map((item) => ({ ...item, test: answer })) };
    };
    api.getChangeTest = async () => ({
      why_not: 'You took it back.',
      requests: [],
      shows_problem: false,
      result: {
        answer,
        says: ['A check hid its error in 4 of 4 tasks without the line, and in 0 with it.'],
        right_means: 'Right means: it passed.',
        model: 'claude-opus-5-6',
        runs: 8,
        requests: [
          { session_id: 's1', at: answer.finished_at, without: 'right', with: 'unclear' },
          { commit: '91f2a3bc', at: answer.finished_at, without: 'right', with: 'right' },
        ],
      },
    });
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    expect(await screen.findByText(/The line works: the problem was gone/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: /^Show the test: / }));
    const row = await screen.findByRole('row', { name: /Right Not sure$/ });
    expect(within(row).getByRole('link')).toHaveAttribute('href', '/agents/sessions/s1');
    expect(screen.getByRole('row', { name: 'Commit 91f2a3bc Right Right' })).toBeVisible();
    expect(screen.getByText(/hid its error in 4 of 4/)).toBeVisible();
    expect(screen.getByText(/It can’t be tested again now\. You took it back\./)).toBeVisible();
  });

  it('says why a line can’t be tested, and offers nothing', async () => {
    const api = await withLine('codex');
    const { user } = open(PATHS.done, api);
    await user.click(await screen.findByRole('button', { name: /^What you decided/ }));
    expect(await screen.findByText(/It can’t be tested\. This line is for Codex/)).toBeVisible();
    expect(screen.queryByRole('button', { name: /^Test it/ })).not.toBeInTheDocument();
  });

  it('shows a key that the agent does not use, and what stays after all is deleted', async () => {
    const api = createSampleApi();
    const { claims } = await api.listClaims({});
    await api.changeSetup({ action: 'add_advice', ids: [claims.find(({ where }) => where)!.id] });
    api.listHelpers = async () => ({
      helpers: [{ agent: 'claude_code', state: 'ready', pays: 'plan', key_last4: '9876' }],
    });
    const { user } = open(PATHS.settings, api);
    expect(await screen.findByText(/does not use the API key .* ends with 9876/)).toBeVisible();
    expect(screen.getByRole('button', { name: 'Delete the key' })).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Delete all sessions' }));
    const dialog = screen.getByRole('dialog');
    await waitFor(() =>
      expect(dialog).toHaveTextContent('What Continua repaired or added in your files stays')
    );
    expect(dialog).not.toHaveTextContent('You switched off');
  });

  it('has only the text to copy where Continua can’t write it', async () => {
    const api = createSampleApi();
    const list = api.listClaims.bind(api);
    api.listClaims = async (query) => {
      const claims = await list(query);
      return { ...claims, claims: claims.claims.map((claim) => ({ ...claim, can_add: false })) };
    };
    const findings = api.listFindings.bind(api);
    api.listFindings = async (query) => {
      const found = await findings(query);
      return {
        ...found,
        findings: found.findings.map(({ change, ...finding }) => ({
          ...finding,
          ...(change ? { change: { ...change, can_add: false } } : {}),
        })),
      };
    };
    open(PATHS.suggestions, api);
    expect((await screen.findAllByRole('button', { name: 'Copy the change' }))[0]).toBeVisible();
    expect(screen.queryByRole('button', { name: /^Add it to/ })).not.toBeInTheDocument();
  });

  it('says what a run costs', () => {
    const helper = { agent: 'claude_code', state: 'ready', model: 'Sonnet', max_usd: 5 } as const;
    expect(priceOf({ ...helper, pays: 'other', address: '127.0.0.1:8317' })).toBe(
      'It runs Sonnet through 127.0.0.1:8317, the address that your Claude Code is set to. What that costs depends on it. Continua stops it at $5, counted at API prices.'
    );
    expect(priceOf({ ...helper, pays: 'other' })).toContain('can’t see what your sign-in pays');
  });

  it('has the agent in the settings, and deletes the key', async () => {
    const api = createSampleApi({ helper: 'signed_out' });
    await api.setHelperKey('claude_code', 'sk-ant-9876');
    const { user } = open(PATHS.settings, api);
    expect(await screen.findByText(/which ends with 9876/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Delete the key' }));
    expect(await screen.findByText(/Claude Code is not signed in/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Set it up' }));
    expect(screen.getByRole('dialog', { name: 'Let Claude Code do it here' })).toBeVisible();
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

  it('says when Continua does not answer any more', async () => {
    const api = createSampleApi();
    const { client } = open(PATHS.suggestions, api);
    await screen.findAllByRole('article');
    vi.spyOn(api, 'getStatus').mockRejectedValue(new TypeError('Failed to fetch'));
    await act(() => client.refetchQueries({ queryKey: ['coding', 'status'] }));
    expect(await screen.findByRole('alert')).toHaveTextContent(
      /Continua does not answer. What you see is from today/
    );
    expect(await toDecide()).toHaveLength(FIRST);
  });

  it('keeps what it shows when a later request fails', async () => {
    const api = createSampleApi();
    const { client } = open(PATHS.suggestions, api);
    await screen.findAllByRole('link', { name: 'Show the proof' });
    vi.spyOn(api, 'getStatus').mockRejectedValue(new Error('gone'));
    vi.spyOn(api, 'listFindings').mockRejectedValue(new Error('gone'));
    await act(() => client.refetchQueries({ queryKey: ['coding'] }));
    expect(screen.getAllByRole('link', { name: 'Show the proof' })).not.toHaveLength(0);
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
