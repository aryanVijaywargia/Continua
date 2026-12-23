import { Fragment, useState, type ReactNode } from 'react';
import { CopyButton } from '../../../components/CopyButton';
import type { CodingSkillAdvice, CodingSkillTest } from '../../../api/coding';
import { Bar, Chip, NUMBER, QUIET_ACTION, Segmented, Sentence, TD, TH } from '../kit';
import { dayText, modelName, plural } from '../words';
import { ADVICE, chipOf, isSmall, partsOf, type SkillResult, type TaskPart } from './testWords';

/** How many tasks show before the person asks for more. */
const FIRST = 4;
const PRICE =
  'The runs use a part of the limit of your plan, or cost money with an API key. Continua can’t see which one you have.';

/** What the tests of a skill showed, the answer first. */
export function SkillAnswer({
  advice,
  heading: Heading,
  results,
  tests,
}: {
  advice?: CodingSkillAdvice;
  heading: 'h2' | 'h3';
  results: readonly SkillResult[];
  tests: readonly CodingSkillTest[];
}) {
  const [picked, setPicked] = useState<string>();
  const [isOpen, setIsOpen] = useState(false);
  const [isOther, setIsOther] = useState(false);
  const best = results.find(({ label }) => label === picked) ?? results[0];
  if (!best) return null;
  const result = (isOther && best.other) || best;
  const other = result === best ? best.other : best;
  const { broken, finished_at, long_test, notes, opening, runs, warning } = result;
  const { skill_changed, test, test_changed, verdict } = result;
  const chip = chipOf(result);
  const [answer, ...reasons] = verdict?.says ?? opening?.says ?? [];
  const tasks = [...(verdict?.tasks ?? [])].sort((a, b) => differenceOf(b) - differenceOf(a));
  const others = verdict ? (opening?.says ?? []) : [];
  const small = verdict?.small;
  // A small test says itself what to do next.
  const toDo =
    verdict && !small && !skill_changed
      ? advice?.facts
          .find(({ kind }) => kind === `test_${verdict.word}`)
          ?.do?.replace(ADVICE[verdict.advice], '')
          .trim()
      : undefined;
  return (
    <section aria-label="Does it help?" className="mt-5">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <Heading className="m-0 text-[13px] font-semibold">Does it help?</Heading>
        {chip ? <Chip tone={chip.tone}>{chip.text}</Chip> : null}
        {results.length > 1 ? (
          <span className="ml-auto">
            <Segmented
              label="Model of the test"
              onChange={(label) => {
                setPicked(label);
                setIsOther(false);
              }}
              options={results.map(({ label }) => ({ value: label, label }))}
              value={best.label}
            />
          </span>
        ) : null}
      </div>
      <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,420px),1fr))] gap-x-9">
        <div>
          <p className="m-0 mt-1.5 max-w-[76ch] text-[15px] font-medium leading-[1.45]">
            {verdict && !skill_changed ? `${ADVICE[verdict.advice]} ` : ''}
            {answer}
          </p>
          {skill_changed || test_changed ? (
            <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-warn">
              {test.state === 'invalid'
                ? 'This result can be out of date.'
                : skill_changed
                  ? 'The skill was changed after this test, so this can be wrong now.'
                  : 'The test was changed after this result.'}
            </p>
          ) : null}
          {warning ? (
            <p className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-warn [overflow-wrap:anywhere]">
              {warning}
            </p>
          ) : null}
          {[...reasons, ...(verdict?.cost_says ? [verdict.cost_says] : []), ...others].map(
            (says) => (
              <p key={says} className="m-0 mt-1 max-w-[76ch] leading-[1.5] text-fg-2">
                {says}
              </p>
            )
          )}
          {toDo ? (
            <p className="m-0 mt-1 max-w-[76ch] leading-[1.5]">
              <Sentence>{toDo}</Sentence>
            </p>
          ) : null}
          {verdict && verdict.limits.length > 0 ? (
            <p className="m-0 mt-2 max-w-[76ch] text-xs leading-[1.6] text-fg-3">
              {verdict.limits.join(' ')}
            </p>
          ) : null}
          {long_test && !skill_changed && verdict?.advice !== 'keep' ? (
            <Command text={long_test} />
          ) : null}
          {other ? (
            <p className="m-0 mt-2 flex flex-wrap items-center gap-x-3 text-xs text-fg-2">
              {otherText(other)}
              <button
                type="button"
                className={`-ml-2 ${QUIET_ACTION}`}
                onClick={() => {
                  setIsOther(!isOther);
                  setIsOpen(false);
                }}
              >
                Show the {kindOf(other)}
              </button>
            </p>
          ) : null}
        </div>
        {verdict && tasks.length > 0 ? (
          <div>
            {verdict.word === 'not_tested' && small ? null : small ? (
              <TaskParts of={tasks.length} parts={partsOf(verdict)} />
            ) : (
              <dl className="m-0 mt-3 grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1.5 text-xs">
                <Share name="Right without it" share={verdict.passed_without} color="var(--bar)" />
                {verdict.passed_with === undefined ? null : (
                  <Share name="Right with it" share={verdict.passed_with} color="var(--series-1)" />
                )}
                {verdict.word === 'not_tested' ||
                verdict.low === undefined ||
                verdict.high === undefined ? null : (
                  <Difference high={verdict.high} low={verdict.low} />
                )}
              </dl>
            )}
            <Tasks tasks={tasks.slice(0, isOpen ? undefined : FIRST)} />
          </div>
        ) : null}
      </div>
      {isOpen ? (
        <div className="max-w-[76ch] text-xs leading-[1.6] text-fg-2">
          {opening ? (
            <ul aria-label="Requests of the test" className="m-0 mt-2.5 list-none p-0">
              {opening.requests.map(({ about, opened, runs: all }) => (
                <li key={about}>
                  Opened in {opened} of {plural(all, 'run')} when the request{' '}
                  {REQUESTS[about] ?? about}
                </li>
              ))}
            </ul>
          ) : null}
          {notes.map((note) => (
            <p key={note} className="m-0 mt-2.5">
              {note}
            </p>
          ))}
          {test.promise ? <p className="m-0 mt-2.5">Promise of the skill: {test.promise}</p> : null}
          {test.state === 'invalid' ? null : (
            <>
              <p className="m-0 mt-2.5">To test it again:</p>
              <Command text={result.again} />
              {long_test && verdict?.advice === 'keep' ? (
                <>
                  <p className="m-0 mt-2.5">The long test also finds a smaller difference:</p>
                  <Command text={long_test} />
                </>
              ) : null}
            </>
          )}
        </div>
      ) : null}
      <div className="mt-1.5 flex flex-wrap items-center gap-x-3 text-xs text-fg-3">
        <button
          type="button"
          aria-expanded={isOpen}
          className={`-ml-2 ${QUIET_ACTION}`}
          onClick={() => setIsOpen(!isOpen)}
        >
          {isOpen
            ? 'Show less'
            : tasks.length > FIRST
              ? `Show ${tasks.length - FIRST} more`
              : 'Show more'}
        </button>
        <span>
          {modelName(result.model)}, {dayText(new Date(finished_at))}, {plural(runs, 'run')}
          {test.project ? ` in ${test.project}` : ''}
        </span>
        {broken > 0 ? <span>{plural(broken, 'run')} broke</span> : null}
      </div>
      {tests
        .filter(({ state }) => state === 'started' || state === 'over' || state === 'invalid')
        .map((one) => (
          <div key={one.name} className="mt-2 max-w-[76ch] text-xs leading-[1.5] text-fg-3">
            <WithTest test={one} />
          </div>
        ))}
    </section>
  );
}

