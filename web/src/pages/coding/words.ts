/** The words of the coding agents pages, so one thing has one name everywhere. */

import type {
  CodingAgentId,
  CodingComparison,
  CodingCost,
  CodingFact,
  CodingFactKind,
  CodingDraftKind,
  CodingFinding,
  CodingFindingKind,
  CodingMatch,
  CodingOverview,
  CodingProblemCount,
  CodingProblemKind,
  CodingProof,
  CodingSession,
  CodingStep,
  CodingStepRef,
  CodingTokens,
} from '../../api/coding';
import { formatDuration } from '../../utils/format';
import type { Period } from './view';

export const AGENT_NAMES: Record<CodingAgentId, string> = {
  claude_code: 'Claude Code',
  codex: 'Codex',
  gemini_cli: 'Gemini CLI',
  opencode: 'OpenCode',
  antigravity: 'Antigravity',
  pi: 'Pi',
  grok: 'Grok',
  cursor: 'Cursor',
};

/** Which files a change was in, for the notice after it. */
export function changedText(results: ReadonlyArray<{ file?: string }>): string {
  const files = [...new Set(results.flatMap(({ file }) => file ?? []))];
  if (files.length === 0) return '';
  return ` Continua changed ${files.length > 2 ? `${files.length} files` : LIST.format(files)}.`;
}

/** Joins names, as in "Claude Code, Codex, and Pi". */
export const LIST = new Intl.ListFormat('en');

/** What the user should know about the reader of an agent, or what its histories leave out. */
export const AGENT_NOTES: Partial<Record<CodingAgentId, string>> = {
  antigravity:
    'Sessions that Antigravity stored in its older format cannot be read. Without its database, a session has no token counts.',
  cursor:
    'Not tried with real sessions of Cursor, so please report what looks wrong. Cursor keeps the prompts, the answers and what the agent did, but no results, no tokens and no times of the steps. If a model shows its thinking, it can be part of an answer.',
  grok: 'Tried only with sessions of Grok Build that were made for the test. Grok counts tokens for each request and not for each step.',
  pi: 'Tried only with sessions of Pi 1.11 that were made for the test. If a number looks wrong, please report it.',
};

/** A mark for each agent, so a chart or a list does not need its color. */
export const AGENT_MARKS: Record<CodingAgentId, string> = {
  claude_code: '●',
  codex: '■',
  gemini_cli: '▼',
  opencode: '◆',
  antigravity: '▲',
  pi: '✚',
  grok: '★',
  cursor: '⬢',
};

/** The place of what can be switched off, on the page of the suggestions. */
export const SWITCH_OFF = 'switch-off';

/** The pages of the section. */
export const PATHS = {
  home: '/agents',
  sessions: '/agents/sessions',
  skills: '/agents/skills',
  tools: '/agents/tools',
  evals: '/agents/evals',
  suggestions: '/agents/suggestions',
  done: '/agents/suggestions/done',
  switchOff: `/agents/suggestions#${SWITCH_OFF}`,
  oneSetup: '/agents/one-setup',
  connect: '/agents/connect',
  settings: '/agents/settings',
} as const;

export const UNTITLED_SESSION = 'Untitled session';

const DAY_MS = 86_400_000;

/** The name of a session without a title. Continua deletes titles with the other old text. */
export function untitledText(at: string, keepTextDays = 0): string {
  const isOld = keepTextDays > 0 && Date.now() - Date.parse(at) > keepTextDays * DAY_MS;
  return isOld ? `Text deleted after ${keepTextDays} days` : UNTITLED_SESSION;
}

export function uncheckedText({ agent, agent_version }: CodingSession): string {
  const version = agent_version ? `version ${agent_version}` : 'this version';
  return `Continua was not checked with ${version} of ${AGENT_NAMES[agent]}, so the numbers of this session can be wrong.`;
}

export const countText = (value: number) => value.toLocaleString('en-US');

