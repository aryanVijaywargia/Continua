import type { CodingSetupRequest } from '../../../api/coding';
import { Action } from '../kit';
import { useChangeCodingSetup } from '../queries';
import { changedText } from '../words';
import { useNotice } from './useNotice';

/** Makes a change that needs no agent, at once, or takes one back. The notice of a change has the way back. */
export function SetupButton({
  action,
  done,
  ids,
  label,
  main = false,
  shown,
  what,
}: {
  action: CodingSetupRequest['action'];
  /** What the notice says after it. */
  done: string;
  ids: readonly string[];
  label: string;
  main?: boolean;
  /** The text on the page, for `add_advice`. The server adds no other one. */
  shown?: string;
  /** What it is about, for a screen reader with several of these buttons on a page. */
  what?: string;
}) {
  const setup = useChangeCodingSetup();
  const notify = useNotice();
  const failed = setup.data?.results.filter((result) => !result.done) ?? [];
  const problem =
    setup.error?.message ??
    (failed.length > 0
      ? failed
          .map(({ name, problem: why }) => (name && failed.length > 1 ? `${name}: ${why}` : why))
          .join(' ')
      : undefined);
  return (
    <>
      <Action
        busy={setup.isPending}
        main={main}
        onClick={() =>
          setup.mutate(
            { action, ids: [...ids], ...(shown ? { shown } : {}) },
            {
              onSuccess: ({ results }) => {
                if (action === 'bring_back') {
                  // It is the way back itself. Without a word, the notice of the change would stay.
                  if (results.every(({ done: isDone }) => isDone)) notify({ text: done });
                  return;
                }
                const changes = results.flatMap(({ change, done: isDone }) =>
                  isDone && change ? [change] : []
                );
                if (changes.length === 0) return;
                const problems = results.flatMap(({ problem: why }) => why ?? []);
                // The button can be gone after it, so the notice has the reason too.
                const text =
                  (problems.length > 0 ? `Done in part. ${problems[0]}` : done) +
                  changedText(results);
                notify({ text, changes, test: action === 'add_advice' ? changes[0] : undefined });
              },
            }
          )
        }
      >
        {label}
        {what ? <span className="sr-only">: {what}</span> : null}
      </Action>
      {problem ? (
        <p role="alert" className="m-0 basis-full text-xs text-err [overflow-wrap:anywhere]">
          {problem}
        </p>
      ) : null}
    </>
  );
}