/** The words of the server are for a table. These end a sentence. */
const REQUESTS: Record<string, string> = {
  'needs it, with its words': 'needs it and has its words',
  'needs it, in other words': 'needs it, in other words',
  'sounds like it, but does not need it': 'only sounds like it',
  'about something else': 'is about something else',
};

type TaskCount = NonNullable<SkillResult['verdict']>['tasks'][number];

const differenceOf = ({ passed_with, passed_without, runs_with, runs_without }: TaskCount) =>
  runs_with === 0 || runs_without === 0
    ? 0
    : Math.abs(passed_with / runs_with - passed_without / runs_without);

const points = (part: number) => `${part > 0 ? '+' : ''}${Math.round(100 * part)}`;

function Share({ color, name, share }: { color: string; name: string; share: number }) {
  return (
    <>
      <dt className="text-fg-2">{name}</dt>
      <span aria-hidden="true">
        <Bar color={color} share={share} />
      </span>
      <dd className={`m-0 font-medium ${NUMBER}`}>{Math.round(100 * share)}%</dd>
    </>
  );
}

const kindOf = (result: SkillResult) => (isSmall(result) ? 'small test' : 'long test');

function otherText(result: SkillResult) {
  const { finished_at, runs } = result;
  const about = `${dayText(new Date(finished_at))}, ${plural(runs, 'run')}`;
  return `There is also a ${kindOf(result)} (${about}): ${chipOf(result)?.text ?? 'no answer'}.`;
}

