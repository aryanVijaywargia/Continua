import { useState } from 'react';
import { ChevronsUpDown, Folder, List, ListTree } from 'lucide-react';
import { Waiting } from '../kit';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, useProjectLook, useProjects } from '../projectLook';
import { useScopeName } from '../useScopeName';
import { useCodingView } from '../view';
import { AskSameProject } from './AskSameProject';
import { LatestSessions } from './LatestSessions';
import { NotLoaded } from './NotLoaded';
import { ProjectFolders } from './ProjectFolders';
import { ProjectPopover } from './ProjectPopover';
import { useKept } from './useKept';

type Layout = 'projects' | 'latest';
const isLayout = (value: unknown): value is Layout => value === 'projects' || value === 'latest';
const isIds = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((id) => typeof id === 'string');
const NO_PINS: string[] = [];
/** The icons of more projects than this say nothing. */
const ICONS = 3;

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
    if (!isError) return <Waiting className="h-[30px] max-[919px]:h-10" />;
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
          className="flex min-h-[30px] min-w-0 flex-1 items-center gap-[9px] rounded-[6px] border border-line bg-raised px-[7px] text-left font-medium text-fg hover:bg-hover aria-expanded:bg-hover max-[919px]:min-h-[40px]"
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
        <button
          type="button"
          aria-label={switchLabel}
          title={switchLabel}
          onClick={() => setLayout(other)}
          className="inline-flex h-[30px] w-[30px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 hover:bg-hover hover:text-fg max-[919px]:h-10 max-[919px]:w-10"
        >
          {layout === 'projects' ? (
            <ListTree aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
          ) : (
            <List aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
          )}
        </button>
      </div>
      <AskSameProject />
      {layout === 'projects' ? (
        <ProjectFolders projects={projects} pins={pins} />
      ) : (
        <LatestSessions />
      )}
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
