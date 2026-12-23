import type { CodingEffect, CodingEffectNumber } from '../../../api/coding';
import { REPOSITORIES } from './plans';

const DAY = 86_400_000;
const { quill, tidepool } = REPOSITORIES;
const repository = ({ id, name }: typeof quill) => ({ id, name });

const share = (
  kind: CodingEffectNumber['kind'],
  what: string,
  [with_, of]: readonly [number, number],
  [withSince, ofSince]: readonly [number, number],
  trend: CodingEffectNumber['trend'],
  which = ''
): CodingEffectNumber => ({
  kind,
  says: `Before, ${what} in ${with_} of ${of} sessions${which} (${Math.round((100 * with_) / of)}%), and since then in ${withSince} of ${ofSince} (${Math.round((100 * withSince) / ofSince)}%).`,
  before: with_ / of,
  after: withSince / ofSince,
  trend,
});

const cost = (
  before: number,
  after: number,
  trend: CodingEffectNumber['trend']
): CodingEffectNumber => ({
  kind: 'request_cost',
  says: `One request cost about $${before.toFixed(2)} before and $${after.toFixed(2)} since.`,
  before,
  after,
  trend,
});

const setup = (
  before: number,
  after: number,
  trend: CodingEffectNumber['trend']
): CodingEffectNumber => ({
  kind: 'setup_tokens',
  says: `The agent read about ${before},000 tokens before it began to work, and ${after},000 since.`,
  before: before * 1000,
  after: after * 1000,
  trend,
});

type Planned = Omit<CodingEffect, 'id' | 'at'> & { daysAgo: number };

const PLANNED: readonly Planned[] = [
  {
    daysAgo: 2,
    kind: 'instructions',
    agent: 'claude_code',
    scope: 'project',
    repository: repository(tidepool),
    title: 'An agent changed CLAUDE.md',
    verdict: 'unknown',
    says: 'It is too early to say. It takes 10 sessions or more, and there were 4 since then.',
    sessions_before: 21,
    sessions_after: 4,
    open: true,
    numbers: [share('problems', 'something went wrong', [8, 21], [1, 4], 'unknown')],
  },
  {
    daysAgo: 19,
    kind: 'switched_off',
    agent: 'claude_code',
    scope: 'all_projects',
    title:
      'You switched off 7 skills such as `logo-lab`, `slides-kit` and `tax-forms` for all projects',
    verdict: 'better',
    says: 'It is better since then: the agent reads less before it begins.',
    sessions_before: 44,
    sessions_after: 37,
    open: true,
    numbers: [
      share('problems', 'something went wrong', [15, 44], [12, 37], 'same'),
      cost(0.41, 0.38, 'same'),
      setup(31, 23, 'lower'),
    ],
    beside:
      'While these sessions ran, `claude-opus-5-6` became the main model, after `claude-sonnet-5-6`, so this can be the reason too.',
  },
  {
    daysAgo: 21,
    kind: 'model',
    agent: 'claude_code',
    scope: 'all_projects',
    title: '`claude-opus-5-6` became the main model, after `claude-sonnet-5-6`',
    verdict: 'mixed',
    says: 'Some of it is better since then, and some is worse: less went wrong and one request costs more.',
    sessions_before: 42,
    sessions_after: 39,
    open: true,
    numbers: [
      share('problems', 'something went wrong', [22, 42], [8, 39], 'lower'),
      cost(0.24, 0.43, 'higher'),
    ],
  },
  {
    daysAgo: 26,
    kind: 'suggestion',
    agent: 'claude_code',
    scope: 'project',
    repository: repository(quill),
    title: 'You made a change because `make lint` failed',
    verdict: 'better',
    says: 'It is better since then: the problem is rarer.',
    sessions_before: 24,
    sessions_after: 18,
    open: true,
    numbers: [
      share(
        'its_problem',
        '`make lint` failed (a file was missing)',
        [11, 20],
        [1, 16],
        'lower',
        ' that ran it'
      ),
      share('problems', 'something went wrong', [10, 24], [5, 18], 'unknown'),
      cost(0.36, 0.33, 'unknown'),
    ],
  },
  {
    daysAgo: 33,
    kind: 'several',
    agent: 'codex',
    scope: 'all_projects',
    title: '`tide-tables`, `chart-colors` and 7 more things changed within 3 days',
    parts: [
      'The skills `tide-tables` and `chart-colors` are new',
      'The MCP server `notes` is gone',
      'An agent changed AGENTS.md',
      'The skill `old-forms` is gone',
      'The skills `maps` and `routes` are new',
      'You switched off the MCP server `mail` for all projects',
      '`gpt-5.4` became the main model, after `gpt-5.3-codex`',
    ],
    verdict: 'better',
    says: 'It is better since then: less went wrong. Nobody can say which of these changes did it.',
    sessions_before: 31,
    sessions_after: 34,
    open: true,
    numbers: [share('problems', 'something went wrong', [16, 31], [4, 34], 'lower')],
  },
  {
    daysAgo: 40,
    kind: 'added',
    agent: 'codex',
    scope: 'some_projects',
    title: 'The skill `release-notes` is new',
    verdict: 'same',
    says: 'There is no big difference in how often something went wrong since then.',
    sessions_before: 33,
    sessions_after: 35,
    open: true,
    numbers: [
      share('problems', 'something went wrong', [9, 33], [10, 35], 'same'),
      setup(14, 15, 'same'),
    ],
  },
];

/** The made-up changes, as far as a filter picks them. */
export const sampleEffects = (picks: (effect: CodingEffect) => boolean): CodingEffect[] =>
  PLANNED.map(({ daysAgo, ...effect }) => ({
    ...effect,
    id: `effect_${daysAgo}`,
    at: new Date(Date.now() - daysAgo * DAY).toISOString(),
  })).filter(picks);