const EMPTY = 'border border-fg-3';

/** All tasks of a small test in one bar, a cell for each. */
function TaskParts({ of, parts }: { of: number; parts: readonly TaskPart[] }) {
  return (
    <div className="mt-3 text-xs">
      <span aria-hidden="true" className="flex h-2 gap-0.5">
        {parts.flatMap(({ color, count, text }) =>
          Array.from({ length: count }, (_, index) => (
            <span
              key={`${text} ${index}`}
              className={`flex-1 rounded-[2px] ${color ? '' : EMPTY}`}
              style={{ background: color }}
            />
          ))
        )}
      </span>
      <p className="m-0 mt-2 flex flex-wrap gap-x-3.5 gap-y-1 text-fg-2">
        <span>Of {plural(of, 'task')}:</span>
        {parts.map(({ color, count, text }) => (
          <span key={text} className="inline-flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className={`size-2 rounded-[2px] ${color ? '' : EMPTY}`}
              style={{ background: color }}
            />
            <span>
              <span className="font-medium text-fg">{count}</span> {text}
            </span>
          </span>
        ))}
      </p>
    </div>
  );
}

/** Each task with its runs. A click on the name shows what the agent was asked. */
function Tasks({ tasks }: { tasks: readonly TaskCount[] }) {
  const [open, setOpen] = useState<string>();
  return (
    <table
      aria-label="Tasks of the test"
      className="mt-2.5 w-full table-fixed border-separate border-spacing-0"
    >
      <thead>
        <tr>
          <th scope="col" className={TH}>
            Task
          </th>
          <th scope="col" className={`${TH} ${NUMBER} w-[88px]`}>
            Without it
          </th>
          <th scope="col" className={`${TH} ${NUMBER} w-[88px]`}>
            With it
          </th>
        </tr>
      </thead>
      <tbody>
        {tasks.map((task) => (
          <Fragment key={task.name}>
            <tr>
              <th scope="row" className={`${TD} truncate text-left font-mono text-xs font-normal`}>
                {task.ask ? (
                  <button
                    type="button"
                    aria-expanded={open === task.name}
                    title={task.name}
                    onClick={() => setOpen(open === task.name ? undefined : task.name)}
                    className="max-w-full truncate text-left underline decoration-fg-3 decoration-dotted underline-offset-[3px] hover:decoration-fg max-md:min-h-[28px]"
                  >
                    {task.name}
                  </button>
                ) : (
                  task.name
                )}
              </th>
              <td className={`${TD} ${NUMBER} text-fg-2`}>
                {task.passed_without} of {task.runs_without}
              </td>
              <td className={`${TD} ${NUMBER} font-medium`}>
                {task.runs_with > 0 ? (
                  `${task.passed_with} of ${task.runs_with}`
                ) : (
                  <span className="font-normal text-fg-3">not tried</span>
                )}
              </td>
            </tr>
            {task.ask && open === task.name ? (
              <tr>
                <td
                  colSpan={3}
                  className="whitespace-pre-wrap border-b border-line pb-2.5 pt-2 text-xs leading-[1.5] text-fg-2 [overflow-wrap:anywhere]"
                >
                  {task.ask}
                </td>
              </tr>
            ) : null}
          </Fragment>
        ))}
      </tbody>
    </table>
  );
}

