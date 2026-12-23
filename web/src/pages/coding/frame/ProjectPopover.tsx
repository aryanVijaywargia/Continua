import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { Check, Folder, Pin, Plus, Search, X } from 'lucide-react';
import { ProjectIcon, ProjectName } from '../ProjectIcon';
import { fullName, isUnused, useProjectLook, type Project } from '../projectLook';
import { plural, shortAge } from '../words';

/** The popover goes up over its button rather than have less room than this. */
const ROOM = 360;
const EDGE = 12;
const ROW =
  'flex items-center rounded-[6px] pr-[3px] hover:bg-hover focus-within:bg-hover group/row';
/** The first line is what Enter takes while the person types. */
const FIRST = 'group-has-[input:focus]/pop:first:bg-hover';
const MAIN =
  'flex min-h-[32px] min-w-0 flex-1 select-none items-center gap-2.5 rounded-[6px] px-2 text-left text-fg max-md:min-h-[40px]';
/** Shows on its line. Without a mouse it always shows. */
const SMALL =
  'inline-flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 opacity-0 hover:bg-sel hover:text-fg group-hover/row:opacity-100 group-focus-within/row:opacity-100 aria-pressed:opacity-100 max-md:h-10 max-md:w-10 [@media(hover:none)]:opacity-100';

/**
 * Chooses the projects. The arrow keys move the real focus, so a screen reader says each project
 * and its buttons without more help.
 */
