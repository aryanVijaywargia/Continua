import { useRef, useState } from 'react';
import { ChevronsUpDown, Folder } from 'lucide-react';
import { useLocation, useNavigate } from 'react-router-dom';
import { focusPage } from '../focusPage';
import { Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, useProjectLook, useProjects } from '../projectLook';
import { useScopeName } from '../useScopeName';
import { useCodingView } from '../view';
import { PATHS } from '../words';
import { NotLoaded } from './NotLoaded';
import { ProjectPopover } from './ProjectPopover';
import { useKept } from './useKept';

const isIds = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((id) => typeof id === 'string');
const NO_PINS: string[] = [];
const keyOf = (ids: readonly string[]) => [...ids].sort().join();
/** The icons of more projects than this say nothing. */
const ICONS = 3;

/** What every page is about: a button that says it, and opens the list of projects. */
export function ProjectPicker() {
  const { projects: chosen, setProjects } = useCodingView();
  const { isError, isFetching, projects: known, refetch } = useProjects();
  const scopeName = useScopeName();
  const lookOf = useProjectLook();
  const { pathname } = useLocation();
  const navigate = useNavigate();
  const [pins, setPins] = useKept('continua_coding_pins', isIds, NO_PINS);
  const [isOpen, setIsOpen] = useState(false);
  const [button, setButton] = useState<HTMLButtonElement | null>(null);
  /** What was chosen when the list opened, and what is now. */
  const choice = useRef({ before: '', now: '' });

  if (!known) {
    if (!isError) return <Waiting className="h-[34px] max-[1103px]:h-10" />;
    return <NotLoaded what="projects" onRetry={() => void refetch()} retrying={isFetching} />;
  }
  if (known.length === 0) return null;

  const isPinned = ({ id }: { id: string }) => pins.includes(id);
  const projects = [...known.filter(isPinned), ...known.filter((project) => !isPinned(project))];
  const picked = projects.filter(({ id }) => chosen.includes(id));
  const [only] = picked;
  const choose = (ids: string[]) => {
    choice.current.now = keyOf(ids);
    setProjects(ids);
  };
  /** All of them, one by one, is the same as no filter. */
  const toggle = (id: string) => {
    const next = chosen.includes(id) ? chosen.filter((other) => other !== id) : [...chosen, id];
    choose(known.every((project) => next.includes(project.id)) ? [] : next);
  };
  const close = (backToButton: boolean) => {
    setIsOpen(false);
    const { before, now } = choice.current;
    // The focus that leaves the list below closes it once more.
    choice.current.before = now;
    if (now !== before && pathname.startsWith(`${PATHS.sessions}/`)) {
      // The page of one session is about that session, so there the choice would change nothing.
      navigate(PATHS.sessions);
      focusPage();
    } else if (backToButton) button?.focus();
  };

  return (
    <div role="group" aria-label="Projects">
      <button
        ref={setButton}
        type="button"
        aria-haspopup="dialog"
        aria-expanded={isOpen}
        aria-label={`Projects: ${picked.length === 1 ? fullName(only) : scopeName}`}
        onClick={() => {
          choice.current = { before: keyOf(chosen), now: keyOf(chosen) };
          setIsOpen(true);
        }}
        className="flex min-h-[34px] w-full items-center gap-[9px] rounded-[6px] border border-line bg-raised px-[7px] text-left text-[13px] font-medium text-fg hover:bg-hover aria-expanded:bg-hover max-[1103px]:min-h-[40px]"
      >
        {picked.length === 0 ? (
          <Folder aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
        ) : (
          <span className="flex shrink-0">
            {picked.slice(0, ICONS).map(({ id, name }) => (
              <span
                key={id}
                className="flex rounded-[25%] bg-raised [&+&]:-ml-0.5 [&+&]:ring-2 [&+&]:ring-raised"
              >
                <ProjectIcon name={name} tint={lookOf(id).tint} />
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
      {isOpen && button ? (
        <ProjectPopover
          anchor={button}
          projects={projects}
          chosen={chosen}
          pins={pins}
          onOnly={(id) => {
            choose(id === undefined ? [] : [id]);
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
