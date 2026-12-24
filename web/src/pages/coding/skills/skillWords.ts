/** What to do with the skills in plain words. Skills with the same fault are one thing to do. */

import type { CodingSkillAdvice, CodingSkillFact } from '../../../api/coding';
import type { Mark } from '../simple';
import { plural, sentenceParts } from '../words';
import { answerOf, isOutdated, type SkillResult } from './testWords';

/** A description behind a comment is there, so it is no missing one. The server says it in words. */
type Kind = CodingSkillFact['kind'] | 'behind_comment';

const kindOfFact = ({ kind, says }: CodingSkillFact): Kind =>
  kind === 'no_description' && says.startsWith('It has a description') ? 'behind_comment' : kind;

type Part = 'repair' | 'can_go';

interface Words {
  mark: Mark;
  /** Is there a fault to repair, or can the skill go? */
  part: Part;
  /** The title for several with the same fault, such as "3 skills". */
  title: (what: string) => string;
  /** Why it matters, for one of them. */
  why: string;
  /** The same for several of them. */
  whyAll: string;
  /** What the agent is asked to do. */
  ask: string;
}

const DESCRIBE =
  'Read the file and write a `description` at its very start, before any comment: one sentence that says when to use it. If it has one further down, move that up. Show me the sentences before you save them.';

/** What needs the person, the worst first. */
const TO_DO: ReadonlyArray<[Kind, Words]> = [
  [
    'test_hurts',
    {
      mark: 'repair',
      part: 'can_go',
      title: (what) => `${what} made the work worse`,
      why: 'It does harm. In a test, the results were worse with it.',
      whyAll: 'In a test, the work was worse with each of them.',
      ask: 'In a test, the work was worse with it than without it. Move its folder out of the skills folder, to a place where I can get it back, and tell me where it is.',
    },
  ],
  [
    'command_fails',
    {
      mark: 'repair',
      part: 'repair',
      title: (what) => `${what} use a command that failed`,
      why: 'It uses a command that failed.',
      whyAll: 'Your agent followed them, and the command failed.',
      ask: 'Find out why the command fails, correct the skill, and run the command to check it.',
    },
  ],
  [
    'gone',
    {
      mark: 'repair',
      part: 'repair',
      title: (what) => `${what} point to something that is not there`,
      why: 'It points to something that is not there.',
      whyAll: 'Your agent looks for a file or a command and does not find it.',
      ask: 'Find out what took the place of what is missing, and correct the skill.',
    },
  ],
  [
    'no_description',
    {
      mark: 'repair',
      part: 'repair',
      title: (what) => `${what} have no description`,
      why: 'It has no description, so your agent can’t tell when to use it.',
      whyAll: 'Your agent can’t tell when to use them.',
      ask: DESCRIBE,
    },
  ],
  [
    'behind_comment',
    {
      mark: 'repair',
      part: 'repair',
      title: (what) => `Your agent can’t see the description of ${what}`,
      why: 'A comment stands before its description, so your agent does not see it.',
      whyAll: 'A comment stands before it.',
      ask: DESCRIBE,
    },
  ],
  [
    'only_name',
    {
      mark: 'repair',
      part: 'repair',
      title: (what) => `Your agent sees only the names of ${what}`,
      why: 'Your agent sees only its name, because the list of skills is too long.',
      whyAll: 'The list of skills is too long, so their descriptions are left out.',
      ask: 'The list of my skills is too long, so the description of this one is left out. Say which long descriptions could be shorter, and which skills I could switch off. Change nothing before I agree.',
    },
  ],
  [
    'test_not_needed',
    {
      mark: 'decide',
      part: 'can_go',
      title: (what) => `You may not need ${what}`,
      why: 'You may not need it. In a test, the results were as good without it.',
      whyAll: 'In a test, the work was as good without them.',
      ask: 'In a test, the work was as good without it. Move its folder out of the skills folder, to a place where I can get it back, and tell me where it is.',
    },
  ],
  [
    'unused',
    {
      mark: 'decide',
      part: 'can_go',
      title: (what) => `${what} were never used`,
      why: 'No session used it.',
      whyAll: 'No session used them.',
      ask: 'No session used it. Tell me what it is for, and if I can switch it off.',
    },
  ],
];
const WORDS = new Map(TO_DO);

