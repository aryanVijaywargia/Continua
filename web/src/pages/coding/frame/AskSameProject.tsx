import { useRef, useState } from 'react';
import { focusPage } from '../focusPage';
import { Action } from '../kit';
import { useCodingProjects, useSeparateProject } from '../queries';
import { Problem } from '../Row';
import { alikePairs, useJoinProjects, type AlikePair } from '../sameProject';
import { useCodingView } from '../view';

/** Asks whether two folders are one project, one question at a time, and can undo the last yes. */
export function AskSameProject() {
  const { projects: chosen } = useCodingView();
  const { data } = useCodingProjects();
  const { error, isPending, join, keepApart } = useJoinProjects();
  const separate = useSeparateProject();
  const [last, setLast] = useState<AlikePair>();
  const box = useRef<HTMLElement>(null);
  if (!data) return null;

  const isJoined =
    last && data.projects.some(({ joined }) => joined.some(({ id }) => id === last.project));
  const pair = alikePairs(data).find(
    ({ other, project }) =>
      chosen.length === 0 || chosen.includes(project) || chosen.includes(other)
  );
  if (!isJoined && !pair) return null;
  const failed = isJoined ? separate.error : error;

  return (
    <section
      ref={box}
      tabIndex={-1}
      aria-label="Folders of one project"
      className="mb-1.5 rounded-[8px] border border-line bg-raised px-2.5 py-2 text-xs leading-[1.5] text-fg-2 outline-none"
    >
      <p role="status" className="m-0 [overflow-wrap:anywhere]">
        {isJoined ? `${last.name} is joined with ${last.otherName}.` : pair!.question}
      </p>
      <div className="mt-1.5 flex flex-wrap gap-1.5">
        {isJoined ? (
          <>
            <Action
              busy={separate.isPending}
              onClick={() =>
                separate.mutate(last.project, { onSuccess: () => box.current?.focus() })
              }
            >
              Undo
            </Action>
            <Action
              onClick={() => {
                setLast(undefined);
                focusPage();
              }}
            >
              Done
            </Action>
          </>
        ) : (
          <>
            <Action
              busy={isPending}
              onClick={() =>
                join(pair!.project, pair!.other, () => {
                  setLast(pair);
                  box.current?.focus();
                })
              }
            >
              Join them
            </Action>
            <Action
              busy={isPending}
              onClick={() => keepApart(pair!.project, pair!.other, focusPage)}
            >
              Keep apart
            </Action>
          </>
        )}
      </div>
      {failed ? <Problem>{failed.message}</Problem> : null}
    </section>
  );
}
