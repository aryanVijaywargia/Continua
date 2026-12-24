import type { CodingExtension } from '../../../api/coding';

const DAY = 86_400_000;
/** Made-up skills with how often each was opened on the days before today, the last one is today. */
type Sample = [string, number[], Array<[string, number]>];
const USED: Sample[] = [
  [
    'commit-message',
    [1, 0, 2, 1, 1, 0, 0, 2, 1, 3, 1, 2, 0, 0, 2, 3, 1, 2, 2, 1, 0, 3, 2, 4, 2, 3, 1, 4, 5, 3],
    [
      ['claude-opus-5-6', 0.55],
      ['claude-sonnet-5-6', 0.3],
      ['gpt-6.2-sol', 0.15],
    ],
  ],
  [
    'go-tests',
    [0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 1, 0, 0, 1, 2, 1, 1, 2, 0, 1, 2, 3, 2, 1, 2, 1, 3, 4, 2],
    [
      ['claude-opus-5-6', 0.8],
      ['claude-sonnet-5-6', 0.2],
    ],
  ],
  [
    'review-diff',
    [2, 2, 1, 3, 1, 0, 0, 2, 1, 1, 2, 1, 0, 0, 1, 0, 1, 1, 0, 0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0],
    [
      ['claude-opus-4-8', 0.7],
      ['claude-opus-5-6', 0.3],
    ],
  ],
  [
    'changelog',
    [0, 0, 0, 1, 0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 1, 1, 0, 0, 0, 0, 0, 1, 2, 0, 0, 0, 1, 1],
    [
      ['gpt-6.2-sol', 0.75],
      ['claude-opus-5-6', 0.25],
    ],
  ],
  [
    'database-change',
    [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 0, 2, 0, 1, 0, 0, 0, 1, 0, 1],
    [['claude-opus-5-6', 1]],
  ],
];
/** The weeks before the days above, a bit quieter. */
for (const [name, days] of USED) {
  if (name === 'database-change') continue;
  const before = Array.from({ length: 54 }, (_, day) => {
    const uses = days[(day * 7 + 3) % days.length];
    return name === 'review-diff' ? uses + (day % 3 === 0 ? 1 : 0) : Math.max(0, uses - (day % 2));
  });
  days.unshift(...before);
}
const UNUSED =
  'api-docs marketing-kit:brand-voice bundle-size chart-maker code-of-conduct csv-tools dark-mode-check deploy-notes design-tokens docker-tips marketing-kit:email-draft error-pages form-builder git-bisect i18n-check image-optimizer incident-report marketing-kit:invoice-text marketing-kit:landing-page load-test marketing-kit:logo-pack meeting-notes onboarding-guide marketing-kit:poster-maker marketing-kit:pricing-table regex-helper screen-reader-check marketing-kit:seo-audit marketing-kit:slide-deck style-guide weekly-report'.split(
    ' '
  );

/** Made-up servers with the calls of each day, their tools, and in how many sessions each was there. */
const SERVERS: Array<{ of: Sample; loaded: number; tools: Array<[string, number]> }> = [
  {
    of: [
      'issue-board',
      [3, 0, 4, 2, 5, 0, 0, 6, 3, 4, 7, 2, 0, 0, 5, 8, 4, 6, 3, 1, 0, 7, 9, 6, 8, 5, 2, 9, 12, 6],
      [
        ['claude-opus-5-6', 0.6],
        ['claude-sonnet-5-6', 0.25],
        ['gpt-6.2-sol', 0.15],
      ],
    ],
    loaded: 41,
    tools: [
      ['get_issue', 0.52],
      ['search_issues', 0.27],
      ['add_comment', 0.14],
      ['close_issue', 0.07],
    ],
  },
  {
    of: [
      'web-search',
      [0, 1, 2, 0, 1, 0, 0, 3, 0, 2, 1, 4, 0, 1, 2, 3, 0, 5, 2, 0, 0, 1, 4, 2, 3, 0, 1, 2, 5, 1],
      [
        ['claude-opus-5-6', 0.7],
        ['gemini-3-pro', 0.3],
      ],
    ],
    loaded: 44,
    tools: [
      ['search', 0.8],
      ['open_page', 0.2],
    ],
  },
];
const IDLE_SERVERS = [
  'plugin_studio_design-files',
  'claude_ai_Mail',
  'cloud-costs',
  't3-code',
  '3f0c2a91-5b7d-4e18-9a46-d2c8e1b07f35',
  '8d41e6b2-0c9f-4a73-b5d8-61f2a7c3e904',
];
const TEMPORARY_SERVERS = ['fake-server', 'try-out'];

/** Who added each made-up server. Nobody knows it of the others. */
export const SERVER_ORIGINS: Record<string, CodingExtension['origin']> = {
  browser: 'provider',
  calendar: 'user',
  claude_ai_Mail: 'provider',
  claude_ai_Whiteboard: 'provider',
  docs: 'user',
  'plugin_studio_design-files': 'plugin',
  tracker: 'project',
  'web-search': 'user',
  't3-code': 'other_app',
  '3f0c2a91-5b7d-4e18-9a46-d2c8e1b07f35': 'provider',
  '8d41e6b2-0c9f-4a73-b5d8-61f2a7c3e904': 'provider',
};

const sum = (values: readonly number[]) => values.reduce((all, value) => all + value, 0);

export function moreServers(from?: string): CodingExtension[] {
  return [
    ...SERVERS.map(({ loaded, of, tools }): CodingExtension => {
      const server = usedOnes([of], 'mcp_server', from)[0];
      return {
        ...server,
        listed_sessions: loaded,
        used_sessions: Math.min(loaded, Math.ceil(server.uses * 0.18)),
        tools: tools.map(([value, share]) => ({ value, count: Math.round(server.uses * share) })),
      };
    }),
    ...IDLE_SERVERS.map((name) => unusedOne('mcp_server', name)),
    ...TEMPORARY_SERVERS.map((name) => ({
      ...unusedOne('mcp_server', name),
      only_temporary: true,
    })),
  ];
}

export const moreSkills = (from?: string): CodingExtension[] => [
  ...usedOnes(USED, 'skill', from),
  ...UNUSED.map((name) => unusedOne('skill', name)),
];

const unusedOne = (kind: CodingExtension['kind'], name: string): CodingExtension => ({
  kind,
  name,
  listed_sessions: 28,
  used_sessions: 0,
  uses: 0,
  failed: 0,
  uses_over_time: [],
  used_by: [],
});

function usedOnes(
  samples: readonly Sample[],
  kind: CodingExtension['kind'],
  from?: string
): CodingExtension[] {
  const now = Date.now();
  const start = from ? Date.parse(from) : 0;
  return samples.map(([name, days, models]): CodingExtension => {
    const all = days.flatMap((uses, index) => {
      const at = new Date(now - (days.length - 1 - index) * DAY);
      at.setHours(index === days.length - 1 ? 0 : 9 + (index % 9), 15, 0, 0);
      return uses > 0 && at.getTime() >= start ? [{ at: at.toISOString(), uses }] : [];
    });
    const uses = sum(all.map((day) => day.uses));
    return {
      kind,
      name,
      listed_sessions: 44,
      used_sessions: Math.min(40, Math.ceil(uses * 0.7)),
      uses,
      failed: 0,
      last_used_at: all.at(-1)?.at,
      uses_over_time: all,
      used_by: models.flatMap(([model, share]) => {
        const own = Math.round(uses * share);
        return own > 0
          ? [{ agent: model.startsWith('gpt') ? 'codex' : 'claude_code', model, uses: own }]
          : [];
      }),
    };
  });
}
