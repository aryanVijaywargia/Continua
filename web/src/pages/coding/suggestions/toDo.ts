/** All that the person can do, from every page, as one list. Things with the same fault are one entry. */

import type {
  CodingClaim,
  CodingSetupItem,
  CodingSharedSetup,
  CodingSkillAdvice,
  CodingSkillList,
} from '../../../api/coding';
import { useOpenSetups } from '../oneSetup/useOpenSetups';
import { fullName } from '../projectLook';
import { useCodingCleanUp, useCodingSkills, useSharedSetups } from '../queries';
import type { Mark } from '../simple';
import { countSkills, sessionsOf, tasksOf, type SkillTask } from '../skills/skillWords';
import { useAllTime } from '../view';
import { plainSentence, plural, serverName, SWITCH_OFF, type Area } from '../words';
import { placesOf, problemsOf, type Problem } from './kinds';
import { extensionCounts, useSuggestions } from './useSuggestions';

type SkillNotes = CodingSkillList['notes'];

/** What stands in the box of an entry. */
type Of =
  | { is: 'problem'; problem: Problem }
  | { is: 'setups'; setups: readonly CodingSharedSetup[] }
  | { is: 'servers'; claims: readonly CodingClaim[] }
  | { is: 'skills'; task: SkillTask }
  | {
      is: 'off';
      items: readonly CodingSetupItem[];
      /** Unused skills that only go together with their plugin. */
      ofPlugins?: readonly CodingSkillAdvice[];
    }
  | { is: 'notes'; notes: SkillNotes }
  | { is: 'tests'; skills: readonly CodingSkillAdvice[] };

export interface ToDo {
  id: string;
  /** All ids that a link to it can have. */
  ids: readonly string[];
  area: Area;
  mark: Mark;
  title: string;
  /** In a few words below the title, such as the projects. */
  note: string;
  /** Why it matters. */
  why: string;
  /** The skills or the servers that it is about. */
  names: readonly string[];
  of: Of;
}

/** Not after a failure, so that one part that fails does not hold back the others. */
export const isFirstTry = (query: { isFetched: boolean; failureCount: number }) =>
  !query.isFetched && query.failureCount === 0;

const RANK: Partial<Record<Mark, number>> = { repair: 0, decide: 1 };

/** The numbers in the menu, on Home and on the pages count this list, so they are the same everywhere. */
export function useToDo() {
  const scope = useAllTime();
  const suggestions = useSuggestions();
  const cleanUp = useCodingCleanUp(scope);
  const skillsQuery = useCodingSkills(scope);
  const setups = useOpenSetups();
  const { claimsQuery, failingServers, findingsQuery, open, unused } = suggestions;
  const needed = [findingsQuery, claimsQuery, cleanUp, skillsQuery, useSharedSetups()];
  const isPending = needed.some(isFirstTry);
  const items = cleanUp.data?.items ?? [];
  const skills = entriesOfSkills(skillsQuery.data, items, unused);
  const entries = isPending
    ? []
    : [
        ...entryOfSetups(setups),
        ...problemsOf(open).map(entryOfProblem),
        ...entryOfServers(failingServers),
        ...skills,
        ...entriesOfSetup(items, unused, skills),
        ...entryOfTests(skillsQuery.data?.skills ?? []),
      ].sort((a, b) => (RANK[a.mark] ?? 2) - (RANK[b.mark] ?? 2));
  return { cleanUp, entries, isPending, skillsQuery, suggestions };
}

