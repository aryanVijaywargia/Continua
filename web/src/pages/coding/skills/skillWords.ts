/** What to do with the skills in plain words. Skills with the same fault are one thing to do. */

import type { CodingSkillAdvice, CodingSkillFact } from '../../../api/coding';
import type { Mark } from '../simple';
import { plural, sentenceParts } from '../words';

type Kind = CodingSkillFact['kind'];

type Part = 'repair' | 'can_go';

interface Words {
  mark: Mark;
  /** Is there a fault to repair, or can the skill go? */
  part: Part;
  /** The title for several skills with the same fault. */
  title: (count: number) => string;
  /** Why it matters, for one of them. */
  why: string;
  /** The same for several of them. */
  whyAll: string;
  /** What the agent is asked to do. */
  ask: string;
}

/** What needs the person, the worst first. */
const TO_DO: ReadonlyArray<[Kind, Words]> = [
  [
    'test_hurts',
    {
      mark: 'repair',
      part: 'can_go',
      title: (count) => `${count} skills made the work worse`,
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
      title: (count) => `${count} skills use a command that failed`,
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
      title: (count) => `${count} skills point to a missing file`,
      why: 'It points to a missing file.',
      whyAll: 'Your agent looks for the file and does not find it.',
      ask: 'Find out what took the place of the missing file, and correct the skill.',
    },
  ],
  [
    'no_description',
    {
      mark: 'repair',
      part: 'repair',
      title: (count) => `${count} skills have no description`,
      why: 'It has no description, so your agent can’t tell when to use it.',
      whyAll: 'Your agent can’t tell when to use them.',
      ask: 'Read the skill and write a `description` at its start: one sentence that says when to use it. Show me the sentences before you save them.',
    },
  ],
  [
    'only_name',
    {
      mark: 'repair',
      part: 'repair',
      title: (count) => `Your agent sees only the names of ${count} skills`,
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
      title: (count) => `You may not need ${count} skills`,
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
      title: (count) => `${count} skills were never used`,
      why: 'No session used it.',
      whyAll: 'No session used them.',
      ask: 'No session used it. Tell me what it is for, and if I can switch it off.',
    },
  ],
];
const WORDS = new Map(TO_DO);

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
  /** The page Clean up can do it. */
  cleanUp: boolean;
}

/** The fault of one skill in a short sentence, with the command or the file. */
export function whyOf({ kind, says }: CodingSkillFact): string {
  const name = sentenceParts(says).find(({ isCommand }) => isCommand)?.text;
  if (kind === 'command_fails' && name) return `It says to run \`${name}\`, which failed.`;
  if (kind === 'gone' && name) return `It points to \`${name}\`, which is not there.`;
  return WORDS.get(kind)?.why ?? says;
}

export function requestFor(kind: Kind, skills: readonly CodingSkillAdvice[]): string {
  const ask = WORDS.get(kind)?.ask ?? '';
  const names = skills.map(({ facts, files, name }) => {
    const where = files.length > 0 ? ` (${files.join(', ')})` : '';
    const fact = facts.find((one) => one.kind === kind);
    const isAbout = kind === 'command_fails' || kind === 'gone' ? ` ${fact?.says ?? ''}` : '';
    return { isAbout, text: `${name}${where}` };
  });
  return names.length === 1
    ? `This is about my skill ${names[0].text}.${names[0].isAbout} ${ask}`
    : `This is about ${names.length} of my skills:\n${names
        .map(({ isAbout, text }) => `- ${text}${isAbout && `:${isAbout}`}`)
        .join('\n')}\nDo this for each of them. ${ask}`;
}

const byPart = ({ part }: SkillTask) => (part === 'repair' ? 0 : 1);

/** What the person can do with their skills. One prompt can repair many, so those come first. */
export function tasksOf(skills: readonly CodingSkillAdvice[]): SkillTask[] {
  const waiting = skills.filter(({ group }) => group === 'fix' || group === 'try_without');
  return TO_DO.flatMap(([kind, words]) => {
    const own = waiting.filter(({ facts }) => facts[0].kind === kind);
    if (own.length === 0) return [];
    return [
      {
        kind,
        mark: words.mark,
        part: words.part,
        skills: own,
        ...(own.length > 1 ? { title: words.title(own.length) } : {}),
        why: own.length > 1 ? words.whyAll : whyOf(own[0].facts[0]),
        request: requestFor(kind, own),
        cleanUp: own.some(({ clean_up }) => clean_up),
      },
    ];
  }).sort(
    (a, b) => byPart(a) - byPart(b) || (a.part === 'repair' ? b.skills.length - a.skills.length : 0)
  );
}

export const countOf = (tasks: readonly SkillTask[]) =>
  tasks.reduce((sum, { skills }) => sum + skills.length, 0);

const STATES: Record<Kind, string> = {
  gone: 'Needs a repair',
  command_fails: 'Needs a repair',
  only_name: 'Needs a repair',
  no_description: 'Needs a repair',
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
export const stateOf = ({ facts }: CodingSkillAdvice, isOld: boolean) =>
  isOld && facts[0].kind === 'not_tested' ? 'Changed since its test' : STATES[facts[0].kind];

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
