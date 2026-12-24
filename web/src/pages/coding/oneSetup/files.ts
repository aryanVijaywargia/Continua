/** What is in the instruction files now, and what is in them after the person decided. */

import type { Agent, Pair, Rule, SetupProject } from './sample';

export type Place = 'both' | Agent;

export interface Choices {
  /** Who follows a rule, when the person chose something else than Continua. */
  places: Readonly<Record<string, Place>>;
  /** Whose words stay, of two rules about the same thing. */
  picks: Readonly<Record<string, Agent>>;
  /** Somebody read the rules, so the pairs are known. */
  isCompared: boolean;
  /** The person also takes the CLAUDE.md away that only names the other file. */
  dropsClaudeFile: boolean;
}

export const CLAUDE_FILE = 'CLAUDE.md';
export const SHARED_FILE = 'AGENTS.md';
export const IMPORT = `@${SHARED_FILE}`;

export const placeOf = ({ gets, id, only }: Rule, { places }: Choices): Place =>
  places[id] ?? (only && gets.length === 1 ? gets[0] : 'both');

/** Of two rules with the same meaning, the words of the shared file stay when nobody picks. */
export const pickOf = ({ id, kind }: Pair, { picks }: Choices): Agent | undefined =>
  picks[id] ?? (kind === 'same' ? 'codex' : undefined);

export const openPairs = ({ pairs }: SetupProject, choices: Choices): Pair[] =>
  choices.isCompared ? pairs.filter((pair) => !pickOf(pair, choices)) : [];

const lineOf = ({ text }: Rule) => `- ${text}`;

function sectionsOf(rules: readonly Rule[]): string[] {
  const names = [...new Set(rules.map(({ section }) => section))];
  return names.map((name) =>
    [`## ${name}`, '', ...rules.filter(({ section }) => section === name).map(lineOf)].join('\n')
  );
}

const fileOf = (parts: readonly string[]) => `${parts.join('\n\n')}\n`;

export interface Files {
  shared?: string;
  claude?: string;
}

/** The files as they are now. */
export function filesNow({ kind, name, rules }: SetupProject): Files {
  const own = (agent: Agent) => rules.filter(({ gets }) => gets.includes(agent));
  const title = `# ${name}`;
  if (kind === 'one_file') return { claude: fileOf([title, ...sectionsOf(own('claude_code'))]) };
  const shared = fileOf([title, ...sectionsOf(own('codex'))]);
  if (kind !== 'drift')
    return { shared, claude: fileOf([title, ...sectionsOf(own('claude_code'))]) };
  const added = rules.filter(({ gets }) => !gets.includes('codex')).map(lineOf);
  return { shared, claude: fileOf([IMPORT, added.join('\n')]) };
}

/** The rules that stay, each with who follows it. A pair without a decision is not in it. */
export function rulesAfter(project: SetupProject, choices: Choices) {
  const pairs = choices.isCompared ? project.pairs : [];
  return project.rules.flatMap((rule) => {
    const pair = pairs.find((one) => one.claude_code === rule.id || one.codex === rule.id);
    if (!pair) return [{ rule, place: placeOf(rule, choices) }];
    const pick = pickOf(pair, choices);
    return pick && pair[pick] === rule.id ? [{ rule, place: 'both' as const }] : [];
  });
}

/** The files after it: the shared rules once, and what only one agent can follow. */
export function filesAfter(project: SetupProject, choices: Choices): Files {
  const after = rulesAfter(project, choices);
  const at = (wanted: Place) =>
    after.filter(({ place }) => place === wanted).map(({ rule }) => rule);
  const own = (heading: string, rules: readonly Rule[]) =>
    rules.length > 0 ? [[`## ${heading}`, '', ...rules.map(lineOf)].join('\n')] : [];
  const claude = own('Only for Claude Code', at('claude_code'));
  return {
    shared: fileOf([
      `# ${project.name}`,
      ...sectionsOf(at('both')),
      ...own('Only for Codex', at('codex')),
    ]),
    claude:
      choices.dropsClaudeFile && claude.length === 0 ? undefined : fileOf([IMPORT, ...claude]),
  };
}
