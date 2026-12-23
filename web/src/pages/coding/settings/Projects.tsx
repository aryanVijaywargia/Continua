import { useState } from 'react';
import type { CodingProjectList } from '../../../api/coding';
import { focusPage } from '../focusPage';
import { Action, Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, hintOf, useProjectLook } from '../projectLook';
import { useAnswerProject, useCodingProjects, useSeparateProject } from '../queries';
import { Group, Problem, Row } from '../Row';
import { alikePairs, type AlikePair } from '../sameProject';
import { plural } from '../words';

/** Each project, the folders that the person joined with it, and the way to join and separate. */
export function Projects() {
  const { data, error } = useCodingProjects();
  return (
    <Group title="Projects" note="A project is one folder where an agent worked.">
      {data ? (
        <List list={data} />
      ) : error ? (
        <Problem>Could not load the projects: {error.message}</Problem>
      ) : (
        <Waiting className="h-[180px] !border-0 !bg-soft" />
      )}
    </Group>
  );
}

function List({ list }: { list: CodingProjectList }) {
  const lookOf = useProjectLook();
  const answer = useAnswerProject();
  const separate = useSeparateProject();
  const [done, setDone] = useState('');
  const failed = answer.error ?? separate.error;
  const nameOf = (id: string) =>
    fullName(list.projects.find(({ repository }) => repository.id === id)!.repository);
  // The button goes away with its project or its question, so the page takes the focus.
  const finish = (text: string) => () => {
    setDone(text);
    focusPage();
  };
  const join = (project: string, other: string) => {
    separate.reset();
    answer.mutate(
      { project, other, same: true },
      { onSuccess: finish(`${nameOf(project)} is joined with ${nameOf(other)}.`) }
    );
  };
  const keepApart = ({ name, other, otherName, project }: AlikePair) => {
    separate.reset();
    answer.mutate(
      { project, other, same: false },
      { onSuccess: finish(`${name} and ${otherName} stay two projects.`) }
    );
  };
  const takeOut = (id: string, name: string) => {
    answer.reset();
    separate.mutate(id, { onSuccess: finish(`${name} is a project of its own again.`) });
  };
  if (list.projects.length === 0) {
    return <p className="m-0 text-xs text-fg-3">No project yet.</p>;
  }
  return (
    <>
      <p role="status" className="sr-only">
        {done}
      </p>
      {alikePairs(list).map((pair) => (
        <Row key={pair.project} title={pair.question}>
          <Action main busy={answer.isPending} onClick={() => join(pair.project, pair.other)}>
            Join them
          </Action>
          <Action busy={answer.isPending} onClick={() => keepApart(pair)}>
            Keep apart
          </Action>
        </Row>
      ))}
      {list.projects.map(({ joined, repository, sessions }) => (
        <Row
          key={repository.id}
          title={
            <span className="flex items-center gap-2">
              <ProjectIcon name={repository.name} tint={lookOf(repository.id).tint} />
              <ProjectName name={repository.name} hint={hintOf(repository)} />
            </span>
          }
          more={joined.map((folder) => {
            // Without its path, only the id tells it from another folder of this name.
            const name = folder.path ?? `${folder.name} (${folder.id})`;
            return (
              <div key={folder.id} className="flex min-h-[32px] items-center gap-3 pl-6 text-xs">
                <span className="min-w-0 flex-1 text-fg-3 [overflow-wrap:anywhere]">
                  With <span className="font-mono">{name}</span>
                </span>
                <Action
                  aria-label={`Separate ${name}`}
                  busy={separate.isPending}
                  onClick={() => takeOut(folder.id, name)}
                >
                  Separate
                </Action>
              </div>
            );
          })}
        >
          <span className="text-xs text-fg-3">{plural(sessions, 'session')}</span>
        </Row>
      ))}
      {list.projects.length > 1 ? (
        <JoinTwo
          // Starts anew when two are joined or separated.
          key={list.projects.flatMap(({ joined }) => joined).length}
          projects={list.projects}
          busy={answer.isPending}
          onJoin={join}
        />
      ) : null}
      {failed ? <Problem>{failed.message}</Problem> : null}
    </>
  );
}

/** For two projects that Continua does not know to be one. */
function JoinTwo({
  busy,
  onJoin,
  projects,
}: {
  busy: boolean;
  onJoin: (project: string, other: string) => void;
  /** The last used one first. */
  projects: CodingProjectList['projects'];
}) {
  const [picked, setPicked] = useState<readonly [string, string]>(['', '']);
  const [one, two] = picked;
  const place = (id: string) => projects.findIndex(({ repository }) => repository.id === id);
  const isReady = place(one) !== -1 && place(two) !== -1 && one !== two;
  const select = (label: string, value: string, other: string, onPick: (id: string) => void) => (
    <select
      aria-label={label}
      value={value}
      onChange={(event) => onPick(event.target.value)}
      className="h-8 min-w-0 max-w-[180px] flex-1 truncate rounded-[8px] border border-line-strong bg-raised px-2 text-xs font-medium text-fg max-md:h-10"
    >
      <option value="">Choose a project</option>
      {projects
        .filter(({ repository }) => repository.id !== other)
        .map(({ repository }) => (
          <option key={repository.id} value={repository.id}>
            {fullName(repository)}
          </option>
        ))}
    </select>
  );
  return (
    <Row
      title="Join two projects"
      help="Their sessions count as one project, under the name of the one used last. Your files stay as they are, and you can separate them again."
      more={
        <div className="flex flex-wrap items-center gap-2 pt-1.5">
          {select('First project', one, two, (id) => setPicked([id, two]))}
          {select('Second project', two, one, (id) => setPicked([one, id]))}
          <Action
            busy={busy}
            disabled={!isReady}
            onClick={() => {
              const [last, before] = place(one) < place(two) ? [one, two] : [two, one];
              onJoin(before, last);
            }}
          >
            Join
          </Action>
        </div>
      }
    />
  );
}
