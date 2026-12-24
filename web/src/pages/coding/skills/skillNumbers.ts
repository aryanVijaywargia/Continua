/** What the pictures of the skills show. Each one answers a question that ends in something to do. */

import type {
  CodingAgentId,
  CodingRepository,
  CodingSkillAdvice,
  CodingSkillUse,
} from '../../../api/coding';
import { isCommand, skillsOf, tasksOf, type SkillTask } from './skillWords';
import { answerOf, type SkillResult, type TestsOfSkill } from './testWords';

/** A skill with its uses in the chosen time, of all agents together. */
export interface UsedSkill {
  skill: CodingSkillAdvice;
  uses: readonly CodingSkillUse[];
  /** How many sessions had it, and how many opened it. */
  had: number;
  opened: number;
  byAgent: number;
  byUser: number;
}

const sum = (values: readonly number[]) => values.reduce((all, value) => all + value, 0);

export function withUses(
  skills: readonly CodingSkillAdvice[],
  uses: readonly CodingSkillUse[]
): UsedSkill[] {
  const byName = new Map<string, CodingSkillUse[]>();
  for (const use of uses) byName.set(use.name, [...(byName.get(use.name) ?? []), use]);
  return skills.map((skill) => {
    const own = byName.get(skill.name) ?? [];
    return {
      skill,
      uses: own,
      had: sum(own.map(({ sessions }) => sessions)),
      opened: sum(own.map(({ opened_sessions }) => opened_sessions)),
      byAgent: sum(own.map(({ by_agent }) => by_agent)),
      byUser: sum(own.map(({ by_user }) => by_user)),
    };
  });
}

const byUse = (a: UsedSkill, b: UsedSkill) =>
  b.opened - a.opened || a.skill.name.localeCompare(b.skill.name);

/** The agents that have it, from their sessions and from their files. */
const agentsOf = ({ facts, seen }: CodingSkillAdvice) => [
  ...new Set([...seen, ...facts].map(({ agent }) => agent)),
];

/** No session shows a use by a hook or a subagent, so such a skill can be in use all the same. */
const isUnused = ({ opened, skill }: UsedSkill) => opened === 0 && !skill.hidden_use;

/**
 * About how many tokens the skills take at the start of each session, and how many are for unused ones. With
 * several agents, it is the one whose skills take most.
 */
export function startCost(skills: readonly UsedSkill[], isOneProject: boolean) {
  const there = skills.filter(
    ({ skill: { origin } }) =>
      origin?.kind === 'user' || (isOneProject && origin?.kind === 'project')
  );
  const tokens = (some: readonly UsedSkill[]) =>
    sum(some.map(({ skill }) => skill.start_tokens ?? 0));
  const costOf = (own: readonly UsedSkill[], agent?: CodingAgentId) => ({
    agent,
    all: tokens(own),
    unused: tokens(own.filter(isUnused)),
  });
  // Each agent loads only its own, so the sum of all is what no session has.
  const agents = [...new Set(there.flatMap(({ skill }) => agentsOf(skill)))];
  if (agents.length < 2) return costOf(there);
  return agents
    .map((agent) =>
      costOf(
        there.filter(({ skill }) => agentsOf(skill).includes(agent)),
        agent
      )
    )
    .reduce((most, cost) => (cost.all > most.all ? cost : most));
}

/** The skills that were used in the chosen time, the most used first. */
export function usedRows(skills: readonly UsedSkill[]) {
  return skills
    .filter(({ opened }) => opened > 0)
    .sort(byUse)
    .map(({ byAgent, byUser, had, opened, skill }) => {
      // Both can have started it in the same session. For a few, nothing says who it was.
      const onlyByUser = Math.min(byUser, Math.max(0, opened - byAgent));
      return {
        name: skill.name,
        had,
        opened,
        byAgent,
        byUser,
        onlyByUser,
        unknown: Math.max(0, opened - byAgent - onlyByUser),
        /** The agent could open it and never did. */
        isAsked: byUser > 0 && byAgent === 0 && !isOnlyForUser(skill),
      };
    });
}

/**
 * The skills without a use in the chosen time that an agent reads about at each start. First those that can
 * go, which is about all time, and then those that take most. Without `tokens`, nobody knows the cost.
 */