/** Claude Code lists the files of the user's slash commands as skills, but nobody calls them so. */
export const isCommand = ({ files }: CodingSkillAdvice) =>
  files.length > 0 &&
  files.every((file) => /[\\/]commands[\\/]/.test(file) && !file.endsWith('SKILL.md'));

/** "3 skills", "1 command" or "4 skills and commands" */
export function countSkills(skills: readonly CodingSkillAdvice[]): string {
  const commands = skills.filter(isCommand).length;
  if (commands === 0) return plural(skills.length, 'skill');
  if (commands === skills.length) return plural(commands, 'command');
  return `${skills.length} skills and commands`;
}

/** One thing to do, for one skill or for all with the same fault. */
export interface SkillTask {
  kind: Kind;
  mark: Mark;
  part: Part;
  skills: readonly CodingSkillAdvice[];
  /** Absent for one skill, whose name is the title. */
  title?: string;
  why: string;
  /** What the person says to their agent. */
  request: string;
  /** Suggestions can switch it off. */
  cleanUp: boolean;
}

/** The fault of one skill in a short sentence, with the command or the file. */
function whyOf(fact: CodingSkillFact): string {
  const { says } = fact;
  const kind = kindOfFact(fact);
  const name = sentenceParts(says).find(({ isCommand }) => isCommand)?.text;
  if (kind === 'command_fails' && name) return `It says to run \`${name}\`, which failed.`;
  if (kind === 'gone' && name) return `It points to \`${name}\`, which is not there.`;
  return WORDS.get(kind)?.why ?? says;
}

/** All that has to be repaired in a skill. */
export const faultsOf = ({ facts }: CodingSkillAdvice) =>
  facts.filter((fact) => WORDS.get(kindOfFact(fact))?.part === 'repair');

/** The text for the agent. A repair is about all faults of the skills, and not only the first. */
export function requestFor(kind: Kind, skills: readonly CodingSkillAdvice[]): string {
  const isRepair = WORDS.get(kind)?.part === 'repair';
  const asks = new Set([WORDS.get(kind)?.ask]);
  const about = skills.map((skill) => {
    const { files, name } = skill;
    const faults = isRepair ? faultsOf(skill) : [];
    for (const fault of faults) asks.add(WORDS.get(kindOfFact(fault))?.ask);
    const says = faults
      // The task says it already for all of them.
      .filter((fault) => kindOfFact(fault) !== kind || kind === 'command_fails' || kind === 'gone')
      .map((fault) => fault.says);
    return {
      name: `${name}${files.length > 0 ? ` (${files.join(', ')})` : ''}`,
      says: [...new Set(says)].join(' '),
    };
  });
  const ask = [...asks].join(' ');
  if (about.length === 1) {
    return [
      `This is about my ${isCommand(skills[0]) ? 'command' : 'skill'} ${about[0].name}.`,
      about[0].says,
      ask,
    ]
      .filter(Boolean)
      .join(' ');
  }
  const lines = about.map(({ name, says }) => `- ${name}${says ? `: ${says}` : ''}`);
  return `This is about ${countSkills(skills)} of mine:\n${lines.join('\n')}\nDo this for each of them. ${ask}`;
}

/** What decides about a skill, or nothing when there is nothing to do. The worst of several tests counts. */
function kindOf({ facts, group }: CodingSkillAdvice): Kind | undefined {
  if (group !== 'fix' && group !== 'try_without') return undefined;
  const kind = kindOfFact(facts[0]);
  const has = (other: Kind) => facts.some((fact) => fact.kind === other);
  // A test says more than how often a skill was opened.
  if (kind === 'unused' && has('test_helps')) return undefined;
  return kind === 'test_not_needed' && has('test_hurts') ? 'test_hurts' : kind;
}