/** The projects whose agents have different rules or skills. */
function entryOfSetups(open: readonly CodingSharedSetup[]): ToDo[] {
  if (open.length === 0) return [];
  // The rules come first: an agent needs them in each session.
  const withRules = open.filter(({ has_open_rules }) => has_open_rules);
  const isAboutRules = withRules.length > 0;
  const shown = isAboutRules ? withRules : open;
  const names = shown.map(({ repository }) => fullName(repository));
  const inProjects = names.length === 1 ? names[0] : plural(names.length, 'project');
  const skills = open.reduce((sum, { open_skills }) => sum + open_skills, 0);
  return [
    {
      id: ONE_SETUP,
      ids: [ONE_SETUP],
      area: isAboutRules ? 'instructions' : 'skills',
      mark: 'repair',
      title:
        names.length === 1 && shown[0].state === 'gone'
          ? `The shared rules of ${names[0]} are gone`
          : isAboutRules
            ? `Your agents follow different rules in ${inProjects}`
            : `${plural(skills, 'skill')} ${skills === 1 ? 'does' : 'do'} not reach all your agents in ${inProjects}`,
      note: names.length === 1 ? 'You use several agents there' : few(names),
      why: isAboutRules
        ? `A rule that you give to only one agent never reaches the others. You can keep the rules in one file for all of them.${
            skills > 0 ? ` ${plural(skills, 'skill')} can be shared too.` : ''
          }`
        : 'A skill that you give to one agent does not reach the others. A link gives it to all of them.',
      names: [],
      of: { is: 'setups', setups: [...shown, ...open.filter((one) => !shown.includes(one))] },
    },
  ];
}

const entryOfProblem = (problem: Problem): ToDo => ({
  id: problem.suggestions[0].id,
  ids: problem.suggestions.map(({ id }) => id),
  area: problem.area,
  mark: problem.mark,
  title: problem.title,
  note: placesOf(problem),
  why: problem.why,
  names: [],
  of: { is: 'problem', problem },
});

const few = (names: readonly string[]) =>
  names.length > 3
    ? `${names.slice(0, 2).join(', ')} and ${names.length - 2} more`
    : names.join(', ');

function entryOfServers(claims: readonly CodingClaim[]): ToDo[] {
  const names = [...new Set(claims.flatMap(({ extension }) => extension?.name ?? []))];
  if (names.length === 0) return [];
  return [
    {
      id: FAILING_SERVERS,
      ids: [FAILING_SERVERS, ...claims.map(({ id }) => id)],
      area: 'tools',
      mark: 'repair',
      title:
        names.length === 1
          ? `The MCP server ${serverName(names[0])} fails often`
          : `${names.length} MCP servers fail often`,
      note: names.length === 1 ? 'Many of its calls end with an error' : few(names.map(serverName)),
      why: 'Many of its calls end with an error.',
      names,
      of: { is: 'servers', claims },
    },
  ];
}

/** What the person can do about one skill or one server. */
export const entryOf = (entries: readonly ToDo[], area: Area, name: string) =>
  entries.find((entry) => entry.area === area && entry.names.includes(name));

/** Continua can switch off only the whole plugin, which is an entry of the tools. */
export const isOfPlugin = ({ origin }: CodingSkillAdvice) => origin?.kind === 'plugin';

type Unused = ReturnType<typeof useSuggestions>['unused'];

/** Everything about the skills themselves. What Continua can switch off is a list with a choice. */
function entriesOfSkills(
  data: { notes: SkillNotes; skills: readonly CodingSkillAdvice[] } | undefined,
  items: readonly CodingSetupItem[],
  unused: Unused
): ToDo[] {
  if (!data) return [];
  const off = items.filter(({ kind }) => kind === 'skill');
  const tasks = tasksOf(data.skills).map((task): ToDo => {
    const { kind, mark, part, skills, why } = task;
    const [{ name }] = skills;
    const own = off.filter(({ name: item }) => skills.some((skill) => skill.name === item));
    const ofPlugins = skills.filter(isOfPlugin);
    const isOff = kind === 'unused' && (own.length > 0 || ofPlugins.length > 0);
    return {
      id: `skills-${kind}`,
      ids: [`skills-${kind}`, ...(isOff && own.length > 0 ? idsOfOff(own, unused, ['skill']) : [])],
      area: 'skills',
      mark,
      title:
        task.title ??
        (part === 'repair'
          ? `The skill ${name} needs a repair`
          : kind === 'unused'
            ? `The skill ${name} was never used`
            : kind === 'test_hurts'
              ? `The skill ${name} made the work worse`
              : `You may not need the skill ${name}`),
      // The title has the name of a single one.
      note: skills.length > 1 ? few(skills.map((skill) => skill.name)) : plainSentence(why),
      why,
      names: skills.map((skill) => skill.name),
      of: isOff ? { is: 'off', items: own, ofPlugins } : { is: 'skills', task },
    };
  });
  // Codex shows only the names of all skills, so nothing is wrong with these.
  const notes = data.notes.filter(({ agent }) => agent !== 'codex');
  return [
    ...tasks,
    ...(notes.length > 0
      ? [
          {
            id: SKILL_LIST,
            ids: [SKILL_LIST],
            area: 'skills',
            mark: 'decide',
            title: 'Your agent does not see all that your skills say',
            note: 'The list of skills is too long',
            why: 'What it does not see, it can’t use.',
            names: [],
            of: { is: 'notes', notes },
          } satisfies ToDo,
        ]
      : []),
  ];
}

