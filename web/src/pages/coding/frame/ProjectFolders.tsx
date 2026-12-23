import { useMemo, useState, type ReactNode } from 'react';
import { ChevronRight, ListFilter, Pin } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { CodingLatestSessions } from '../../../api/coding';
import { useLatestSessions } from '../activity';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, isUnused, UNUSED_DAYS, useProjectLook, type Project } from '../projectLook';
import { useCodingView } from '../view';
import { PATHS, plural, problemOf, whenInSentence } from '../words';
import { NotLoaded } from './NotLoaded';
import { RedDot, SessionLink } from './SessionLink';
import { useKept } from './useKept';

const FEW = 3;
/** The most that the server gives. */
const MANY = 10;
const LINE =
  'flex min-h-[28px] items-center gap-[7px] text-[12.5px] text-fg-2 hover:text-fg max-[1103px]:min-h-[40px]';
const SLIM = `${LINE} !pl-8`;
const MORE =
  'min-h-[28px] rounded-[6px] px-2 text-left text-xs text-fg-3 hover:bg-hover hover:text-fg max-[1103px]:min-h-[40px]';
/** Gives its place to the button of the line while the mouse is there. */
const GIVES_WAY =
  '[@media(hover:hover)]:group-hover/line:opacity-0 group-has-[[data-only]:focus-visible]/line:opacity-0';

type Folds = Record<string, boolean>;
const isFolds = (value: unknown): value is Folds =>
  typeof value === 'object' &&
  value !== null &&
  Object.values(value).every((isOpen) => typeof isOpen === 'boolean');
const NO_FOLDS: Folds = {};

/** For all projects, so that another choice of them shows at once. */
function useAnyProject() {
  const { agent, from } = useCodingView().query;
  return useMemo(() => ({ ...(agent ? { agent } : {}), ...(from ? { from } : {}) }), [agent, from]);
}

/** The last sessions of the only chosen project. The button above them has its name. */
export function ProjectSessions({ project }: { project: Project }) {
  const latest = useLatestSessions(useAnyProject(), MANY);
  const now = new Date(latest.dataUpdatedAt || Date.now());
  if (!latest.data) {
    return latest.isError ? (
      <NotLoaded
        what="sessions"
        onRetry={() => void latest.refetch()}
        retrying={latest.isFetching}
      />
    ) : null;
  }
  const own = latest.data.projects.find(({ repository }) => repository.id === project.id);
  if (!own) return <p className="m-0 px-2 py-1 text-xs text-fg-3">No sessions in this time</p>;
  return (
    <>
      <ul aria-label={`Sessions of ${fullName(project)}`} className="m-0 list-none p-0">
        {own.sessions.map((session) => (
          <li key={session.id}>
            <SessionLink session={session} now={now} className={LINE} />
          </li>
        ))}
      </ul>
      {own.total > own.sessions.length ? (
        <Link to={PATHS.sessions} className={`flex items-center ${MORE}`}>
          All {plural(own.total, 'session')}
        </Link>
      ) : null}
    </>
  );
}

/** Each project with its last sessions in the chosen time. */
export function ProjectFolders({
  onOnly,
  pins,
  projects,
}: {
  onOnly: (id: string) => void;
  pins: readonly string[];
  /** In the order of the list. */
  projects: readonly Project[];
}) {
  const { projects: chosen } = useCodingView();
  const [folds, setFolds] = useKept('sessionStorage', 'continua_coding_folds', isFolds, NO_FOLDS);
  const [wide, setWide] = useState<readonly string[]>([]);
  const latest = useLatestSessions(useAnyProject(), wide.length > 0 ? MANY : FEW);
  const now = new Date(latest.dataUpdatedAt || Date.now());

  const listed = projects.filter(({ id }) => chosen.length === 0 || chosen.includes(id));
  const isWanted = ({ id }: Project) => pins.includes(id) || chosen.includes(id);
  // With nothing else to show, they are the list.
  const temporary = listed.every((project) => project.temporary)
    ? []
    : listed.filter((project) => project.temporary && !isWanted(project));
  const unused = listed.filter(
    (project) => !project.temporary && isUnused(project.lastUsed) && !isWanted(project)
  );
  const shown = listed.filter(
    (project) => !temporary.includes(project) && !unused.includes(project)
  );
  // Only the project that was the first one starts open. The next one does not open by itself.
  const [start] = useState((shown[0] ?? listed[0])?.id);

  const folder = (project: Project) => {
    const { id } = project;
    const isOpen = folds[id] ?? (id === start || chosen.includes(id));
    const isWide = wide.includes(id);
    return (
      <Folder
        key={id}
        project={project}
        pinned={pins.includes(id)}
        now={now}
        // `null` for no session in the chosen time, and nothing while nobody knows.
        latest={
          latest.data &&
          (latest.data.projects.find(({ repository }) => repository.id === id) ?? null)
        }
        waiting={latest.isPending}
        isOpen={isOpen}
        onOpen={() => setFolds({ ...folds, [id]: !isOpen })}
        onOnly={() => onOnly(id)}
        isWide={isWide}
        onWide={() => setWide(isWide ? wide.filter((other) => other !== id) : [...wide, id])}
      />
    );
  };

  return (
    <>
      {latest.isError && !latest.data ? (
        <NotLoaded
          what="sessions"
          onRetry={() => void latest.refetch()}
          retrying={latest.isFetching}
        />
      ) : null}
      <ul className="m-0 flex list-none flex-col gap-1 p-0">{shown.map(folder)}</ul>
      {unused.length > 0 ? (
        <Aside label={`${unused.length} not used for ${UNUSED_DAYS} days`}>
          {unused.map(folder)}
        </Aside>
      ) : null}
      {temporary.length > 0 ? (
        <Aside label={plural(temporary.length, 'temporary folder')}>{temporary.map(folder)}</Aside>
      ) : null}
    </>
  );
}

