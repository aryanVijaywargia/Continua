import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {
  createMemoryRouter,
  createRoutesFromElements,
  Route,
  RouterProvider,
} from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import type { CodingApi, CodingSharedSetup } from '../../../api/coding';
import { ThemeProvider } from '../../../hooks/ThemeProvider';
import { CodingApiContext } from '../CodingApiContext';
import { codingRoutes } from '../codingRoutes';
import { REPOSITORIES } from '../fixture/plans';
import { createSampleApi } from '../fixture/sampleApi';
import { oneSetupPath, PATHS } from '../words';

Element.prototype.scrollIntoView = vi.fn();
window.scrollTo = vi.fn();
beforeEach(() => {
  localStorage.clear();
  sessionStorage.clear();
});

const { ferry, harbor, quill, tidepool } = REPOSITORIES;
const sample = () => createSampleApi({ twoSetups: true });

function open(path: string, api: CodingApi = sample()) {
  const router = createMemoryRouter(
    createRoutesFromElements(<Route path="/agents">{codingRoutes}</Route>),
    { initialEntries: [path] }
  );
  render(
    <ThemeProvider>
      <QueryClientProvider
        client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
      >
        <CodingApiContext.Provider value={api}>
          <RouterProvider router={router} />
        </CodingApiContext.Provider>
      </QueryClientProvider>
    </ThemeProvider>
  );
  return { api, router, user: userEvent.setup() };
}

/** The sample with a part of one setup changed. */
async function withSetup(part: Partial<CodingSharedSetup>) {
  const api = sample();
  const setup = { ...(await api.getSharedSetup(quill.id)), ...part };
  api.getSharedSetup = async () => setup;
  return api;
}

