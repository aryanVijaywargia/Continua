import { useLayoutEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react';
import { ChevronRight, Folder, Pin, Plus, X } from 'lucide-react';
import { zoomOf } from '../../../utils/zoomOf';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, splitProjects, UNUSED_DAYS, useProjectLook, type Project } from '../projectLook';
import { plural } from '../words';

const LIST = 'm-0 flex list-none flex-col gap-px p-0';
const ROW =
  'group/line relative flex items-center rounded-[6px] text-fg-2 hover:bg-hover has-[[aria-pressed=true]]:bg-sel has-[[aria-pressed=true]]:text-fg';
const MAIN =
  'flex min-h-[30px] min-w-0 flex-1 select-none items-center gap-[9px] rounded-[6px] px-2 text-left text-[13px] aria-pressed:font-medium max-[1103px]:min-h-[40px]';
/** Shows on its line. Without a mouse it always shows. */
const ADD =
  'inline-flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 hover:bg-hover hover:text-fg max-[1103px]:h-10 max-[1103px]:w-10 [@media(hover:hover)]:absolute [@media(hover:hover)]:right-0.5 [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:focus-visible:opacity-100 [@media(hover:hover)]:group-hover/line:opacity-100';
/** Gives its place to the button of the line while that shows. */
const GIVES_WAY =
  '[@media(hover:hover)]:group-hover/line:opacity-0 group-has-[[data-add]:focus-visible]/line:opacity-0';

/** So that the button of the line covers no long name. */
const MAKES_ROOM =
  '[@media(hover:hover)]:group-hover/line:pr-8 group-has-[[data-add]:focus-visible]/line:pr-8';

/** Each project on one line. A click shows only that one, on every page. */
export function ProjectList({
  chosen,
  onOnly,
  onToggle,
  pins,
  projects,
}: {
  chosen: readonly string[];
  /** Without an id: all projects. */
  onOnly: (id?: string) => void;
  onToggle: (id: string) => void;
  pins: readonly string[];
  /** In the order of the list. */
  projects: readonly Project[];
}) {
  const { shown, temporary, unused } = splitProjects(projects, pins);
  const list = useRef<HTMLUListElement>(null);
  const before = useRef<readonly string[]>([]);
  // What was chosen somewhere else can be outside of the part that shows.
  useLayoutEffect(() => {
    const added = chosen.filter((id) => !before.current.includes(id)).at(-1);
    before.current = chosen;
    const lines = list.current?.parentElement?.querySelectorAll<HTMLElement>('[data-project]');
    const line = [...(lines ?? [])].find(({ dataset }) => dataset.project === added);
    if (line) bringIntoView(line);
  }, [chosen]);

  const line = (project: Project) => (
    <Line
      key={project.id}
      project={project}
      isOn={chosen.includes(project.id)}
      isPinned={pins.includes(project.id)}
      onPick={(event) => (event.shiftKey ? onToggle(project.id) : onOnly(project.id))}
      onToggle={() => onToggle(project.id)}
    />
  );
  const aside = (label: string, own: readonly Project[]) =>
    own.length > 0 ? (
      <Aside label={label} chosen={own.filter(({ id }) => chosen.includes(id)).map(line)}>
        {own.map(line)}
      </Aside>
    ) : null;

  return (
    <>
      <ul ref={list} className={LIST}>
        <li className={ROW}>
          <button
            type="button"
            aria-pressed={chosen.length === 0}
            onClick={() => onOnly()}
            className={MAIN}
          >
            <Folder aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
            All projects
          </button>
        </li>
        {shown.map(line)}
      </ul>
      {aside(`${unused.length} not used for ${UNUSED_DAYS} days`, unused)}
      {aside(plural(temporary.length, 'temporary folder'), temporary)}
    </>
  );
}

/** Projects behind one line. The chosen ones of them always show. */
function Aside({
  children,
  chosen,
  label,
}: {
  children: ReactNode;
  chosen: readonly ReactNode[];
  label: string;
}) {
  const [isOpen, setIsOpen] = useState(false);
  const part = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (isOpen && part.current) bringIntoView(part.current);
  }, [isOpen]);
  const fold = useRef<HTMLButtonElement>(null);
  const wasUsed = useRef(false);
  // A line that is left out goes away with its button, so the line above it takes the focus.
  useLayoutEffect(() => {
    if (wasUsed.current && document.activeElement === document.body) fold.current?.focus();
    wasUsed.current = false;
  }, [chosen.length]);
  return (
    <div ref={part} className="pt-px">
      <button
        ref={fold}
        type="button"
        aria-expanded={isOpen}
        onClick={() => setIsOpen(!isOpen)}
        className="flex min-h-[30px] w-full items-center justify-between rounded-[6px] px-2 text-left text-xs text-fg-3 hover:bg-hover hover:text-fg max-[1103px]:min-h-[40px]"
      >
        {label}
        <ChevronRight
          aria-hidden="true"
          className={`h-3 w-3 shrink-0 transition-transform ${isOpen ? 'rotate-90' : ''}`}
        />
      </button>
      {isOpen || chosen.length > 0 ? (
        <ul onClickCapture={() => (wasUsed.current = true)} className={`${LIST} pt-px`}>
          {isOpen ? children : chosen}
        </ul>
      ) : null}
    </div>
  );
}

function Line({
  isOn,
  isPinned,
  onPick,
  onToggle,
  project,
}: {
  isOn: boolean;
  isPinned: boolean;
  onPick: (event: MouseEvent) => void;
  onToggle: () => void;
  project: Project;
}) {
  const { tint } = useProjectLook()(project.id);
  const { hadProblem, hint, name } = project;
  const Sign = isOn ? X : Plus;
  return (
    <li data-project={project.id} className={ROW}>
      <button
        type="button"
        aria-pressed={isOn}
        onClick={onPick}
        className={`${MAIN} ${MAKES_ROOM}`}
      >
        <span className="relative flex shrink-0">
          <ProjectIcon name={name} tint={tint} />
          {hadProblem ? (
            <span
              aria-hidden="true"
              className="absolute -right-[3px] -top-[3px] h-[7px] w-[7px] rounded-full bg-alarm ring-2 ring-rail"
            />
          ) : null}
        </span>
        <ProjectName name={name} hint={hint} />
        {hadProblem ? <span className="sr-only">, the last session had a problem</span> : null}
        {isPinned ? (
          <Pin
            role="img"
            aria-label="pinned"
            className={`ml-auto h-[11px] w-[11px] shrink-0 text-fg-3 ${GIVES_WAY}`}
          />
        ) : null}
      </button>
      <button
        type="button"
        data-add=""
        aria-label={`${isOn ? 'Leave out' : 'Also show'} ${fullName(project)}`}
        onClick={onToggle}
        className={ADD}
      >
        <Sign aria-hidden="true" className="h-3.5 w-3.5" />
      </button>
    </li>
  );
}

/** The room that the focus ring of a line needs. */
const RING = 3;

/** Scrolls only the list, and never the page around it. */
function bringIntoView(element: Element) {
  const room = element.closest('[data-room]');
  if (!room) return;
  const own = element.getBoundingClientRect();
  const view = room.getBoundingClientRect();
  const zoom = zoomOf(room);
  const above = own.top - view.top - RING * zoom;
  const below = own.bottom - view.bottom + RING * zoom;
  // Of what is higher than the list, the start.
  const by = above < 0 ? above : Math.max(0, Math.min(above, below));
  room.scrollTop += by / zoom;
}
