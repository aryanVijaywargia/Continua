/** Where the made-up skills come from, what they cost, and which session opened them when. */

import type {
  CodingExtension,
  CodingFilter,
  CodingRepository,
  CodingSkillAdvice,
  CodingSkillUse,
} from '../../../api/coding';
import { extensionOf, isUseOf } from './overview';
import { REPOSITORIES } from './plans';
import type { BuiltSession } from './sessionBuilder';

const [first, ...others] = Object.values(REPOSITORIES).map(({ id, name, path }) => ({
  id,
  name,
  path,
}));
const ALL: CodingRepository[] = [first, ...others];

/** The same number for the same text, each time. */
const numberOf = (text: string) =>
  [...text].reduce((sum, letter) => (sum * 31 + letter.charCodeAt(0)) % 9973, 7);

/** How long ago a made-up skill had its last use. */
export const quietDaysOf = (name: string) => [2, 3, 5, 12, 20, 40, 75, 110][numberOf(name) % 8];

const originOf = (name: string): NonNullable<CodingSkillAdvice['origin']> =>
  name.includes(':')
    ? { kind: 'plugin', plugin: name.split(':')[0] }
    : numberOf(name) % 5 < 2
      ? { kind: 'project', repository: ALL[numberOf(name) % 3] }
      : { kind: 'user' };

/** What the names and descriptions of a few skills take. The others get a number from their name. */
const START_TOKENS: Record<string, number> = {
  'commit-message': 62,
  'go-tests': 118,
  'review-diff': 214,
  'image-optimizer': 402,
  'git-bisect': 356,
  'screen-reader-check': 318,
};

export function withPlaces(skill: CodingSkillAdvice): CodingSkillAdvice {
  const { files, name, seen } = skill;
  const origin = originOf(name);
  const number = numberOf(name);
  const isNameOnly = skill.facts.some(({ kind }) => kind === 'no_description');
  const start_tokens = isNameOnly
    ? Math.ceil(name.length / 4) + 3
    : (START_TOKENS[name] ?? 24 + ((number * number) % 191));
  // One that a hook can load is never called unused.
  const isNotKnown =
    seen.every(({ opened_sessions }) => opened_sessions === 0) &&
    !skill.facts.some(({ kind }) => kind === 'unused');
  return {
    ...skill,
    files:
      origin.kind === 'project'
        ? files.map((file) => file.replace('~/.claude', `${origin.repository!.path}/.claude`))
        : files,
    origin,
    ...(origin.kind === 'plugin' ? {} : { start_tokens }),
    ...(isNotKnown && number % 9 === 0 ? { hidden_use: true } : {}),
  };
}

/** One use of a skill. Several of them can be in one session. */
interface Opening {
  session: string;
  agent: CodingSkillUse['agent'];
  model: string;
  repository: CodingRepository;
  at: string;
  byUser: boolean;
}

/** How much of the work was in each project, the first one with the most. */
const SHARES = [0.45, 0.25, 0.15, 0.1, 0.05];
const isInOneProject = (name: string) =>
  originOf(name).kind === 'project' || numberOf(name) % 3 === 1;
const placesOf = (name: string): Array<{ repository: CodingRepository; share: number }> => {
  const number = numberOf(name);
  if (isInOneProject(name)) return [{ repository: ALL[number % 3], share: 1 }];
  return SHARES.map((share, at) => ({ repository: ALL[(at + number) % ALL.length], share }));
};

function pick<T extends { share: number }>(parts: readonly T[], at: number): T {
  let left = at;
  return parts.find(({ share }) => (left -= share) < 0) ?? parts[0];
}

/** The uses of a skill that no made-up session has. */
function openingsOf({ name, used_by, used_sessions, uses, uses_over_time }: CodingExtension) {
  const places = placesOf(name);
  const users = used_by.map((user) => ({ ...user, share: user.uses / uses }));
  const byUser = [0, 0.1, 0.25, 0.6, 1][numberOf(name) % 5];
  let use = 0;
  return uses_over_time.flatMap(({ at, uses: count }) =>
    Array.from({ length: count }, (): Opening => {
      const session = `${name} ${Math.floor((use++ * used_sessions) / uses)}`;
      const part = (what: string) => (numberOf(`${session} ${what}`) % 100) / 100;
      const { agent, model = '' } = pick(users, part('model'));
      const { repository } = pick(places, part('project'));
      return { session, agent, model, repository, at, byUser: part('user') < byUser };
    })
  );
}