const Chevron = ({ isOpen }: { isOpen: boolean }) => (
  <ChevronRight
    aria-hidden="true"
    className={`h-3 w-3 shrink-0 text-fg-3 transition-transform ${isOpen ? 'rotate-90' : ''}`}
  />
);

/** Projects that few people look for, behind one line. */
function Aside({ children, label }: { children: ReactNode; label: string }) {
  const [isOpen, setIsOpen] = useState(false);
  return (
    <>
      <button
        type="button"
        aria-expanded={isOpen}
        onClick={() => setIsOpen(!isOpen)}
        className={`mt-1 flex w-full items-center justify-between ${MORE}`}
      >
        {label}
        <Chevron isOpen={isOpen} />
      </button>
      {isOpen ? <ul className="m-0 mt-1 flex list-none flex-col gap-1 p-0">{children}</ul> : null}
    </>
  );
}

function Folder({
  isOpen,
  isWide,
  latest,
  now,
  onOnly,
  onOpen,
  onWide,
  pinned,
  project,
  waiting,
}: {
  isOpen: boolean;
  isWide: boolean;
  latest: CodingLatestSessions['projects'][number] | null | undefined;
  now: Date;
  onOnly: () => void;
  onOpen: () => void;
  onWide: () => void;
  pinned: boolean;
  project: Project;
  waiting: boolean;
}) {
  const { tint } = useProjectLook()(project.id);
  const { hint, lastUsed, name, path } = project;
  const sessions = latest?.sessions ?? [];
  const total = latest?.total ?? 0;
  const onlyLabel = `Show only ${fullName(project)}`;

  return (
    <li>
      <div className="group/line relative flex items-center rounded-[6px] hover:bg-hover">
        <button
          type="button"
          aria-expanded={isOpen}
          title={`${path ? `${path}\n` : ''}Last used ${whenInSentence(lastUsed)}`}
          onClick={onOpen}
          className="flex min-h-[32px] min-w-0 flex-1 items-center gap-2 rounded-[6px] px-2 text-left font-medium text-fg max-[1103px]:min-h-[40px]"
        >
          <ProjectIcon name={name} tint={tint} />
          <ProjectName name={name} hint={hint} />
          <span className="flex-1" />
          {pinned ? (
            <Pin
              role="img"
              aria-label="pinned"
              className={`h-[11px] w-[11px] shrink-0 text-fg-3 ${GIVES_WAY}`}
            />
          ) : null}
          {!isOpen && sessions[0] && problemOf(sessions[0]) ? (
            <RedDot label="the last session had a problem" className={GIVES_WAY} />
          ) : null}
          {!isOpen && total > 0 ? (
            <span className={`shrink-0 text-xs font-normal tabular-nums text-fg-3 ${GIVES_WAY}`}>
              {total.toLocaleString('en-US')}
              <span className="sr-only"> {total === 1 ? 'session' : 'sessions'}</span>
            </span>
          ) : null}
          <Chevron isOpen={isOpen} />
        </button>
        <button
          type="button"
          data-only=""
          aria-label={onlyLabel}
          title={onlyLabel}
          onClick={onOnly}
          className="inline-flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 hover:bg-sel hover:text-fg max-[1103px]:h-10 max-[1103px]:w-10 [@media(hover:hover)]:absolute [@media(hover:hover)]:right-6 [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:focus-visible:opacity-100 [@media(hover:hover)]:group-hover/line:opacity-100"
        >
          <ListFilter aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>
      {isOpen && waiting ? (
        <div aria-hidden="true" className="h-[84px] max-[1103px]:h-[120px]" />
      ) : null}
      {isOpen && latest === null ? (
        <p className="m-0 pb-1.5 pl-8 pt-1 text-xs text-fg-3">No sessions in this time</p>
      ) : null}
      {isOpen && latest ? (
        <>
          <ul aria-label={`Sessions of ${fullName(project)}`} className="m-0 list-none p-0">
            {sessions.slice(0, isWide ? MANY : FEW).map((session) => (
              <li key={session.id}>
                <SessionLink session={session} now={now} className={SLIM} />
              </li>
            ))}
          </ul>
          {total > FEW ? (
            <div className="flex items-center justify-between pl-6">
              {isWide && total > MANY ? (
                <Link
                  to={PATHS.sessions}
                  onClick={onOnly}
                  className={`inline-flex items-center ${MORE}`}
                >
                  All {plural(total, 'session')}
                </Link>
              ) : null}
              <button type="button" aria-expanded={isWide} onClick={onWide} className={MORE}>
                {isWide ? 'Show less' : `Show ${Math.min(MANY, total) - FEW} more`}
              </button>
            </div>
          ) : null}
        </>
      ) : null}
    </li>
  );
}