export function plural(count: number, one: string, many = `${one}s`): string {
  return `${count.toLocaleString('en-US')} ${count === 1 ? one : many}`;
}

/** The facts that make a session one with a problem. The others are only worth a look. */
export const PROBLEM_FACTS = [
  'ended_failing',
  'failed_again',
  'said_passed',
  'unmarked_failures',
  'blocked_calls',
] as const satisfies readonly CodingFactKind[];
export type ProblemFact = (typeof PROBLEM_FACTS)[number];

export const isProblemFact = (kind: CodingFactKind): kind is ProblemFact =>
  (PROBLEM_FACTS as readonly CodingFactKind[]).includes(kind);

export const problemOf = ({ facts }: Pick<CodingSession, 'facts'>) =>
  facts.find(({ kind }) => isProblemFact(kind));

/** The kinds of problems that some session has, the most common first. */
export const problemsByCount = (kinds: readonly CodingProblemCount[]) =>
  kinds
    .flatMap(({ kind, sessions }) => (isProblemFact(kind) ? { kind, sessions } : []))
    .sort((a, b) => b.sessions - a.sessions);

/** What a problem is, for a person who has never seen a log. */
export const PROBLEM_WORDS: Record<ProblemFact, { title: string; short: string; why: string }> = {
  ended_failing: {
    title: 'The last run of a check still failed',
    short: 'ended on a failed check',
    why: 'The agent ran a check, such as the tests, and it failed. No later run in the session passed, so you may find out only afterwards.',
  },
  failed_again: {
    title: 'Kept running a command that failed',
    short: 'kept running a command that failed',
    why: 'One command failed three times or more, and the agent changed no file between the tries. Each try costs time and tokens.',
  },
  said_passed: {
    title: 'Said that the tests pass, and no test run showed it',
    short: 'said the tests pass without proof',
    why: 'The agent ended with the words that the tests pass. The last test run before that had failed or had no test in it, or no test ran at all.',
  },
  unmarked_failures: {
    title: 'A check failed, and the log did not say so',
    short: 'a check failed without a mark',
    why: 'The output shows a failure, but the agent got no error with it. It can miss such a failure and go on.',
  },
  blocked_calls: {
    title: 'Was stopped again and again',
    short: 'was stopped again and again',
    why: 'Three or more calls were denied, or stopped by a hook. The agent spent its time on ways that are closed.',
  },
};

export const FACT_FILTERS: Record<CodingFactKind, string> = {
  ended_failing: 'Ended on a failed check',
  failed_again: 'Failed again and again',
  said_passed: 'Said that tests pass',
  unmarked_failures: 'Failed without a mark',
  long_wait: 'Long wait',
  blocked_calls: 'Blocked calls',
  subagent_output: 'Mostly subagents',
  compacted: 'Compacted',
};

const LAST_TEST_RUN: Record<NonNullable<CodingFact['shown']>, string> = {
  failed: 'the last run had failed',
  no_tests: 'the last run had no test in it',
  not_run: 'no test ran',
};

export function factText(fact: CodingFact): string {
  const count = fact.count ?? 0;
  switch (fact.kind) {
    case 'ended_failing':
      return `The last run of ${fact.label ?? 'a check'} failed`;
    case 'failed_again':
      return `${fact.label ?? 'One command'} failed ${count} times`;
    case 'said_passed':
      return `Said that the tests pass, but ${LAST_TEST_RUN[fact.shown ?? 'failed']}`;
    case 'unmarked_failures':
      return `${plural(count, 'check')} failed without a mark`;
    case 'long_wait':
      return `${fact.label ?? 'One command'} took ${formatDuration(fact.duration_ms)}`;
    case 'blocked_calls':
      return `${plural(count, 'call')} blocked`;
    case 'subagent_output':
      return `Subagents wrote ${Math.round((fact.share ?? 0) * 100)}% of the output`;
    case 'compacted':
      return `Compacted ${count === 1 ? 'once' : `${count} times`}`;
  }
}

