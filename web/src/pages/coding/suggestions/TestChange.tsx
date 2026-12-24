import { useState } from 'react';
import { Link } from 'react-router-dom';
import type {
  CodingChangeTest,
  CodingChangeTestAnswer,
  CodingChangeTestResult,
  CodingSetupItem,
} from '../../../api/coding';
import { DateTime } from '../../../components/ui/DateTime';
import { Dot, LoadError, QUIET_ACTION, Sentence, TD, TEXT_LINK, TH, Waiting } from '../kit';
import { useCodingChangeTest } from '../queries';
import { Command, PRICE } from '../skills/SkillTests';
import { dayText, modelName, plural, sessionPath } from '../words';

const TONES: Record<CodingChangeTestAnswer['tone'], string> = {
  good: 'var(--ok)',
  bad: 'var(--alarm)',
  not_sure: 'var(--fg-3)',
};
const WORDS = { right: 'Right', wrong: 'Wrong', unclear: 'Not sure' } as const;

/** Below a line that Continua added: what a test of it showed, and the way to do one. */
export function TestChange({
  isLinked,
  item: { id, name, no_test, test },
}: {
  /** The person comes from "Test it", so it is open. */
  isLinked: boolean;
  item: CodingSetupItem;
}) {
  const [isOpen, setIsOpen] = useState(isLinked);
  const action = test ? (isOpen ? 'Hide the test' : 'Show the test') : 'Test it';
  if (no_test && !test) {
    return (
      <p className="m-0 mt-1 max-w-[76ch] text-xs leading-[1.5] text-fg-3">
        It can’t be tested. {no_test}
      </p>
    );
  }
  return (
    <div className="mt-1 max-w-[76ch]">
      <div className="flex flex-wrap items-baseline gap-x-6">
        {test ? (
          <span className="flex min-w-0 items-baseline gap-2 leading-[1.45]">
            <Dot color={TONES[test.tone]} />
            <span>
              {test.headline}.{' '}
              <span className="text-xs text-fg-3">
                Tested <DateTime relative value={test.finished_at} />
              </span>
            </span>
          </span>
        ) : null}
        <button
          type="button"
          aria-expanded={isOpen}
          aria-label={`${action}: ${name}`}
          className={`-mx-2 ${QUIET_ACTION}`}
          onClick={() => setIsOpen(!isOpen)}
        >
          {action}
        </button>
      </div>
      {isOpen ? <Opened id={id} /> : null}
    </div>
  );
}

function Opened({ id }: { id: string }) {
  const { data, error, isError, refetch } = useCodingChangeTest(id);
  if (!data) {
    return isError ? (
      <LoadError
        title="Could not look for earlier tasks."
        error={error}
        onRetry={() => void refetch()}
      />
    ) : (
      <Waiting className="h-[120px]" />
    );
  }
  return (
    <div className="space-y-3 pb-2 pt-1 leading-[1.5]">
      {data.result ? <Result result={data.result} /> : null}
      {data.no_start ? <p className="m-0 text-fg-2">{data.no_start}</p> : null}
      {data.command ? (
        <Start command={data.command} test={data} />
      ) : (
        <p className="m-0 text-fg-2">
          {data.result ? 'It can’t be tested again now.' : 'It can’t be tested.'} {data.why_not}
        </p>
      )}
    </div>
  );
}

/** The number of runs comes first, because it is what the test takes from the person. */
function Start({
  command,
  test: { most_runs, requests, result, shows_problem, unseen, usual_runs = 0 },
}: {
  command: string;
  test: CodingChangeTest;
}) {
  return (
    <div>
      <p className="m-0 text-fg-2">
        <strong className="font-medium text-fg">
          {plural(usual_runs, 'run')}, at most {most_runs}.
        </strong>{' '}
        {result
          ? `${shows_problem ? '' : `${unseen} `}To test it again, start it in a terminal:`
          : `${requests.length} earlier tasks are done again in copies of this project, with the line and without it. ${
              shows_problem
                ? 'You see if the problem is gone, and if the tasks still work.'
                : unseen
            } Start it in a terminal:`}
      </p>
      <Command text={command} />
      <details className="mt-1.5 text-xs text-fg-3">
        <summary className="w-fit cursor-pointer max-md:py-1.5">
          What it costs, and <span className={TEXT_LINK}>which tasks</span>
        </summary>
        <p className="m-0 mt-1">
          First it tries the check of each task in a closed copy, without a model. Another commit
          takes the place of a task that can’t pass there. Then it asks before it starts. {PRICE}{' '}
          The result shows up here.
        </p>
        <ul className="m-0 mt-1 list-none p-0">
          {requests.map(({ at, commit, session_id, title }) => (
            <li key={session_id ?? commit}>
              {session_id ? (
                <Link to={sessionPath(session_id)} className={`${TEXT_LINK} max-md:py-1.5`}>
                  Your first request of {dayText(new Date(at))}
                </Link>
              ) : (
                <>
                  Commit {commit}: {title}
                </>
              )}
            </li>
          ))}
        </ul>
      </details>
    </div>
  );
}

function Result({
  result: { model, requests, right_means, runs, says },
}: {
  result: CodingChangeTestResult;
}) {
  return (
    <div>
      {says.map((line) => (
        <p key={line} className="m-0 text-fg-2">
          <Sentence>{line}</Sentence>
        </p>
      ))}
      <table className="mt-2 border-separate border-spacing-0">
        <thead>
          <tr>
            <th scope="col" className={TH}>
              Task
            </th>
            <th scope="col" className={TH}>
              Without the line
            </th>
            <th scope="col" className={TH}>
              With it
            </th>
          </tr>
        </thead>
        <tbody>
          {requests.map(({ at, commit, session_id, with: withLine, without }) => (
            <tr key={session_id ?? commit}>
              <td className={TD}>
                {session_id ? (
                  <Link to={sessionPath(session_id)} className={TEXT_LINK}>
                    Request of {dayText(new Date(at))}
                  </Link>
                ) : (
                  `Commit ${commit}`
                )}
              </td>
              <td className={TD}>{WORDS[without]}</td>
              <td className={TD}>{WORDS[withLine]}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="m-0 mt-2 text-xs text-fg-3">
        {right_means} {plural(runs, 'run')} with {modelName(model)}.
      </p>
    </div>
  );
}
