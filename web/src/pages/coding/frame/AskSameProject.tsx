import { useRef, useState } from 'react';
import { focusPage } from '../focusPage';
import { Action } from '../kit';
import { useAnswerProject, useCodingProjects, useSeparateProject } from '../queries';
import { Problem } from '../Row';
import { alikePairs, type AlikePair } from '../sameProject';
import { useCodingView } from '../view';

const LABEL = 'Folders of one project';
const TEXT = 'm-0 leading-[1.5] text-fg-2 [overflow-wrap:anywhere]';
const BUTTONS = 'mt-1.5 flex flex-wrap gap-1.5';
const BOX = 'mb-1.5 rounded-[8px] border border-line bg-raised px-2.5 py-2 text-xs outline-none';

/** Asks whether two folders are one project, one question at a time, and can undo the last yes. */
export function AskSameProject() {
  const { projects: chosen, setProjects } = useCodingView();
  const { data } = useCodingProjects();
  const answer = useAnswerProject();
  const separate = useSeparateProject();
  /** The last yes, with the projects that were chosen before it. */
  const [last, setLast] = useState<AlikePair & { chosen: readonly string[] }>();
  const box = useRef<HTMLElement>(null);
  if (!data) return null;

  const isJoined =
    last &&
    data.projects.some(
      ({ joined, repository }) =>
        repository.id === last.other && joined.some(({ id }) => id === last.project)
    );
  const pair = alikePairs(data).find(
    ({ other, project }) =>
      chosen.length === 0 || chosen.includes(project) || chosen.includes(other)
  );
  const focusBox = () => box.current?.focus();

  if (isJoined) {
    const undo = () =>
      separate.mutate(last.project, {
        onSuccess: () => {
          if (last.chosen.includes(last.project)) setProjects(last.chosen);
          focusBox();
        },
      });
    return (
      <section ref={box} tabIndex={-1} aria-label={LABEL} className={BOX}>
        <p role="status" className={TEXT}>
          {last.name} is joined with {last.otherName}.
        </p>
        <div className={BUTTONS}>
          <Action busy={separate.isPending} onClick={undo}>
            Undo
          </Action>
          <Action
            onClick={() => {
              setLast(undefined);
              separate.reset();
              focusPage();
            }}
          >
            Done
          </Action>
        </div>
        {separate.error ? <Problem>{separate.error.message}</Problem> : null}
      </section>
    );
  }
  if (!pair) return null;
  const { other, project, question } = pair;
  const failed = answer.variables?.project === project ? answer.error : null;
  return (
    <section ref={box} tabIndex={-1} aria-label={LABEL} className={BOX}>
      <p role="status" className={TEXT}>
        {question}
      </p>
      <div className={BUTTONS}>
        <Action
          busy={answer.isPending}
          onClick={() => {
            // Before the answer, so that the new list shows this in the place of the question.
            setLast({ ...pair, chosen });
            separate.reset();
            answer.mutate({ project, other, same: true }, { onSuccess: focusBox });
          }}
        >
          Join them
        </Action>
        <Action
          busy={answer.isPending}
          onClick={() => answer.mutate({ project, other, same: false }, { onSuccess: focusPage })}
        >
          Keep apart
        </Action>
      </div>
      {failed ? <Problem>{failed.message}</Problem> : null}
    </section>
  );
}