describe('one setup for all agents', () => {
  it('starts at the suggestions', async () => {
    const { router, user } = open(PATHS.suggestions);
    const title = 'Your agents follow different rules in 3 projects';
    await user.click(await screen.findByRole('button', { name: new RegExp(`^${title}`) }));
    const entry = screen.getByRole('article', { name: title });
    await user.click(
      within(entry).getByRole('link', { name: 'See the differences in quill-parser' })
    );
    expect(router.state.location.pathname).toBe(oneSetupPath(quill.id));
    expect(
      await screen.findByRole('heading', {
        name: 'Your agents follow different rules in quill-parser',
      })
    ).toBeInTheDocument();
  });

  it.each([true, false])('counts as one thing to do, when it is there: %s', async (twoSetups) => {
    open(PATHS.suggestions, createSampleApi({ twoSetups }));
    const areas = await screen.findByRole('navigation', { name: 'What it is about' });
    const count = Number(
      /\d+/.exec(within(areas).getByRole('link', { name: /^All/ }).textContent!)
    );
    const entries = within(screen.getByRole('region', { name: 'What you can do' }));
    const about = entries.queryAllByRole('button', { name: /^Your agents follow different rules/ });
    expect(about).toHaveLength(twoSetups ? 1 : 0);
    expect(screen.getByRole('link', { name: `Suggestions ${count}` })).toBeInTheDocument();
  });

  it('suggests nothing for a project that is not chosen', async () => {
    sessionStorage.setItem('continua_coding_scope', JSON.stringify({ projects: [ferry.id] }));
    const api = sample();
    const list = vi.spyOn(api, 'listSharedSetups');
    open(PATHS.suggestions, api);
    await waitFor(() => expect(list).toHaveBeenCalled());
    await screen.findByRole('navigation', { name: 'What it is about' });
    expect(screen.queryByText(/^Your agents follow different rules/)).toBeNull();
  });

  it('waits for a decision about rules that are not the same, then saves and takes it back', async () => {
    const { api, user } = open(oneSetupPath(quill.id));
    const button = await screen.findByRole('button', { name: 'Use one file' });
    expect(button).toBeDisabled();
    expect(
      screen.getByText('First pick which rules stay in 2 places and choose who follows 1 rule.')
    ).toBeInTheDocument();
    await user.click(screen.getByRole('radio', { name: /Ask before you add a new dependency/ }));
    await screen.findByText(/^First pick which rules stay in 1 place and/);
    await user.click(screen.getByRole('radio', { name: /at most 120 characters/ }));
    await screen.findByText('First choose who follows 1 rule.');
    const doubt = screen.getByRole('region', { name: 'Who should follow this rule?' });
    const all = within(doubt).getByRole('button', { name: 'Both' });
    expect(all).toHaveAttribute('aria-pressed', 'false');
    await user.click(all);
    await waitFor(() => expect(button).toBeEnabled());
    const shared = screen.getByLabelText('AGENTS.md');
    expect(shared).toHaveTextContent('Ask before you add a new dependency.');
    expect(shared).not.toHaveTextContent('Add a new small dependency');
    expect(shared).not.toHaveTextContent('at most 100 characters');

    await user.click(button);
    const dialog = screen.getByRole('dialog', { name: 'Save this change in quill-parser?' });
    expect(dialog).toHaveTextContent('Continua writes into this folder: ~/projects/quill-parser');
    expect(dialog).toHaveTextContent('~/projects/quill-parser/CLAUDE.md');
    expect(dialog).toHaveTextContent('Other rules may still say the opposite');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    expect(
      await screen.findByRole('heading', {
        name: 'Your agents share one file with rules in quill-parser',
      })
    ).toBeInTheDocument();
    expect(screen.queryByRole('dialog')).toBeNull();
    expect((await api.getSharedSetup(quill.id)).state).toBe('shared');

    const notice = screen.getByText(
      'Saved in ~/projects/quill-parser. Both agents get these rules from their next session on.'
    ).parentElement!;
    const ofNotice = within(notice).getByRole('button', { name: 'Undo' });
    const [ofPage] = screen.getAllByRole('button', { name: 'Undo' }).filter((b) => b !== ofNotice);
    await user.click(ofPage);
    await screen.findByRole('heading', {
      name: 'Your agents follow different rules in quill-parser',
    });
    const undone = await screen.findByText(/^Undone in ~\/projects\/quill-parser\./);
    expect(within(undone.parentElement!).queryByRole('button', { name: 'Undo' })).toBeNull();
    expect(notice).not.toBeInTheDocument();
  });

  it('takes the words of one file for all rules that are left', async () => {
    const { user } = open(oneSetupPath(quill.id));
    await user.click(await screen.findByRole('radio', { name: /at most 100 characters/ }));
    // Only one is left, so there is nothing to do for several.
    expect(screen.queryByRole('button', { name: 'Take those of AGENTS.md' })).toBeNull();
    const [both] = screen.getAllByRole('radio', { name: /Keep both/ });
    await user.click(both);
    const doubt = screen.getByRole('region', { name: 'Who should follow this rule?' });
    await user.click(within(doubt).getByRole('button', { name: 'Only Claude Code' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Use one file' })).toBeEnabled());
  });

  it('lets the agent of the person find rules that do not fit together', async () => {
    const { user } = open(
      oneSetupPath(quill.id),
      createSampleApi({ twoSetups: true, helper: 'ready', repairMs: 0 })
    );
    expect(await screen.findByText(/uses a part of your plan’s limit/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Let Claude Code compare the rules' }));
    expect(
      await screen.findByText(
        'Claude Code compared the rules and found 1 contradiction and 1 rule that both files have in other words.',
        {},
        { timeout: 5000 }
      )
    ).toBeInTheDocument();
    expect(await screen.findByText(/^First pick which rules stay in 4 places/)).toBeVisible();
    const [first, second] = screen.getAllByRole('group', { name: 'Which rule stays?' });
    expect(first).toHaveTextContent('They contradict each other. One wants a pull request');
    expect(within(first).getByRole('radio', { name: /Never push to/ })).not.toBeChecked();
    expect(second).toHaveTextContent('They say nearly the same.');
    expect(screen.getByRole('button', { name: 'Compare again' })).toBeEnabled();

    // AGENTS.md says it in two places, so both go together.
    const both = within(first).getByRole('radio', { name: /Commit a small fix/ });
    expect(both).toHaveAccessibleName(/below “Git”.*Push an urgent repair.*below “Release”/);
    expect(both).toHaveAccessibleName(/AGENTS.md has these 2/);
    await user.click(within(first).getByRole('radio', { name: /Never push to/ }));
    const shared = screen.getByLabelText('AGENTS.md');
    await waitFor(() => expect(shared).not.toHaveTextContent('urgent repair'));
    expect(shared).not.toHaveTextContent('Commit a small fix');
    expect(first).not.toHaveTextContent('says less');

    // The rule of AGENTS.md says more, and nobody loses that without seeing it.
    expect(second).toHaveTextContent('AGENTS.md has this one. It says more.');
    await user.click(within(second).getByRole('radio', { name: /each change in/ }));
    expect(within(second).getByRole('status')).toHaveTextContent(
      'You picked the one that says less.'
    );
    expect(screen.getByText(/^One rule that you picked leaves out something/)).toBeInTheDocument();
    await user.click(within(second).getByRole('radio', { name: /into your summary/ }));
    expect(within(second).queryByRole('status')).toBeNull();
    expect(screen.queryByText(/^One rule that you picked leaves out something/)).toBeNull();
  });

  it('says what still contradicts a pick in the new files', async () => {
    const api = sample();
    const plan = await api.planSharedSetup(quill.id, {});
    api.planSharedSetup = async () => ({
      ...plan,
      against: [{ picked: 'deps-x', other: 'rg' }],
      alike: [{ compared: 'push', other: 'vet' }],
    });
    open(oneSetupPath(quill.id), api);
    expect(
      await screen.findByText(
        /^AGENTS.md has one more rule that does not fit the one you picked: “Search with/
      )
    ).toBeInTheDocument();
    expect(
      screen.getByText(/^CLAUDE.md has a rule that stays: “Run `go vet.*nearly the same words as/)
    ).toBeInTheDocument();
  });

  it('says before a save that other rules may still say the opposite', async () => {
    const { pairs = [], rules = [] } = await sample().getSharedSetup(quill.id);
    const api = await withSetup({ pairs: pairs.map((pair) => ({ ...pair, found: 'against' })) });
    const plan = await api.planSharedSetup(quill.id, {});
    api.planSharedSetup = async () => ({
      ...plan,
      open: [],
      repeated: rules.slice(0, 4).map(({ id }) => id),
    });
    const { user } = open(oneSetupPath(quill.id), api);
    await user.click(await screen.findByRole('radio', { name: /at most 100 characters/ }));
    expect(
      await screen.findByText(
        /^4 more rules stay and say the same as one that you picked: “.*”, and 1 more\. Nothing/
      )
    ).toBeVisible();
    await user.click(await screen.findByRole('button', { name: 'Use one file' }));
    expect(screen.getByRole('dialog')).toHaveTextContent('Other rules may still say the opposite');
  });

  it('keeps both rules with a button for all when each one says something more', async () => {
    const { pairs = [] } = await sample().getSharedSetup(quill.id);
    const { user } = open(
      oneSetupPath(quill.id),
      await withSetup({
        pairs: pairs.map((pair, index) => ({
          ...pair,
          found: 'same',
          more: index === 0 ? 'both' : 'claude',
        })),
        compared: { can_start: true, is_done: true, is_old: false, left_out: 7, apart: 3 },
      })
    );
    expect(await screen.findByText(/^In 3 other pairs, each rule says/)).toHaveTextContent(
      'so both rules stay. 7 more pairs of rules say the same, but are not in the list'
    );
    expect(screen.getByText(/1 pair of rules that say the same only in part/)).toBeVisible();
    expect(screen.getByText(/^One of them keeps both rules/)).toBeVisible();
    await user.click(screen.getByRole('button', { name: 'Take those of AGENTS.md' }));
    const [first, second] = screen.getAllByRole('group', { name: 'Which rule stays?' });
    expect(within(first).getByRole('radio', { name: /Keep both/ })).toBeChecked();
    expect(within(second).getAllByRole('radio')[1]).toBeChecked();
  });

  it('advises to keep both when each rule says something more', async () => {
    const { pairs = [] } = await sample().getSharedSetup(quill.id);
    const { user } = open(
      oneSetupPath(quill.id),
      await withSetup({ pairs: pairs.map((pair) => ({ ...pair, found: 'same', more: 'both' })) })
    );
    const [first] = await screen.findAllByRole('group', { name: 'Which rule stays?' });
    expect(first).toHaveTextContent('each one says something more');
    await user.click(within(first).getAllByRole('radio')[0]);
    expect(within(first).getByRole('status')).toHaveTextContent('better keep both');
    await user.click(within(first).getByRole('radio', { name: /Keep both. Each one says/ }));
    expect(within(first).queryByRole('status')).toBeNull();
  });

  it('marks a much longer rule when the agent did not say that it says more', async () => {
    const { pairs = [], rules = [] } = await sample().getSharedSetup(quill.id);
    const long =
      'Ask before you add a new dependency, and write down why it is needed and who uses it.';
    const { user } = open(
      oneSetupPath(quill.id),
      await withSetup({
        pairs: pairs.map((pair) => ({ ...pair, found: 'same' as const })),
        rules: rules.map((rule) =>
          rule.id === 'deps'
            ? { ...rule, text: `- ${long}` }
            : rule.id === 'width'
              ? {
                  ...rule,
                  text: `<!-- The team chose it in May after a long talk. -->\n${rule.text}`,
                }
              : rule
        ),
      })
    );
    const [first, second] = await screen.findAllByRole('group', { name: 'Which rule stays?' });
    expect(first).toHaveTextContent('CLAUDE.md has this one. It is longer and can say more.');
    expect(second).not.toHaveTextContent('can say more');
    await user.click(within(first).getByRole('radio', { name: /small dependency/ }));
    expect(within(first).getByRole('status')).toHaveTextContent('You picked the shorter one.');
  });

  it('shows how the comparison goes, and what to do without an agent', async () => {
    const api = createSampleApi({ twoSetups: true, helper: 'ready', repairMs: 60_000 });
    const { user } = open(oneSetupPath(quill.id), api);
    await user.click(await screen.findByRole('button', { name: /compare the rules/ }));
    expect(await screen.findByText('Claude Code works on it')).toBeInTheDocument();
    const [work] = (await api.listRepairs()).repairs;
    const failed = { ...work, state: 'failed' as const, problem: 'No list came.' };
    api.changeRepair = async () => {
      api.listRepairs = async () => ({ repairs: [failed] });
      return failed;
    };
    await user.click(screen.getByRole('button', { name: 'Stop' }));
    expect(await screen.findByText('No list came.')).toBeInTheDocument();
    const start = vi.spyOn(api, 'startRepair');
    await user.click(screen.getByRole('button', { name: 'Try again' }));
    expect(start).toHaveBeenCalledWith({ kind: 'compare_rules', project: quill.id });
  });

  it('has a prompt for the comparison when no agent can start here', async () => {
    open(oneSetupPath(quill.id), createSampleApi({ twoSetups: true, helper: 'signed_out' }));
    expect(await screen.findByRole('button', { name: 'Do it here instead' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Copy prompt.*Compare the rules/ })).toBeVisible();
    expect(screen.queryByRole('button', { name: /Let Claude Code/ })).toBeNull();
  });

  it('does not offer the comparison again before it shows the result', async () => {
    const api = createSampleApi({ twoSetups: true, helper: 'ready', repairMs: 0 });
    const read = api.getSharedSetup.bind(api);
    const { user } = open(oneSetupPath(quill.id), api);
    const button = await screen.findByRole('button', { name: /compare the rules/ });
    let answer = () => {};
    api.getSharedSetup = async (id, signal) => {
      if ((await api.listRepairs()).repairs.some(({ state }) => state === 'ready')) {
        await new Promise<void>((resolve) => (answer = resolve));
      }
      return read(id, signal);
    };
    await user.click(button);
    expect(await screen.findByText(/Loading what it found/, {}, { timeout: 5000 })).toBeVisible();
    expect(screen.queryByRole('button', { name: /[Cc]ompare/ })).toBeNull();
    answer();
    expect(await screen.findByText(/found 1 contradiction/)).toBeInTheDocument();
  });

  it('says nothing of a comparison when there is nothing to compare', async () => {
    const compared = { can_start: false, is_done: true, is_old: false, left_out: 0, apart: 0 };
    open(oneSetupPath(quill.id), await withSetup({ compared }));
    await screen.findByRole('button', { name: 'Use one file' });
    expect(screen.queryByText(/compared the rules/)).toBeNull();
  });

  it('says when the rules changed after the comparison', async () => {
    const compared = { can_start: true, is_done: true, is_old: true, left_out: 0, apart: 0 };
    open(oneSetupPath(quill.id), await withSetup({ compared }));
    expect(await screen.findByText(/The rules changed after/)).toBeInTheDocument();
  });

  it('says before a save that nobody compared the rules, and offers to do it first', async () => {
    const compared = { can_start: true, is_done: false, is_old: false, left_out: 0, apart: 0 };
    const api = createSampleApi({ twoSetups: true, helper: 'ready', repairMs: 60_000 });
    const setup = { ...(await api.getSharedSetup(harbor.id)), compared };
    api.getSharedSetup = async () => setup;
    const { user } = open(oneSetupPath(harbor.id), api);
    await user.click(await screen.findByRole('button', { name: 'Use one file' }));
    const dialog = screen.getByRole('dialog');
    expect(dialog).toHaveTextContent('Continua only finds rules with nearly the same words.');
    await user.click(
      within(dialog).getByRole('button', { name: 'Let Claude Code compare them first' })
    );
    expect(await screen.findByText('Claude Code works on it')).toBeInTheDocument();
    expect(screen.queryByRole('dialog')).toBeNull();
    // The person can save now too, and sees that the comparison still goes on.
    await user.click(screen.getByRole('button', { name: 'Use one file' }));
    expect(screen.getByRole('dialog')).toHaveTextContent('Claude Code is still comparing');
  });

  it('gives all rules in doubt to all agents with one click', async () => {
    const { rules = [] } = await sample().getSharedSetup(quill.id);
    const { user } = open(
      oneSetupPath(quill.id),
      await withSetup({
        rules: rules.map((rule) => ({ ...rule, in_doubt: rule.place === 'claude' })),
      })
    );
    const doubt = await screen.findByRole('region', { name: 'Who should follow these 2 rules?' });
    await user.click(within(doubt).getByRole('button', { name: 'Both agents follow them' }));
    for (const all of within(doubt).getAllByRole('button', { name: 'Both' })) {
      expect(all).toHaveAttribute('aria-pressed', 'true');
    }
    expect(within(doubt).queryByRole('button', { name: 'Both agents follow them' })).toBeNull();
  });

  it('asks for the place of a rule in doubt when both rules of a pair stay', async () => {
    const { rules = [] } = await sample().getSharedSetup(quill.id);
    const { user } = open(
      oneSetupPath(quill.id),
      await withSetup({ rules: rules.map((rule) => ({ ...rule, in_doubt: rule.id === 'deps' })) })
    );
    const [both] = await screen.findAllByRole('radio', { name: /Keep both/ });
    expect(screen.queryByRole('region', { name: /^Who should follow/ })).toBeNull();
    await user.click(both);
    expect(screen.getByRole('region', { name: 'Who should follow this rule?' })).toHaveTextContent(
      'Ask before you add a new dependency.'
    );
  });

  it('says when a program writes the same into both files', async () => {
    const api = sample();
    const plan = await api.planSharedSetup(harbor.id, {});
    api.planSharedSetup = async () => ({ ...plan, twice: 1 });
    open(oneSetupPath(harbor.id), api);
    expect(await screen.findByText(/so it gets that part twice/)).toBeInTheDocument();
  });

  it('never gives Codex a skill that it has already, and links one that only it has', async () => {
    const { skills, ...setup } = await sample().getSharedSetup(quill.id);
    const items = (skills?.items ?? []).map((one) =>
      one.name === 'fuzz-parser' ? { ...one, in_shared: false, in_codex: true } : one
    );
    open(
      `${oneSetupPath(quill.id)}?part=skills`,
      await withSetup({ ...setup, skills: skills && { ...skills, items } })
    );
    expect(await screen.findByText(/it would list the name twice/)).toBeInTheDocument();
    expect(screen.queryByRole('checkbox', { name: /^trace/ })).toBeNull();
    expect(screen.getByRole('checkbox', { name: /^fuzz-parser/ })).toHaveAccessibleName(
      /Only Codex can use it\./
    );
    expect(screen.getByLabelText('Links')).toHaveTextContent(
      '.claude/skills/fuzz-parser → .codex/skills/fuzz-parser'
    );
  });

  it('lets a rule stay with one agent, but never moves a key', async () => {
    const { user } = open(oneSetupPath(harbor.id));
    await screen.findByRole('heading', { name: 'Codex gets no rules in harbor-api' });
    await user.click(
      within(screen.getByRole('group', { name: /Store each time in UTC/ })).getByRole('button', {
        name: 'Only Claude Code',
      })
    );
    const shared = await screen.findByLabelText('AGENTS.md');
    await waitFor(() => expect(shared).not.toHaveTextContent('UTC'));
    expect(shared).toHaveTextContent('type hints');
    expect(shared).not.toHaveTextContent('test server');
    expect(screen.queryByRole('group', { name: /key of the test server/ })).toBeNull();
    expect(screen.getByText(/has a key or a password in it/)).toBeInTheDocument();
    expect(screen.getByText(/Git ignores your CLAUDE.md/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'CLAUDE.md' }));
    expect(screen.getByLabelText('CLAUDE.md')).toHaveTextContent('Store each time in UTC.');
  });

  it('shares new rules that somebody wrote into the wrong file', async () => {
    open(oneSetupPath(tidepool.id));
    await screen.findByRole('heading', {
      name: '2 new rules reach only Claude Code in tidepool-shop',
    });
    expect(await screen.findByRole('button', { name: 'Share 2 rules' })).toBeEnabled();
  });

  it('leaves the files as they are when the person wants that, until they change their mind', async () => {
    const { user } = open(oneSetupPath(harbor.id));
    await user.click(await screen.findByRole('button', { name: 'Leave the files as they are' }));
    await user.click(await screen.findByRole('button', { name: 'Suggest it again' }));
    expect(
      await screen.findByRole('button', { name: 'Leave the files as they are' })
    ).toBeInTheDocument();
  });

  it('leaves the files of another tool alone', async () => {
    open(oneSetupPath(ferry.id));
    await screen.findByRole('heading', { name: 'ferry-maps already has one setup' });
    expect(screen.getByText('Continua leaves these files alone')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Use one file' })).toBeNull();
  });

  it('says why it cannot change some files', async () => {
    open(oneSetupPath(quill.id), await withSetup({ trouble: 'override', is_open: false }));
    await screen.findByRole('heading', { name: 'Continua can’t share the rules in quill-parser' });
    expect(screen.queryByRole('button', { name: 'Use one file' })).toBeNull();
  });

  it('gives the rules back when the shared file is gone', async () => {
    const saved = { change: 'change_1', at: '2026-12-20T10:00:00Z' };
    open(oneSetupPath(quill.id), await withSetup({ state: 'gone', saved }));
    expect(
      await screen.findByRole('heading', { name: 'The shared rules of quill-parser are gone' })
    ).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Undo' })).toBeInTheDocument();
    expect(screen.getByText(/It changes the files in/)).toHaveTextContent(
      '~/projects/quill-parser'
    );
    expect(screen.queryByRole('button', { name: 'Use one file' })).toBeNull();
  });

  it('names the rules that only Claude Code has', async () => {
    const { rules = [] } = await sample().getSharedSetup(quill.id);
    const alone = rules.filter(({ place }) => place === 'claude');
    open(
      oneSetupPath(quill.id),
      await withSetup({ state: 'shared', only_claude: alone.length, only_others: 0 })
    );
    expect(
      await screen.findByRole('heading', {
        name: 'Your agents share one file with rules in quill-parser',
      })
    ).toBeInTheDocument();
    expect(screen.getByText(/^\d+ rules? only for Claude Code$/)).toBeInTheDocument();
  });

  it('says when the files changed in the meantime', async () => {
    const api = sample();
    api.changeSharedSetup = async (id) => ({ id, done: false, problem: 'Look at them again.' });
    const { user } = open(oneSetupPath(harbor.id), api);
    const button = await screen.findByRole('button', { name: 'Use one file' });
    await user.click(button);
    await user.click(screen.getByRole('button', { name: 'Save' }));
    expect(await screen.findByRole('alert')).toHaveTextContent('Look at them again.');
  });

  it('offers Undo to somebody who comes back and lands on the other part', async () => {
    const { setup, plan } = {
      setup: await sample().getSharedSetup(quill.id),
      plan: await sample().planSharedSetup(quill.id, {}),
    };
    const api = await withSetup({
      state: 'shared',
      has_open_rules: false,
      saved: { change: 'rules-1', at: new Date().toISOString() },
      skills: { ...setup.skills!, saved: { change: 'links-1', at: new Date().toISOString() } },
    });
    api.planSharedSetup = async () => plan;
    const bring = vi
      .spyOn(api, 'changeSetup')
      .mockImplementation(async ({ ids }) => ({ results: ids.map((id) => ({ id, done: true })) }));
    const { user } = open(oneSetupPath(quill.id), api);
    const line = (await screen.findByText(/Continua put the rules into one file in/))
      .parentElement!;
    expect(screen.getByRole('button', { name: 'Skills (4)', pressed: true })).toBeVisible();
    await user.click(within(line).getByRole('button', { name: 'Undo' }));
    expect(bring).toHaveBeenLastCalledWith({ action: 'bring_back', ids: ['rules-1'] });
    await user.click(screen.getByRole('button', { name: 'Rules' }));
    const links = screen.getByText(/Continua put links to skills into/).parentElement!;
    await user.click(within(links).getByRole('button', { name: 'Undo' }));
    expect(bring).toHaveBeenLastCalledWith({ action: 'bring_back', ids: ['links-1'] });
  });

  it('gives skills to all agents after a last look, and takes it back', async () => {
    const api = sample();
    const save = vi.spyOn(api, 'changeSharedSetup');
    const { user } = open(oneSetupPath(quill.id), api);
    await user.click(await screen.findByRole('button', { name: 'Skills (4)' }));
    expect(
      screen.getByRole('heading', { name: '4 skills do not reach all your agents in quill-parser' })
    ).toBeInTheDocument();
    // The person takes one out, and picks one of two that are not the same.
    await user.click(screen.getByRole('checkbox', { name: /^fuzz-parser/ }));
    await user.click(
      within(screen.getByRole('group', { name: 'Which changelog all agents use' })).getByRole(
        'button',
        { name: 'The one of Codex' }
      )
    );
    expect(screen.getByLabelText('Links')).toHaveTextContent(
      '.claude/skills/changelog → .agents/skills/changelog'
    );
    await user.click(screen.getByRole('button', { name: 'Share 3 skills' }));
    const dialog = screen.getByRole('dialog', { name: 'Share 3 skills in quill-parser?' });
    expect(dialog).toHaveTextContent('Continua keeps the files of that folder');
    expect(dialog).toHaveTextContent('Continua writes into this folder: ~/projects/quill-parser');
    expect(dialog).toHaveTextContent('.claude/skills/release/agents/openai.yaml is new');
    await user.click(within(dialog).getByRole('button', { name: 'Save' }));
    await screen.findByRole('heading', {
      name: '1 skill does not reach all your agents in quill-parser',
    });
    expect(save).toHaveBeenCalledWith(quill.id, {
      action: 'share_skills',
      skills: ['add-rule', 'release', 'changelog'],
      skill_picks: { changelog: 'shared' },
      token: 'skills-new',
    });
    await user.click(within(screen.getByLabelText('Who has which skill')).getByText('Undo'));
    expect(await screen.findByRole('button', { name: 'Skills (4)' })).toBeInTheDocument();
  });

  it('leaves skills with their agents, and suggests them again', async () => {
    const { user } = open(`${oneSetupPath(quill.id)}?part=skills`);
    await user.click(await screen.findByRole('button', { name: 'Leave the skills as they are' }));
    expect(await screen.findByRole('checkbox', { name: /^add-rule/ })).not.toBeChecked();
    expect(screen.queryByRole('button', { name: 'Leave the skills as they are' })).toBeNull();
    await user.click(screen.getByRole('button', { name: 'Suggest it again' }));
    expect(await screen.findByRole('button', { name: 'Skills (4)' })).toBeInTheDocument();
  });

  it('starts with the skills of a project without rules', async () => {
    const api = await withSetup({
      state: 'no_rules',
      rules: [],
      pairs: [],
      has_open_rules: false,
    });
    api.listSharedSetups = async () => ({ projects: [await api.getSharedSetup(quill.id)] });
    const { user } = open(PATHS.suggestions, api);
    await user.click(
      await screen.findByRole('button', {
        name: /^4 skills do not reach all your agents in quill-parser/,
      })
    );
    await user.click(screen.getByRole('link', { name: 'See the differences' }));
    expect(await screen.findByLabelText('Who has which skill')).toBeInTheDocument();
    expect(screen.queryByRole('group', { name: 'Part of the setup' })).toBeNull();
  });

  it('counts only projects with rules when it is about rules, and leads to all', async () => {
    const api = sample();
    const { projects } = await api.listSharedSetups();
    api.listSharedSetups = async () => ({
      projects: projects
        .filter(({ is_open }) => is_open)
        .map((one, index) =>
          index === 0 ? one : { ...one, state: 'no_rules', has_open_rules: false, open_skills: 2 }
        ),
    });
    const { user } = open(PATHS.suggestions, api);
    const title = 'Your agents follow different rules in quill-parser';
    await user.click(await screen.findByRole('button', { name: new RegExp(`^${title}`) }));
    const entry = screen.getByRole('article', { name: title });
    expect(entry).toHaveTextContent('8 skills can be shared too.');
    const [first, second] = within(entry).getAllByRole('listitem');
    expect(first).toHaveTextContent('quill-parserDifferent rules and 4 skills not shared');
    expect(second).toHaveTextContent('2 skills not shared');
  });

  it('says who can use a skill, and warns only of links that lead nowhere for others', async () => {
    const { skills, ...setup } = await sample().getSharedSetup(quill.id);
    const agents = [...setup.agents, { ...setup.agents[0], agent: 'opencode' as const }];
    open(
      `${oneSetupPath(quill.id)}?part=skills`,
      await withSetup({
        agents,
        skills: skills && { ...skills, ignored_by_git: ['.agents/skills'] },
      })
    );
    expect(await screen.findByRole('checkbox', { name: /^add-rule/ })).toHaveAccessibleName(
      /Only Claude Code and OpenCode can use it\./
    );
    expect(screen.getByText(/^Git ignores \.agents\/skills/)).toHaveTextContent(
      'So the link shows up in git status as new. For others who get this repository, it leads nowhere'
    );
    // This link stands in the ignored folder, so nobody else gets it.
    await userEvent.click(screen.getByRole('checkbox', { name: /^fuzz-parser/ }));
    expect(screen.queryByText(/^Git ignores/)).toBeNull();
  });

  it('has only a prompt for hooks, and no more than the names of MCP servers', async () => {
    open(oneSetupPath(quill.id));
    const part = await screen.findByRole('region', { name: 'Hooks and MCP servers' });
    expect(part).toHaveTextContent('2 hooks of Claude Code do not run in Codex.');
    expect(part).toHaveTextContent('Only Claude Code has the MCP server go-docs.');
    expect(within(part).getByRole('button', { name: /Copy prompt/ })).toHaveAttribute(
      'title',
      expect.stringContaining('.claude/settings.json')
    );
  });

  it('has no page for a project with one agent', async () => {
    open(oneSetupPath('nothing'));
    expect(await screen.findByText('Nothing to share here')).toBeInTheDocument();
  });
});