export function ProjectPopover({
  anchor,
  chosen,
  onClose,
  onOnly,
  onPin,
  onToggle,
  pins,
  projects,
}: {
  anchor: HTMLElement;
  chosen: readonly string[];
  onClose: (backToButton: boolean) => void;
  /** Without an id: all projects. */
  onOnly: (id?: string) => void;
  onPin: (id: string) => void;
  onToggle: (id: string) => void;
  pins: readonly string[];
  projects: readonly Project[];
}) {
  const lookOf = useProjectLook();
  const [text, setText] = useState('');
  // A pin or a new session moves no line while the person looks at it.
  const [order] = useState(() => projects.map(({ id }) => id));
  const [showsTemporary, setShowsTemporary] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const place = usePlaceBelow(anchor);
  const hintId = useId();
  useEffect(() => input.current?.focus(), []);

  const wanted = text.trim().toLowerCase();
  const found = order
    .flatMap((id) => projects.find((project) => project.id === id) ?? [])
    .filter(({ hint, name, path }) =>
      [name, hint, path].some((part) => part?.toLowerCase().includes(wanted))
    );
  const hasAll = wanted === '';
  const isAside = ({ id, temporary }: Project) =>
    hasAll && temporary && !pins.includes(id) && !chosen.includes(id);
  const temporary = found.filter(isAside);
  const shown = [
    ...found.filter((project) => !isAside(project)),
    ...(showsTemporary ? temporary : []),
  ];
  const first = hasAll ? 'all projects' : found[0] && `only ${fullName(found[0])}`;

  const pick = (event: MouseEvent, id: string) => (event.shiftKey ? onToggle(id) : onOnly(id));
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    const lines = [...(list.current?.querySelectorAll<HTMLElement>('[data-line]') ?? [])];
    const inField = event.target === input.current;
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (event.key === 'Escape') {
      onClose(true);
    } else if (step && lines.length > 0) {
      event.preventDefault();
      const line = document.activeElement?.closest('li')?.querySelector<HTMLElement>('[data-line]');
      const at = Math.max(0, line ? lines.indexOf(line) : 0);
      lines[(at + step + lines.length) % lines.length].focus();
    } else if (event.key === 'Enter' && inField) {
      event.preventDefault();
      if (hasAll) onOnly();
      else if (found[0]) (event.shiftKey ? onToggle : onOnly)(found[0].id);
    } else if (!inField && /^\S$/u.test(event.key) && !event.ctrlKey && !event.metaKey) {
      // The letter goes to the field.
      input.current?.focus();
    }
  };

  return createPortal(
    <>
      <div aria-hidden="true" className="fixed inset-0 z-40" onClick={() => onClose(true)} />
      <section
        role="dialog"
        aria-label="Choose projects"
        tabIndex={-1}
        onKeyDown={onKeyDown}
        onBlur={({ currentTarget, relatedTarget }) => {
          if (relatedTarget && !currentTarget.contains(relatedTarget)) onClose(false);
        }}
        style={place}
        className="group/pop fixed z-50 flex w-[288px] flex-col overflow-hidden rounded-[10px] border border-line-strong bg-raised shadow-[0_16px_40px_rgba(0,0,0,.35)] outline-none max-md:w-[calc(100vw-20px)]"
      >
        <label className="flex h-[38px] shrink-0 items-center gap-2 border-b border-line px-3 text-fg-3 focus-within:border-accent max-md:h-11">
          <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <input
            ref={input}
            type="search"
            aria-label="Search projects"
            aria-describedby={hintId}
            placeholder="Search projects..."
            value={text}
            onChange={(event) => setText(event.target.value)}
            className="min-w-0 flex-1 border-0 bg-transparent p-0 text-fg placeholder:text-fg-3 focus-visible:!outline-none"
          />
          <span id={hintId} role="status" className="sr-only">
            {first ? `Enter shows ${first}` : 'No matching projects.'}
          </span>
        </label>
        <ul
          ref={list}
          aria-label="Projects"
          className="m-0 min-h-0 list-none overflow-y-auto overscroll-contain p-1"
        >
          {hasAll ? (
            <li className={`${ROW} ${FIRST}`}>
              <button
                type="button"
                data-line=""
                aria-pressed={chosen.length === 0}
                onClick={() => onOnly()}
                className={MAIN}
              >
                <Badge on={chosen.length === 0}>
                  <Folder aria-hidden="true" strokeWidth={1.75} className="h-4 w-4" />
                </Badge>
                All projects
              </button>
            </li>
          ) : null}
          {shown.map((project) => {
            const { hint, id, lastUsed, name, path } = project;
            const isOn = chosen.includes(id);
            const addLabel = `${isOn ? 'Leave out' : 'Also show'} ${fullName(project)}`;
            const pinned = pins.includes(id);
            return (
              <li key={id} className={`${ROW} ${FIRST}`}>
                <button
                  type="button"
                  data-line=""
                  aria-label={fullName(project)}
                  aria-pressed={isOn}
                  title={path}
                  onClick={(event) => pick(event, id)}
                  className={MAIN}
                >
                  <Badge on={isOn}>
                    <ProjectIcon name={name} tint={lookOf(id).tint} />
                  </Badge>
                  <ProjectName
                    name={name}
                    hint={
                      hint ??
                      (isUnused(lastUsed)
                        ? `used ${shortAge(lastUsed, new Date())} ago`
                        : undefined)
                    }
                  />
                </button>
                <button
                  type="button"
                  aria-label={addLabel}
                  title={addLabel}
                  onClick={() => onToggle(id)}
                  className={SMALL}
                >
                  {isOn ? (
                    <X aria-hidden="true" className="h-3.5 w-3.5" />
                  ) : (
                    <Plus aria-hidden="true" className="h-3.5 w-3.5" />
                  )}
                </button>
                <button
                  type="button"
                  aria-label={`Pin ${fullName(project)}`}
                  aria-pressed={pinned}
                  title={pinned ? 'Unpin' : 'Pin to the top'}
                  onClick={() => onPin(id)}
                  className={`${SMALL} aria-pressed:text-fg-2`}
                >
                  <Pin
                    aria-hidden="true"
                    className={`h-3.5 w-3.5 ${pinned ? 'fill-current' : ''}`}
                  />
                </button>
              </li>
            );
          })}
          {temporary.length > 0 ? (
            <li className={`${ROW} ${FIRST}`}>
              <button
                type="button"
                data-line=""
                aria-expanded={showsTemporary}
                onClick={() => setShowsTemporary(!showsTemporary)}
                className={`${MAIN} !text-fg-3`}
              >
                {showsTemporary ? 'Hide' : 'Show'} {plural(temporary.length, 'temporary folder')}
              </button>
            </li>
          ) : null}
          {found.length === 0 ? (
            <li className="px-2 py-1.5 text-xs text-fg-3">No matching projects.</li>
          ) : null}
        </ul>
        <p className="m-0 shrink-0 border-t border-line px-3 py-[7px] text-xs text-fg-3">
          <span className="[@media(hover:none)]:hidden">
            Hold Shift and click to choose several
          </span>
          <span className="hidden [@media(hover:none)]:inline">Tap + to choose several</span>
        </p>
      </section>
    </>,
    // Not the body: the colors and the font are those of the section.
    anchor.closest('.logbook') ?? document.body
  );
}

function Badge({ children, on }: { children: ReactNode; on: boolean }) {
  return (
    <span className="relative flex shrink-0">
      {children}
      {on ? (
        <span className="absolute -bottom-1 -right-1 grid h-3 w-3 place-items-center rounded-full bg-block ring-2 ring-raised">
          <Check aria-hidden="true" strokeWidth={4} className="h-2 w-2 text-white" />
        </span>
      ) : null}
    </span>
  );
}

/** The place below an element, also after the page moves. */
function usePlaceBelow(anchor: HTMLElement) {
  const [place, setPlace] = useState({ left: 0, top: 0, maxHeight: ROOM });
  useLayoutEffect(() => {
    const measure = () => {
      const { bottom, left } = anchor.getBoundingClientRect();
      const top = Math.max(EDGE, Math.min(bottom + 4, window.innerHeight - ROOM - EDGE));
      setPlace({ left, top, maxHeight: window.innerHeight - top - EDGE });
    };
    measure();
    window.addEventListener('resize', measure);
    window.addEventListener('scroll', measure, true);
    return () => {
      window.removeEventListener('resize', measure);
      window.removeEventListener('scroll', measure, true);
    };
  }, [anchor]);
  return place;
}