/** Why one skill is on the list, and if there is more. */
function whyOne(kind: Kind, skill: CodingSkillAdvice): string {
  const more = faultsOf(skill).length - 1;
  const why = whyOf(skill.facts.find((fact) => kindOfFact(fact) === kind) ?? skill.facts[0]);
  return more > 0 ? `${why} It has ${plural(more, 'more fault')}.` : why;
}

/** What is so for one of several with the same fault, or nothing when the title says it for all. */
export function whyIn(kind: Kind, skill: CodingSkillAdvice): string | undefined {
  const why = whyOne(kind, skill);
  return why === WORDS.get(kind)?.why ? undefined : why;
}

const byPart = ({ part }: SkillTask) => (part === 'repair' ? 0 : 1);

/** What the person can do with their skills. One prompt can repair many, so those come first. */
export function tasksOf(skills: readonly CodingSkillAdvice[]): SkillTask[] {
  return TO_DO.flatMap(([kind, words]) => {
    const own = skills.filter((skill) => kindOf(skill) === kind);
    if (own.length === 0) return [];
    return [
      {
        kind,
        mark: words.mark,
        part: words.part,
        skills: own,
        ...(own.length > 1 ? { title: words.title(countSkills(own)) } : {}),
        why: own.length > 1 ? words.whyAll : whyOne(kind, own[0]),
        request: requestFor(kind, own),
        cleanUp: own.some(({ clean_up }) => clean_up),
      },
    ];
  }).sort(
    (a, b) => byPart(a) - byPart(b) || (a.part === 'repair' ? b.skills.length - a.skills.length : 0)
  );
}

/** "15 skills need a repair, and you could remove 2", or nothing when none of this is so. */
export function skillsHeadline(tasks: readonly SkillTask[]): string | undefined {
  const repairs = skillsOf(tasks.filter(({ part }) => part === 'repair'));
  const canGo = skillsOf(tasks.filter(({ part }) => part === 'can_go'));
  if (repairs.length === 0)
    return canGo.length > 0 ? `You could remove ${countSkills(canGo)}` : undefined;
  const needs = `${countSkills(repairs)} ${repairs.length === 1 ? 'needs' : 'need'} a repair`;
  return canGo.length > 0 ? `${needs}, and you could remove ${canGo.length}` : needs;
}

export const skillsOf = (tasks: readonly SkillTask[]) => tasks.flatMap(({ skills }) => skills);

const STATES: Record<Kind, string> = {
  gone: 'Needs a repair',
  command_fails: 'Needs a repair',
  only_name: 'Needs a repair',
  no_description: 'Needs a repair',
  behind_comment: 'Needs a repair',
  unused: 'Never used',
  not_tested: 'Not tested',
  user_starts: 'You start it',
  kept: 'You keep it',
  too_early: 'Too new to tell',
  not_opened: 'Not opened so far',
  in_use: 'Used now and then',
  test_helps: 'Keep it',
  test_hurts: 'Remove it',
  test_not_needed: 'You may not need it',
  test_cant_tell: 'Test not clear',
};

/** One word or two for a skill in a list. */
export function stateOf(skill: CodingSkillAdvice, results: readonly SkillResult[]): string {
  const [{ kind }] = skill.facts;
  if (kind === 'not_tested' && isOutdated(results)) return 'Changed since its test';
  if (skill.group !== 'fix') {
    const answer = answerOf(results);
    if (answer?.is === 'differs') return 'Depends on the model';
    if (answer?.is === 'helps') return STATES.test_helps;
  }
  return STATES[kindOf(skill) ?? kind];
}

/** In how many sessions it was, and in how many an agent opened it. */
export const sessionsOf = ({ seen }: CodingSkillAdvice) => ({
  opened: seen.reduce((sum, one) => sum + one.opened_sessions, 0),
  all: seen.reduce((sum, one) => sum + one.sessions, 0),
});

export function usedText(skill: CodingSkillAdvice): string {
  const { all, opened } = sessionsOf(skill);
  return all === 0 ? 'In no session yet' : `Used in ${opened} of ${plural(all, 'session')}`;
}

export const askForTest = (name: string) =>
  `Write a Continua test for my skill ${name}. The tool coding_skill_test has the guide, and so does the command "continua skills guide". Don't start the runs, tell me the command.`;