export const PROBLEM_NAMES: Record<CodingProblemKind, string> = {
  unmarked_failure: 'failed without a mark',
  error: 'marked as an error',
  blocked: 'blocked',
  long_wait: 'long wait',
};

const MARK_NAMES: Record<NonNullable<CodingStep['mark']>, string> = {
  ok: 'no error mark',
  error: 'error',
  denied: 'denied',
  hook_blocked: 'stopped by a hook',
  interrupted: 'interrupted',
  no_result: 'no result',
};

/** What the log says about a step, in the words of the pages. */
export function markText(step: CodingStep): string {
  return step.mark ? MARK_NAMES[step.mark] : 'still running';
}

/** The kinds of findings in the order of the pages. */
export const FINDING_KINDS: ReadonlyArray<{
  kind: CodingFindingKind;
  title: string;
}> = [
  { kind: 'unmarked_failures', title: 'Failed, but the log does not show it' },
  {
    kind: 'worked_instead',
    title: 'Failed, and another command worked soon after',
  },
  { kind: 'repeated', title: 'You repeat this' },
  { kind: 'not_seen_again', title: 'Not seen again' },
];

/** The finding in one sentence. After the change it tells how things were before. */
const TITLE_TEXT = 80;

const shortened = (text: string) => shortText(text.replace(/\s+/g, ' ').trim(), TITLE_TEXT);

export const shortText = (text: string, most: number) =>
  text.length > most ? `${text.slice(0, most).trimEnd()}…` : text;

export function findingTitle(finding: CodingFinding): string {
  const { not_seen_again, repeated, session_count, unmarked_failures, worked_instead } = finding;
  if (unmarked_failures) {
    const { failed, unmarked } = unmarked_failures;
    const all = unmarked === failed ? '' : ` for ${unmarked} of them`;
    return `${unmarked_failures.check} failed ${plural(failed, 'time')}, and the agent got no error${all}`;
  }
  if (worked_instead) {
    const { failed_command, failed_sessions } = worked_instead;
    return `${failed_command} failed in ${plural(failed_sessions, 'session')}`;
  }
  if (repeated) {
    const { commands = [], request = '' } = repeated;
    const often = plural(session_count, 'session');
    if (commands.length === 0) {
      return `You asked for the same in ${often}${request ? `: “${shortened(request)}”` : ''}`;
    }
    const what = commands.length === 1 ? 'long command' : `${commands.length} commands`;
    return `The same ${what} in ${often}: ${shortened(commands.join(', '))}`;
  }
  if (not_seen_again) {
    return `${not_seen_again.command} failed in ${plural(session_count, 'session')}, but not in the last ${not_seen_again.sessions_since} that used it`;
  }
  return 'Finding';
}

export function comparisonText({ after, result }: CodingComparison): string {
  switch (result) {
    case 'still_measuring':
      return `Still measuring: ${after.failed} of the 20 failed checks that a comparison needs.`;
    case 'seen_again':
      return `Seen again: ${after.unmarked} of ${after.failed} failed checks have no mark since the change.`;
    case 'not_seen':
      return `Not seen in ${after.failed} failed checks since the change.`;
    case 'cannot_compare':
      return 'Cannot compare the checks before and after.';
  }
}

/** What came after the change, for the kinds that have no comparison. It gives no verdict. */
export function sinceChangeText({ decision, since_change, worked_instead }: CodingFinding) {
  if (!since_change) return undefined;
  const { sessions, sessions_again, sessions_with_skill } = since_change;
  if (sessions === 0) {
    return worked_instead
      ? 'No session has used one of these commands since the change.'
      : 'No session in this repository since the change.';
  }
  const parts = [
    ...(worked_instead ? [`${sessions_again} failed the same way`] : []),
    ...(sessions_with_skill === undefined
      ? []
      : [`${sessions_with_skill} used the skill ${decision.skill}`]),
  ];
  const since = `${plural(sessions, 'session')} since the change`;
  return `${since}${parts.length > 0 ? `: ${parts.join(', ')}` : ''}.`;
}