/** How much better the skill may really be. A wide band says that the runs know little about the size. */
function Difference({ high, low }: { high: number; low: number }) {
  const place = (part: number) => 50 * (1 + Math.max(-1, Math.min(1, part)));
  return (
    <>
      <dt className="text-fg-2">Likely difference</dt>
      <span aria-hidden="true" className="relative block h-1 rounded-[2px] bg-[var(--heat-0)]">
        <span
          className="absolute inset-y-0 min-w-[2px] rounded-[2px] bg-[var(--series-1)] opacity-60"
          style={{ left: `${place(low)}%`, width: `${place(high) - place(low)}%` }}
        />
        <span className="absolute -inset-y-[3px] left-1/2 w-px bg-fg-3" />
      </span>
      <dd className={`m-0 font-medium ${NUMBER}`}>
        {points(low)} to {points(high)} points
      </dd>
    </>
  );
}

/** How the person gets an answer for a skill that has none. */
export function SkillNotTested({
  canTest,
  heading: Heading,
  name,
  tests,
}: {
  canTest: boolean;
  heading: 'h2' | 'h3';
  name: string;
  tests: readonly CodingSkillTest[];
}) {
  // A test that has a part of its runs matters more than one that nobody started.
  const test =
    tests.find(({ state }) => state === 'started') ??
    tests.find(({ state }) => state === 'over') ??
    tests.find(({ state }) => state === 'ready') ??
    tests[0];
  return (
    <section aria-label="Does it help?" className="mt-5 border-t border-line pt-3.5">
      <Heading className="m-0 text-[13px] font-semibold">Does it help?</Heading>
      <div className="max-w-[76ch] text-xs leading-[1.5] text-fg-3">
        {test ? <WithTest test={test} /> : <WithoutTest canTest={canTest} name={name} />}
      </div>
    </section>
  );
}

function WithTest({ test }: { test: CodingSkillTest }) {
  const { command, fewest_runs = 0, most_runs = 0, name, runs_done = 0, state, why } = test;
  const { usual_runs } = test;
  if (state === 'invalid') {
    return (
      <>
        <p className="m-0">
          The test {name} can’t start: <span className="break-words">{why}</span>
        </p>
        <p className="m-0 mt-1">Ask your agent to repair it. To check it again, without any run:</p>
        <Command text={command} />
      </>
    );
  }
  return (
    <>
      <p className="m-0">
        {state === 'started'
          ? `A test has started: ${runs_done} of at most ${plural(most_runs, 'run')} are done. The same command goes on with it.`
          : state === 'over'
            ? `The last test stopped: ${why ?? 'it can’t go on'}. This starts a new one.`
            : `A test is ready. It takes ${
                usual_runs
                  ? `usually ${fewest_runs} to ${usual_runs} runs of Claude Code, and at most ${most_runs}`
                  : `${fewest_runs} to ${plural(most_runs, 'run')} of Claude Code`
              }. Start it in a terminal:`}
      </p>
      <Command text={command} />
      <p className="m-0 mt-1.5">{PRICE}</p>
    </>
  );
}

function WithoutTest({ canTest, name }: { canTest: boolean; name: string }) {
  if (!canTest) {
    return (
      <p className="m-0">
        Not tested. Continua can test only skills in a folder .claude/skills that the agent opens
        itself, not commands and not the skills of a plugin or of Codex yet.
      </p>
    );
  }
  return (
    <>
      <p className="m-0">
        Not tested yet. A test does the same tasks with it and without it, and compares how often
        the result is right. Your agent writes it, you start it. Say to your agent:
      </p>
      <Command
        text={`Write a Continua test for my skill ${name}. The tool coding_skill_test has the guide, and so does the command "continua skills guide". Don't start the runs, tell me the command.`}
        isWords
      />
    </>
  );
}

function Command({ isWords = false, text }: { isWords?: boolean; text: string }): ReactNode {
  return (
    <div className="mt-1.5 flex max-w-[640px] items-start gap-2 rounded-[8px] border border-line bg-soft py-1.5 pl-3 pr-1.5 text-fg-2">
      <span
        className={`min-w-0 flex-1 py-1 text-xs leading-[1.5] [overflow-wrap:anywhere] ${isWords ? '' : 'font-mono'}`}
      >
        {text}
      </span>
      <CopyButton
        bare
        value={text}
        idleLabel="Copy"
        errorLabel="Could not copy"
        className={`shrink-0 ${QUIET_ACTION}`}
      />
    </div>
  );
}