const DAY = 86_400_000;
const KEPT_DAYS = 90;
const isIn = ({ agent, from, project }: CodingFilter, opening: Opening) =>
  (!agent || agent.includes(opening.agent)) &&
  (!project || project.includes(opening.repository.id)) &&
  (!from || opening.at >= from);

const countOf = <T>(list: readonly T[], keyOf: (one: T) => string) => new Set(list.map(keyOf)).size;

function useOf(
  name: string,
  agent: CodingSkillUse['agent'],
  sessions: number,
  openings: readonly Opening[]
): CodingSkillUse {
  const inSessions = (own: readonly Opening[]) => countOf(own, ({ session }) => session);
  const opened_sessions = inSessions(openings);
  const by_user = inSessions(openings.filter(({ byUser }) => byUser));
  const repositories = new Map(openings.map(({ repository }) => [repository.id, repository]));
  const times = new Map<string, number>();
  for (const { at } of openings) times.set(at, (times.get(at) ?? 0) + 1);
  return {
    agent,
    name,
    sessions: Math.max(sessions, opened_sessions),
    opened_sessions,
    by_user,
    by_agent: opened_sessions - by_user,
    models: [...new Set(openings.map(({ model }) => model))].map((model) => {
      const own = inSessions(openings.filter((opening) => opening.model === model));
      return { model, sessions: own, opened_sessions: own };
    }),
    used_in: [...repositories.values()]
      .map((repository) => ({
        repository,
        opened_sessions: inSessions(
          openings.filter((opening) => opening.repository.id === repository.id)
        ),
      }))
      .sort((a, b) => b.opened_sessions - a.opened_sessions),
    uses_over_time: [...times]
      .map(([at, uses]) => ({ at, uses }))
      .sort((a, b) => a.at.localeCompare(b.at)),
  };
}

/** The uses of a skill that only the counts have, by agent, in the part that the filters pick. */
export function usesOfMade(extension: CodingExtension, query: CodingFilter): CodingSkillUse[] {
  const { listed_sessions, name, used_by } = extension;
  const openings = extension.uses > 0 ? openingsOf(extension) : [];
  const origin = originOf(name);
  if (origin.repository && query.project && !query.project.includes(origin.repository.id))
    return [];
  const share = query.project
    ? placesOf(name)
        .filter(({ repository }) => query.project!.includes(repository.id))
        .reduce((sum, place) => sum + place.share, 0)
    : 1;
  const days = query.from ? (Date.now() - Date.parse(query.from)) / DAY : KEPT_DAYS;
  const agents = new Set<CodingSkillUse['agent']>([
    'claude_code',
    ...used_by.map((by) => by.agent),
  ]);
  if (numberOf(name) % 3 === 0) agents.add('codex');
  return [...agents]
    .filter((agent) => !query.agent || query.agent.includes(agent))
    .map((agent) =>
      useOf(
        name,
        agent,
        Math.round(
          listed_sessions *
            Math.max(share, 0.1) *
            Math.min(1, days / KEPT_DAYS) *
            (agent === 'codex' ? 0.3 : 1)
        ),
        openings.filter((opening) => opening.agent === agent && isIn(query, opening))
      )
    );
}

/** The uses of a skill in the made-up sessions, which are those that the filters pick. */
export function usesInSessions(
  name: string,
  having: readonly BuiltSession[],
  from?: string
): CodingSkillUse[] {
  const extension = extensionOf(`Skill:${name}`);
  return [...new Set(having.map(({ session }) => session.agent))].map((agent) => {
    const own = having.filter(({ session }) => session.agent === agent);
    return useOf(
      name,
      agent,
      own.length,
      own.flatMap(({ session, steps }) =>
        steps
          .filter(
            (step) =>
              !step.inherited && isUseOf(extension, step) && (!from || step.started_at >= from)
          )
          .map((step) => ({
            session: session.id,
            agent,
            model: session.models[0],
            repository: session.repository,
            at: step.started_at,
            byUser: false,
          }))
      )
    );
  });
}

/** A skill that no made-up session has, as the sessions that the filters pick show it. */
export function seenIn(skill: CodingSkillAdvice, uses: readonly CodingSkillUse[]) {
  const [before] = skill.seen;
  return uses.map(
    ({ agent, by_agent, by_user, models, opened_sessions, sessions, uses_over_time }) => ({
      agent,
      sessions,
      opened_sessions,
      by_user,
      by_agent,
      first_listed_at: before.first_listed_at,
      ...(uses_over_time.length > 0 ? { last_opened_at: uses_over_time.at(-1)!.at } : {}),
      models,
    })
  );
}
