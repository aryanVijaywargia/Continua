import { useState, type CSSProperties, type ReactNode } from 'react';
import { Search } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import { Waiting } from '../kit';
import { fullName, splitProjects, useProjects } from '../projectLook';
import { useScopeName } from '../useScopeName';
import { useCodingView } from '../view';
import { PATHS } from '../words';
import { NotLoaded } from './NotLoaded';
import { ProjectList } from './ProjectList';
import { ProjectPopover } from './ProjectPopover';
import { useKept } from './useKept';

const isIds = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((id) => typeof id === 'string');
const NO_PINS: string[] = [];
/** While nobody knows how many projects there are. */
const MANY_LINES = 10;

/** What every page is about: all projects, one or several of them. */
export function ProjectPicker() {
  const { projects: chosen, setProjects } = useCodingView();
  const { isError, isFetching, projects: known, refetch } = useProjects();
  const scopeName = useScopeName();
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const [pins, setPins] = useKept('continua_coding_pins', isIds, NO_PINS);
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
          <Waiting className="mb-px h-[30px] max-[1103px]:h-10" />
          <Room lines={MANY_LINES} />
        </div>
      );
    }
    return <NotLoaded what="projects" onRetry={() => void refetch()} retrying={isFetching} />;
  }
  if (known.length === 0) return null;

  const isPinned = ({ id }: { id: string }) => pins.includes(id);
  const projects = [...known.filter(isPinned), ...known.filter((project) => !isPinned(project))];
  const picked = projects.filter(({ id }) => chosen.includes(id));
  const name = picked.length === 1 ? fullName(picked[0]) : scopeName;
  const choose = (ids: string[]) => {
    setProjects(ids);
    // The page of one session is about that session, so there the choice would change nothing.
    if (pathname.startsWith(`${PATHS.sessions}/`)) navigate(PATHS.sessions);
  };
  const only = (id?: string) => choose(id === undefined ? [] : [id]);
  /** All of them, one by one, is the same as no filter. */
  const toggle = (id: string) => {
    const next = chosen.includes(id) ? chosen.filter((other) => other !== id) : [...chosen, id];
    choose(known.every((project) => next.includes(project.id)) ? [] : next);
  };
  // Of all projects, so that a choice of them moves nothing.
  const { shown, temporary, unused } = splitProjects(projects, pins);
  const lines = 1 + shown.length + [temporary, unused].filter(({ length }) => length > 0).length;

  return (
    <div role="group" aria-label="Projects">
      <button
        ref={setButton}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={isOpen}
        aria-label={`Projects: ${name}`}
        onClick={() => setIsOpen(true)}
        className="mb-px flex min-h-[30px] w-full items-center justify-between rounded-[6px] px-2 text-left text-xs font-medium text-fg-3 hover:bg-hover hover:text-fg aria-expanded:bg-hover max-[1103px]:min-h-[40px]"
      >
        Projects
        <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
      </button>
      <Room lines={lines}>
        <ProjectList
          chosen={chosen}
          pins={pins}
          projects={projects}
          onOnly={only}
          onToggle={toggle}
        />
      </Room>
      {isOpen && button ? (
        <ProjectPopover
          anchor={button}
          projects={projects}
          chosen={chosen}
          pins={pins}
          onOnly={(id) => {
            only(id);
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
function Room({ children, lines }: { children?: ReactNode; lines: number }) {
  return (
    <div
      data-room=""
      style={{ '--lines': lines } as CSSProperties}
      // A line has 30 or 40 px and one to the next, and a focus ring needs 3 at each end.
      className="-mx-1 overflow-y-auto px-1 py-[3px] [scrollbar-width:thin] max-[1103px]:h-[min(calc(var(--lines)*41px+6px),calc(38*var(--vh)))] min-[1104px]:h-[min(calc(var(--lines)*31px+6px),300px,max(150px,calc(100*var(--vh)-545px)))]"
    >
      {children}
    </div>
  );
}