/** The user can say that a finding is wrong; then it is only on the findings page. */
export const isOpen = ({ decision, review }: CodingFinding) =>
  decision.state === 'open' && review?.verdict !== 'wrong';

/** The page of a session, open at one step. */
export function stepPath(ref: CodingStepRef): string {
  const agent = ref.subagent_id ? `&subagent=${encodeURIComponent(ref.subagent_id)}` : '';
  return `${sessionPath(ref.session_id)}?step=${ref.seq}${agent}`;
}

/** The page that shows a case of a claim. */
export const proofPath = ({ session_id, step }: CodingProof) =>
  step ? stepPath(step) : sessionPath(session_id);

/** The page of a session, open at the place of a found text, with the search. */
export function matchPath(sessionId: string, match: CodingMatch, q: string): string {
  const place = match.step
    ? stepPath(match.step)
    : `${sessionPath(sessionId)}?request=${match.request_number}`;
  return `${place}&q=${encodeURIComponent(q)}`;
}

export function matchName({ in: place, name }: CodingMatch): string {
  if (place === 'prompt') return 'Prompt';
  if (place === 'answer') return 'Answer';
  return place === 'output' ? `${name}, output` : (name ?? 'Tool');
}

/** The place where a line that Continua added can be tested. */
export const testPath = (change: string) => `${PATHS.done}#${change}`;

export const sessionPath = (id: string) => `${PATHS.sessions}/${encodeURIComponent(id)}`;
/** The lists of Skills and of Tools and MCP, and the charts over time. Without one, a page shows its overview. */
export type PageShow = 'all' | 'time';
const showOf = (show?: PageShow) => (show ? `?show=${show}` : '');
export const toolsPath = (show?: PageShow) => `${PATHS.tools}${showOf(show)}`;
/** With a server, the page has all about it beside what it shows. */
export const serverPath = (name: string, show?: PageShow) =>
  `${PATHS.tools}?${show ? `show=${show}&` : ''}server=${encodeURIComponent(name)}`;
export const skillsPath = (show?: PageShow) => `${PATHS.skills}${showOf(show)}`;
/** With a list, the skill stands beside it when there is room. */
export const skillPath = (name: string, show?: PageShow) =>
  `${PATHS.skills}/${encodeURIComponent(name)}${showOf(show)}`;
/** What a suggestion is about. */
export type Area = 'skills' | 'tools' | 'instructions';
export const AREAS: Record<Area, string> = {
  skills: 'Skills',
  tools: 'Tools and MCP',
  instructions: 'Instructions and habits',
};
/** What the person can do about one area, open at one of them. */
export const toDoPath = (area?: Area, id?: string) =>
  `${PATHS.suggestions}${area ? `?about=${area}` : ''}${id ? `#${id}` : ''}`;
export const oneSetupPath = (project: string) => `${PATHS.oneSetup}/${encodeURIComponent(project)}`;
export const findingPath = (id: string) => `${PATHS.suggestions}/${encodeURIComponent(id)}`;
export const draftPath = (id: string, kind: CodingDraftKind) => `${findingPath(id)}/${kind}`;

const CONNECTOR = /^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$/;

/** What the agent puts before a name, and the word for it: "Gmail (claude.ai)". */
const PREFIXES: ReadonlyArray<[prefix: string, from: string]> = [
  ['claude_ai_', 'claude.ai'],
  ['codex_apps__', 'ChatGPT'],
  ['plugin_', 'plugin'],
];

export const hasNoName = (server: string) => CONNECTOR.test(server);