export function unusedRows(skills: readonly UsedSkill[]) {
  const canGo = new Set(
    skillsOf(tasksOf(skills.map(({ skill }) => skill)).filter(({ part }) => part === 'can_go')).map(
      ({ name }) => name
    )
  );
  const unused = skills.filter(isUnused).map(({ had, skill }) => ({
    name: skill.name,
    had,
    canGo: canGo.has(skill.name),
    isPlugin: skill.origin?.kind === 'plugin',
    tokens: skill.start_tokens,
  }));
  const isShown = ({ canGo: can, tokens }: (typeof unused)[number]) => can || tokens !== undefined;
  return {
    all: unused.length,
    /** Without a use that a session shows, but a hook or a subagent can load them. */
    hidden: skills.filter(({ opened, skill }) => opened === 0 && skill.hidden_use).length,
    /** Those of plugins that nothing else is known about. */
    unknown: unused.filter((row) => !isShown(row) && row.isPlugin).length,
    rows: unused
      .filter(isShown)
      .sort(
        (a, b) =>
          Number(b.canGo) - Number(a.canGo) ||
          (b.tokens ?? 0) - (a.tokens ?? 0) ||
          a.name.localeCompare(b.name)
      ),
  };
}

const FAULTS: Partial<Record<SkillTask['kind'], string>> = {
  no_description: 'No description',
  behind_comment: 'Hidden description',
  only_name: 'Only its name is seen',
  command_fails: 'Its command fails',
  gone: 'Names a missing file',
};

/** Each skill with a fault once, the most used first. */
export function faultRows(skills: readonly UsedSkill[]) {
  const opened = new Map(skills.map((used) => [used.skill.name, used.opened]));
  return tasksOf(skills.map(({ skill }) => skill))
    .filter(({ part }) => part === 'repair')
    .flatMap(({ kind, skills: own }) =>
      own.map(({ name }) => ({ name, fault: FAULTS[kind] ?? 'Another fault' }))
    )
    .sort((a, b) => (opened.get(b.name) ?? 0) - (opened.get(a.name) ?? 0));
}

export interface TestRow {
  name: string;
  /** The part of the tasks that came right, from 0 to 1. */
  without: number;
  with: number;
  /** The difference, such as "+3 of 8" tasks. */
  word: string;
}

const signed = (value: number) => `${value > 0 ? '+' : '−'}${Math.abs(value)}`;

/** In a small test, only what went wrong without the skill is tried again and again with it. */
function sharesOf({ verdict }: SkillResult): Omit<TestRow, 'name'> | undefined {
  if (!verdict || verdict.word === 'not_tested') return undefined;
  const { passed_with, passed_without, small, tasks } = verdict;
  if (passed_with !== undefined) {
    const points = Math.round((passed_with - passed_without) * 100);
    return {
      without: passed_without,
      with: passed_with,
      word: points === 0 ? 'Same' : `${signed(points)}%`,
    };
  }
  if (!small || tasks.length === 0) return undefined;
  const more = small.held - small.broke;
  return {
    without: small.right / tasks.length,
    with: (small.right + more) / tasks.length,
    word: more === 0 ? 'Same' : `${signed(more)} of ${tasks.length}`,
  };
}

/** What the tests showed, for the skills as they are now. The largest difference comes first. */
export function testRows(
  skills: readonly CodingSkillAdvice[],
  of: (name: string) => TestsOfSkill
): TestRow[] {
  return skills
    .flatMap(({ name }): TestRow[] => {
      const from = answerOf(of(name).results)?.from;
      const shares = from && sharesOf(from);
      return shares ? [{ name, ...shares }] : [];
    })
    .sort((a, b) => Math.abs(b.with - b.without) - Math.abs(a.with - a.without));
}

const isOnlyForUser = (skill: CodingSkillAdvice) =>
  isCommand(skill) ||
  skill.facts.some(({ kind, says }) => kind === 'user_starts' && says.startsWith('Only you'));

/** The id of all chats without a project. */
const NO_PROJECT = 'none';

/** With fewer sessions, one project only can be chance. */
const ENOUGH = 3;

/** The user's own skills, which all projects have, that only one project used, and which one. */
export function moveRows(skills: readonly UsedSkill[]) {
  return skills
    .filter(({ opened, skill }) => skill.origin?.kind === 'user' && opened >= ENOUGH)
    .sort(byUse)
    .flatMap(({ opened, skill, uses }) => {
      const places = new Map<string, CodingRepository>();
      for (const { repository } of uses.flatMap(({ used_in }) => used_in)) {
        places.set(repository.id, repository);
      }
      const [only] = places.values();
      // Chats without a project and folders for a test are no place for a skill.
      const isPlace = only && only.id !== NO_PROJECT && !only.temporary;
      return places.size === 1 && isPlace ? [{ name: skill.name, opened, repository: only }] : [];
    });
}