/** The entry about a list of skills that is too long. */
export const SKILL_LIST = 'skill-list';
export const ONE_SETUP = 'one-setup';
export const FAILING_SERVERS = 'failing-servers';
export const SERVERS_OFF = 'servers-off';
export const SKILL_TESTS = 'skills-to-test';

const idsOfOff = (
  items: readonly CodingSetupItem[],
  unused: Unused,
  kinds: readonly CodingSetupItem['kind'][]
) => [
  SWITCH_OFF,
  ...items.map(({ id }) => id),
  ...unused.filter(({ kind }) => kinds.includes(kind)).map(({ id }) => id),
];

function entriesOfSetup(
  items: readonly CodingSetupItem[],
  unused: Unused,
  skills: readonly ToDo[]
): ToDo[] {
  const of = (area: Area, kinds: readonly CodingSetupItem['kind'][], id: string): ToDo[] => {
    const own = left.filter(({ kind }) => kinds.includes(kind));
    if (own.length === 0) return [];
    const isUnused = own.every(({ reason }) => reason === 'unused');
    const rules = own.filter(({ kind }) => kind === 'rule' || kind === 'advice').length;
    return [
      {
        id,
        ids: [id, ...idsOfOff(own, unused, kinds)],
        area,
        mark: 'decide',
        title:
          rules > 0
            ? `You could remove ${plural(rules, 'rule')}`
            : `You could switch off ${extensionCounts(own)}`,
        note: rules > 0 ? 'Out of date, or there two times' : few([...new Set(own.map(nameOf))]),
        why: isUnused
          ? 'An agent loads them in each session and never used them.'
          : 'Unused, broken, or there two times.',
        names: own.map(({ name }) => name),
        of: { is: 'off', items: own },
      },
    ];
  };
  const listed = new Set(
    skills.flatMap(({ of: { is, ...of } }) => (is === 'off' && 'items' in of ? of.items : []))
  );
  const left = items.filter((item) => !listed.has(item));
  return [
    // Such as one that needs a repair too. Most are in the entry of the skills that nobody used.
    ...of('skills', ['skill'], 'skills-off'),
    ...of('tools', ['mcp_server', 'plugin'], SERVERS_OFF),
    ...of('instructions', ['rule', 'advice'], 'rules-off'),
  ];
}

const nameOf = ({ kind, name }: CodingSetupItem) =>
  kind === 'mcp_server' ? serverName(name) : name;

/** What agents use often, so a skill that does not help costs most there. */
export const toTestOf = (skills: readonly CodingSkillAdvice[]) =>
  skills
    .filter(({ can_test, group }) => can_test && group === 'worth_a_test')
    .sort((a, b) => sessionsOf(b).opened - sessionsOf(a).opened);

function entryOfTests(all: readonly CodingSkillAdvice[]): ToDo[] {
  const skills = toTestOf(all);
  if (skills.length === 0) return [];
  const names = skills.map(({ name }) => name);
  return [
    {
      id: SKILL_TESTS,
      ids: [SKILL_TESTS],
      area: 'skills',
      mark: 'unknown',
      title: `Find out if ${countSkills(skills)} ${skills.length === 1 ? 'helps' : 'help'}`,
      note: few(names),
      why: 'Your agent uses this often, but nobody knows if it makes the work better. Only a test can show it.',
      names,
      of: { is: 'tests', skills },
    },
  ];
}