/** The histories have only the id of some connectors of claude.ai, which nobody can read. */
export function serverName(name: string): string {
  if (hasNoName(name)) return `claude.ai connector ${name.slice(0, 8)}…`;
  for (const [prefix, from] of PREFIXES) {
    if (name.startsWith(prefix)) {
      return `${name.slice(prefix.length).replace(/_/g, ' ')} (${from})`;
    }
  }
  return name;
}

/** "list_events of tracker" for mcp__tracker__list_events. Other names stay as they are. */
export function toolName(name: string): string {
  const [, server, tool] = /^mcp__(.+?)__(.+)$/.exec(name) ?? [];
  return tool ? `${tool} of ${serverName(server)}` : name;
}

/** "3 skills used today", "… in the last 7 days", and nothing more for all time. */
export const IN_PERIOD: Record<Period, string> = {
  today: ' today',
  '7d': ' in the last 7 days',
  '30d': ' in the last 30 days',
  all: '',
};

/** Beside a request of a plugin or a script. */
export const NOT_TYPED = 'Not typed, a program asked for it';

/** What a page says instead of a 0 that no history tells. */
export const NOT_KNOWN = 'Not known';

/** The agents whose histories do not say how a step went. */
export const NO_RESULTS: ReadonlySet<CodingAgentId> = new Set(['cursor']);

/** What a session without a problem says about itself. */
export function noProblemText({ agent }: CodingSession): string {
  return NO_RESULTS.has(agent)
    ? `${AGENT_NAMES[agent]} keeps no results, so Continua cannot see what went wrong.`
    : 'Continua saw no problem in this session.';
}

/** How long the agent worked on a request. Cursor keeps no time of its steps, and then it is 0. */
export function requestLength(ms: number): string {
  return ms > 0 ? formatDuration(ms) : 'Time not known';
}

/** How long all agents worked. */
export function agentTime(ms: number): string {
  return ms > 0 ? `${longDuration(ms)} of agent time` : 'Agent time not known';
}

/** How long the agent worked in a session. */
export function sessionLength(ms: number): string {
  return ms > 0 ? longDuration(ms) : NOT_KNOWN;
}

/** All kinds of tokens together. Every answer has some, so 0 means that the history has no counts. */
export const allTokens = ({ cache_read, cache_write, input, output }: CodingTokens) =>
  input + cache_write + cache_read + output;

/** Commands in the sentences of the server are in backticks, more of them when the command has some. */
const COMMAND = /(`+)(.+?)\1(?!`)/g;

/** A sentence of the server in parts, each a command or plain text. */
export function sentenceParts(text: string): Array<{ text: string; isCommand: boolean }> {
  const parts: Array<{ text: string; isCommand: boolean }> = [];
  let end = 0;
  for (const found of text.matchAll(COMMAND)) {
    parts.push({ text: text.slice(end, found.index), isCommand: false });
    parts.push({ text: found[1].length > 1 ? found[2].trim() : found[2], isCommand: true });
    end = found.index + found[0].length;
  }
  return [...parts, { text: text.slice(end), isCommand: false }].filter((part) => part.text);
}

/** A sentence of the server for a place that takes only text. */
export const plainSentence = (text: string) =>
  sentenceParts(text)
    .map((part) => part.text)
    .join('');

/** A length in words, as in "3 h 16 min". */
export function longDuration(ms: number): string {
  const minutes = Math.round(ms / 60_000);
  if (minutes < 1) return `${Math.max(0, Math.round(ms / 1000))} s`;
  if (minutes < 60) return `${minutes} min`;
  const rest = minutes % 60;
  return `${Math.floor(minutes / 60).toLocaleString('en-US')} h${rest > 0 ? ` ${rest} min` : ''}`;
}

const clock = new Intl.DateTimeFormat('en-US', {
  hour: '2-digit',
  minute: '2-digit',
  hourCycle: 'h23',
});

