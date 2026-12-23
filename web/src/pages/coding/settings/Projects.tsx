import { useState } from 'react';
import type { CodingProjectList } from '../../../api/coding';
import { focusPage } from '../focusPage';
import { Action, QUIET_ACTION, Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, hintOf, useProjectLook } from '../projectLook';
import { useAnswerProject, useCodingProjects, useSeparateProject } from '../queries';
import { Fold, Group, Problem, Row } from '../Row';
import { SearchBox } from '../SearchBox';
import { plural } from '../words';

/** Each project with its other folders, and the way to join and separate them. */
export function Projects() {
  const { data, error } = useCodingProjects();
  return (
    <Group title="Projects" note="Folders of one repository are one project.">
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

/** How many projects show at first, and how many more with each click. */
const PROJECTS = 8;
const MORE = 20;

type Entry = CodingProjectList['projects'][number];
const folderName = (folder: Entry['joined'][number]) => folder.path ?? fullName(folder);

function List({ list }: { list: CodingProjectList }) {
  const answer = useAnswerProject();
  const separate = useSeparateProject();
  const [done, setDone] = useState('');
  const failed = answer.error ?? separate.error;
  const busy = answer.isPending || separate.isPending;
  const nameOf = (id: string) =>
    fullName(list.projects.find(({ repository }) => repository.id === id)!.repository);
  // The button goes away with its project, so the page takes the focus.
  const finish = (text: string) => {
    setDone(text);
    focusPage();
  };
  const join = (project: string, other: string) => {
    const text = `${nameOf(project)} is joined with ${nameOf(other)}.`;
    separate.reset();
    answer.mutate({ project, other, same: true }, { onSuccess: () => finish(text) });
  };
  const takeOut = (id: string, name: string) => {
    answer.reset();
    separate.mutate(id, { onSuccess: () => finish(`${name} is a project of its own again.`) });
  };
  if (list.projects.length === 0) {
    return <p className="m-0 text-xs text-fg-3">No project yet.</p>;
  }
  return (
    <>
      <p role="status" className="sr-only">
        {done}
      </p>
      <ProjectRows busy={busy} onSeparate={takeOut} projects={list.projects} />
      {list.projects.length > 1 ? (
        <JoinTwo
          // Starts anew when two are joined or separated.
          key={list.projects.flatMap(({ joined }) => joined).length}
          projects={list.projects}
          busy={busy}
          onJoin={join}
        />
      ) : null}
      {failed ? <Problem>{failed.message}</Problem> : null}
    </>
  );
}

function ProjectRows({
  busy,
  onSeparate,
  projects,
}: {
  busy: boolean;
  onSeparate: (id: string, name: string) => void;
  /** The last used one first. */
  projects: readonly Entry[];
}) {
  const lookOf = useProjectLook();
  const [search, setSearch] = useState('');
  const [shown, setShown] = useState(PROJECTS);
  const wanted = search.toLowerCase();
  const found = projects.filter(({ joined, repository }) =>
    [fullName(repository), repository.path, ...joined.map(folderName)].some((part) =>
      part?.toLowerCase().includes(wanted)
    )
  );
  // Those with something to undo come first.
  const ordered = [
    ...found.filter(({ joined }) => joined.length > 0),
    ...found.filter(({ joined }) => joined.length === 0),
  ];
  return (
    <div className="border-t border-line first:border-t-0">
      {projects.length > PROJECTS || search ? (
        <div className="pt-2.5">
          <SearchBox
            label="Search projects"
            placeholder={`Search ${projects.length} projects`}
            value={search}
            onChange={(text) => {
              setSearch(text);
              setShown(PROJECTS);
            }}
          />
        </div>
      ) : null}
      {found.length === 0 ? (
        <p className="m-0 py-2.5 text-xs text-fg-3">No project matches “{search}”.</p>
      ) : null}
      {ordered.slice(0, shown).map(({ joined, repository, sessions }) => (
        <Row
          key={repository.id}
          title={
            <span className="flex items-center gap-2">
              <ProjectIcon name={repository.name} tint={lookOf(repository.id).tint} />
              <ProjectName name={repository.name} hint={hintOf(repository)} />
            </span>
          }
          more={joined.map((folder) => {
            const name = folderName(folder);
            return (
              <div key={folder.id} className="flex min-h-[32px] items-center gap-3 pl-6 text-xs">
                <span className="min-w-0 flex-1 text-fg-3 [overflow-wrap:anywhere]">
                  With <span className="font-mono">{name}</span>
                </span>
                <Action
                  aria-label={`Separate ${name}`}
                  busy={busy}
                  onClick={() => onSeparate(folder.id, name)}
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
      <ShowMore
        left={ordered.length - shown}
        onMore={() => setShown(shown + MORE)}
        what="more project"
      />
    </div>
  );
}

function ShowMore({ left, onMore, what }: { left: number; onMore: () => void; what: string }) {
  if (left <= 0) return null;
  return (
    <div className="border-t border-line py-1">
      <button
        type="button"
        onClick={() => {
          onMore();
          if (left <= MORE) focusPage();
        }}
        className={`-ml-2 ${QUIET_ACTION}`}
      >
        {left > MORE ? `Show ${MORE} of ${plural(left, what)}` : `Show ${plural(left, what)}`}
      </button>
    </div>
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
    <div className="border-t border-line pt-1.5">
      <Fold summary="Join two projects">
        <p className="m-0 mb-2 max-w-[76ch] text-fg-3">
          Their sessions count as one project, under the name of the one used last. Your files stay
          as they are, and you can separate them again.
        </p>
        <div className="flex flex-wrap items-center gap-2">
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
      </Fold>
    </div>
  );
}
