import { useState, type CSSProperties, type ReactNode } from 'react';
import { ChevronsUpDown, Folder, List, ListTree, X } from 'lucide-react';
import { Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, isUnused, useProjectLook, useProjects } from '../projectLook';
import { useScopeName } from '../useScopeName';
import { useCodingView } from '../view';
import { LatestSessions } from './LatestSessions';
import { NotLoaded } from './NotLoaded';
import { ProjectFolders, ProjectSessions } from './ProjectFolders';
import { ProjectPopover } from './ProjectPopover';
import { useKept } from './useKept';

type Layout = 'projects' | 'latest';
const isLayout = (value: unknown): value is Layout => value === 'projects' || value === 'latest';
const isIds = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((id) => typeof id === 'string');
const NO_PINS: string[] = [];
/** The icons of more projects than this say nothing. */
const ICONS = 3;
/** The height of a project, and of the sessions below an open one. */
const LINE = 36;
const SESSIONS = 118;
const LEAST = 180;
const MOST = 300;
const SMALL =
  'inline-flex h-[30px] w-[30px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 hover:bg-hover hover:text-fg max-[1103px]:h-10 max-[1103px]:w-10';

/** What every page is about: a button that chooses the projects, and their last sessions. */
export function ProjectPicker() {
  const { projects: chosen, setProjects } = useCodingView();
  const { isError, isFetching, projects: known, refetch } = useProjects();
  const scopeName = useScopeName();
  const lookOf = useProjectLook();
  const [layout, setLayout] = useKept('localStorage', 'continua_coding_list', isLayout, 'projects');
  const [pins, setPins] = useKept('localStorage', 'continua_coding_pins', isIds, NO_PINS);
  const [isOpen, setIsOpen] = useState(false);
  const [button, setButton] = useState<HTMLButtonElement | null>(null);
  const close = (backToButton: boolean) => {
    setIsOpen(false);
    if (backToButton) button?.focus();
  };

  if (!known) {
    if (!isError) {
      return (
        <div>
          <Waiting className="mb-1.5 h-[30px] max-[1103px]:h-10" />
          <Room height={MOST} />
        </div>
      );
    }
    return <NotLoaded what="projects" onRetry={() => void refetch()} retrying={isFetching} />;
  }
  if (known.length === 0) return null;

  const isPinned = ({ id }: { id: string }) => pins.includes(id);
  const projects = [...known.filter(isPinned), ...known.filter((project) => !isPinned(project))];
  const picked = projects.filter(({ id }) => chosen.includes(id));
  const [only] = picked;
  const name = picked.length === 1 ? fullName(only) : scopeName;
  /** All of them, one by one, is the same as no filter. */
  const toggle = (id: string) => {
    const next = chosen.includes(id) ? chosen.filter((other) => other !== id) : [...chosen, id];
    setProjects(known.every((project) => next.includes(project.id)) ? [] : next);
  };
  const other = layout === 'projects' ? 'latest' : 'projects';
  // Of all projects, so that a choice of them moves nothing either.
  const aside = known.filter(
    (project) => !isPinned(project) && (project.temporary || isUnused(project.lastUsed))
  );
  const groups = new Set(aside.map(({ temporary }) => temporary ?? false)).size;
  const height = (known.length - aside.length + groups) * LINE + SESSIONS;
  const showOnly = (ids: string[]) => {
    setProjects(ids);
    // What was clicked is gone then.
    button?.focus();
  };
  const switchLabel = layout === 'projects' ? 'Show the latest sessions' : 'Group by project';

  return (
    <div role="group" aria-label="Projects">
      <div className="mb-1.5 flex items-center gap-0.5">
        <button
          ref={setButton}
          type="button"
          aria-haspopup="dialog"
          aria-expanded={isOpen}
          aria-label={`Projects: ${name}`}
          onClick={() => setIsOpen(true)}
          className="flex min-h-[30px] min-w-0 flex-1 items-center gap-[9px] rounded-[6px] border border-line bg-raised px-[7px] text-left font-medium text-fg hover:bg-hover aria-expanded:bg-hover max-[1103px]:min-h-[40px]"
        >
          {picked.length === 0 ? (
            <Folder aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
          ) : (
            <span className="flex shrink-0">
              {picked.slice(0, ICONS).map(({ id, name: ofIcon }) => (
                <span
                  key={id}
                  className="flex rounded-[25%] bg-raised [&+&]:-ml-0.5 [&+&]:ring-2 [&+&]:ring-raised"
                >
                  <ProjectIcon name={ofIcon} tint={lookOf(id).tint} />
                </span>
              ))}
            </span>
          )}
          {picked.length === 1 ? (
            <ProjectName name={only.name} hint={only.hint} />
          ) : (
            <span className="truncate">{scopeName}</span>
          )}
          <ChevronsUpDown aria-hidden="true" className="ml-auto h-3.5 w-3.5 shrink-0 text-fg-3" />
        </button>
        {picked.length === 1 ? (
          <button
            type="button"
            aria-label="Show all projects"
            title="Show all projects"
            onClick={() => showOnly([])}
            className={SMALL}
          >
            <X aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
          </button>
        ) : (
          <button
            type="button"
            aria-label={switchLabel}
            title={switchLabel}
            onClick={() => setLayout(other)}
            className={SMALL}
          >
            {layout === 'projects' ? (
              <ListTree aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
            ) : (
              <List aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
            )}
          </button>
        )}
      </div>
      <Room height={height}>
        {picked.length === 1 ? (
          <ProjectSessions project={only} />
        ) : layout === 'projects' ? (
          <ProjectFolders projects={projects} pins={pins} onOnly={(id) => showOnly([id])} />
        ) : (
          <LatestSessions />
        )}
      </Room>
      {isOpen && button ? (
        <ProjectPopover
          anchor={button}
          projects={projects}
          chosen={chosen}
          pins={pins}
          onOnly={(id) => {
            setProjects(id === undefined ? [] : [id]);
            close(true);
          }}
          onToggle={toggle}
          onPin={(id) =>
            setPins(pins.includes(id) ? pins.filter((other) => other !== id) : [...pins, id])
          }
          onClose={close}
        />
      ) : null}
    </div>
  );
}

/** The room for the list. It keeps its height, so that the menu below it never moves. */
function Room({ children, height }: { children?: ReactNode; height: number }) {
  return (
    <div
      style={{ '--need': `${Math.min(MOST, Math.max(LEAST, height))}px` } as CSSProperties}
      className="-mx-1 overflow-y-auto px-1 [scrollbar-width:thin] max-[1103px]:max-h-[calc(38*var(--vh))] min-[1104px]:h-[min(var(--need),max(150px,calc(100*var(--vh)-545px)))]"
    >
      {children}
    </div>
  );
}