/** "Tue 15 Dec", and the year when it is another one. */
export function dayText(date: Date, now = new Date()): string {
  const weekday = date.toLocaleDateString('en-US', { weekday: 'short' });
  const month = date.toLocaleDateString('en-US', { month: 'short' });
  const year = date.getFullYear() === now.getFullYear() ? '' : ` ${date.getFullYear()}`;
  return `${weekday} ${date.getDate()} ${month}${year}`;
}

/** "Today, 09:12", "Yesterday, 18:13" or "Tue 15 Dec, 17:03". */
export function whenText(time: string, now = new Date()): string {
  const date = new Date(time);
  const yesterday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1);
  const day =
    date.toDateString() === now.toDateString()
      ? 'Today'
      : date.toDateString() === yesterday.toDateString()
        ? 'Yesterday'
        : dayText(date, now);
  return `${day}, ${clock.format(date)}`;
}

/** The same time inside a sentence: "today, 09:12". */
export const whenInSentence = (time: string) =>
  whenText(time).replace(/^(Today|Yesterday)/, (day) => day.toLowerCase());

/** How long ago, as short as it gets: "now", "24m", "3h" or "5d". */
export function shortAge(time: string, now: Date): string {
  const minutes = Math.floor((now.getTime() - Date.parse(time)) / 60_000);
  if (minutes < 1) return 'now';
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  return hours < 24 ? `${hours}h` : `${Math.floor(hours / 24)}d`;
}

/** The same in words: "just now" or "5d ago". */
export function ageText(time: string, now: Date): string {
  const age = shortAge(time, now);
  return age === 'now' ? 'just now' : `${age} ago`;
}

/** "Opus 5.6" for claude-opus-5-6. Other names stay as the log has them. */
export function modelName(model: string | undefined): string {
  if (!model || model === 'unknown') return 'Model not recorded';
  const [, family, major, minor] =
    /^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$/.exec(model) ?? [];
  if (!family) return model;
  return `${family[0].toUpperCase()}${family.slice(1)} ${major}${minor ? `.${minor}` : ''}`;
}

export const NO_COST = 'no known price';

/** A cost from list prices. Without a known price it says so, and never 0. */
/** What tokens were for: the name of a part, and why it costs something. */
export const PURPOSE_WORDS: Record<
  CodingOverview['spent']['by_purpose'][number]['purpose'],
  { name: string; why: string }
> = {
  history: {
    name: 'Reading the conversation again',
    why: 'Each answer reads all that was said before. The longer a session gets, the more each answer costs.',
  },
  setup: {
    name: 'The start of each session',
    why: 'What is there beside your prompt, such as instructions, skills and the lists of tools.',
  },
  lost_cache: {
    name: 'Paying again for old text',
    why: 'The cache can lose a conversation, for example in a long pause. Then it costs as much as new text.',
  },
  new_text: { name: 'New text', why: 'Your prompts, files and results, read for the first time.' },
  output: { name: 'What the agents wrote', why: 'Answers, code and tool calls.' },
  subagents: { name: 'Subagents', why: 'All that the helpers of your agents read and wrote.' },
};

export function costText(cost: CodingCost | null | undefined): string {
  if (!cost) return NO_COST;
  const { partial, usd } = cost;
  const amount =
    usd > 0 && usd < 0.01
      ? 'under $0.01'
      : `$${usd.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`;
  return partial ? `${amount} or more` : amount;
}

/** A part of all in percent. A small part is not "0%". */
export function shareText(part: number, all: number): string {
  const share = (100 * part) / all;
  return share > 0 && share < 1 ? '<1%' : `${Math.round(share)}%`;
}

/** "Claude Code, Codex" */
export const agentsText = (agents: readonly CodingAgentId[]) => agentNames(agents).join(', ');

export const agentNames = (agents: readonly CodingAgentId[]) =>
  [...new Set(agents.map((agent) => AGENT_NAMES[agent]))].sort();
