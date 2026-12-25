import { useEffect, useRef, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import type { CodingSetupResult } from '../../../api/coding';
import { changedText, PATHS } from '../words';
import type { SetupAction, SetupChange } from './useSetupChange';

const RESULTS: Record<SetupAction, (count: number) => ReactNode> = {
  switch_off: (count) =>
    `Switched off ${count}. New sessions start without ${count === 1 ? 'it' : 'them'}.`,
  keep: () => (
    <>
      Saved. You find it under{' '}
      <Link to={PATHS.done} className="underline underline-offset-[3px]">
        Done
      </Link>
      .
    </>
  ),
  bring_back: (count) => (count === 1 ? 'It is back.' : `${count} are back.`),
};

/** What came of the last click, in both parts of the page. */
export function SetupResult({ setup: { done, error, forget, save } }: { setup: SetupChange }) {
  return (
    <>
      {error ? (
        <p role="alert" className="m-0 text-err">
          {error.message}
        </p>
      ) : null}
      {done ? (
        <Result
          key={done.results.map(({ id }) => id).join() + done.action}
          action={done.action}
          results={done.results}
          onClose={forget}
          onUndo={(ids) => save('bring_back', ids)}
        />
      ) : null}
    </>
  );
}

/** Stays in view while the lists change, and takes the focus from the button that is gone. */
function Result({
  action,
  onClose,
  onUndo,
  results,
}: {
  action: SetupAction;
  onClose: () => void;
  onUndo: (ids: string[]) => void;
  results: readonly CodingSetupResult[];
}) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => box.current?.focus({ preventScroll: true }), []);
  const worked = results.filter(({ done }) => done);
  const changes = worked.flatMap(({ change }) => change ?? []);
  const failed = results.filter(({ done }) => !done);
  return (
    <div
      ref={box}
      tabIndex={-1}
      role="status"
      className="sticky bottom-4 z-20 w-fit max-w-full rounded-[8px] border border-line-strong bg-tip px-3.5 py-2 text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 font-medium">
        <span className="min-w-0 [overflow-wrap:anywhere]">
          {worked.length > 0 ? RESULTS[action](worked.length) : 'Nothing is changed.'}
          {changedText(worked)}
        </span>
        {changes.length > 0 ? (
          <button
            type="button"
            className="underline underline-offset-[3px] max-md:min-h-[40px]"
            onClick={() => onUndo(changes)}
          >
            Undo
          </button>
        ) : null}
        <button
          type="button"
          className="underline underline-offset-[3px] max-md:min-h-[40px]"
          onClick={onClose}
        >
          Close
        </button>
      </div>
      {failed.length > 0 ? (
        <ul className="m-0 mt-1.5 list-none space-y-1 p-0 leading-[1.45]">
          {failed.map(({ id, name, problem }) => (
            <li key={id} className="whitespace-pre-line break-words">
              {name ? `${name}: ` : ''}
              {problem}
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
