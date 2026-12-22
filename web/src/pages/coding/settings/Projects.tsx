import { useState } from 'react';
import type { CodingProjectList } from '../../../api/coding';
import { Action, Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, hintOf, useProjectLook } from '../projectLook';
import { useCodingProjects, useSeparateProject } from '../queries';
import { Group, Problem, Row } from '../Row';
import { alikePairs, useJoinProjects } from '../sameProject';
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
  const separate = useSeparateProject();
  const { error, isPending, join, keepApart } = useJoinProjects();
  const failed = error ?? separate.error;
  if (list.projects.length === 0) {
    return <p className="m-0 text-xs text-fg-3">No project yet.</p>;
  }
  return (
    <>
      {alikePairs(list).map(({ other, project, question }) => (
        <Row key={project} title={question}>
          <Action main busy={isPending} onClick={() => join(project, other)}>
            Join them
          </Action>
          <Action busy={isPending} onClick={() => keepApart(project, other)}>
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
            const name = folder.path ?? fullName(folder);
            return (
              <div key={folder.id} className="flex min-h-[32px] items-center gap-3 pl-6 text-xs">
                <span className="min-w-0 flex-1 text-fg-3 [overflow-wrap:anywhere]">
                  With <span className="font-mono">{name}</span>
                </span>
                <Action
                  aria-label={`Separate ${name}`}
                  busy={separate.isPending}
                  onClick={() => separate.mutate(folder.id)}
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
        <JoinTwo projects={list.projects} busy={isPending} onJoin={join} />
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
  onJoin: ReturnType<typeof useJoinProjects>['join'];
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
              onJoin(before, last, () => setPicked(['', '']));
            }}
          >
            Join
          </Action>
        </div>
      }
    />
  );
}
