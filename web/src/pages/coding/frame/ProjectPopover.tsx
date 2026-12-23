import {
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type MouseEvent,
} from 'react';
import { createPortal } from 'react-dom';
import { Check, Folder, Pin, Plus, Search, X } from 'lucide-react';
import { useMediaQuery } from '../../../hooks/useMediaQuery';
import { windowHeightFor, zoomOf } from '../../../utils/zoomOf';
import { ProjectIcon } from '../ProjectIcon';
import { fullName, isUnused, UNUSED_DAYS, useProjectLook, type Project } from '../projectLook';
import { ageText, plural } from '../words';

/** The popover goes up over its button rather than have less room than this. */
const ROOM = 360;
const EDGE = 12;
const ROW =
  'flex items-center rounded-[6px] pr-[3px] text-fg-2 hover:bg-hover focus-within:bg-hover has-[[data-line][aria-pressed=true]]:bg-sel has-[[data-line][aria-pressed=true]]:text-fg group/row';
/** The first line that is found is what Enter takes. */
const FIRST = 'group-has-[input:focus]/pop:first:bg-hover';
const MAIN =
  'flex min-h-[32px] min-w-0 flex-1 select-none items-center gap-2.5 rounded-[6px] px-2 text-left text-[13px] aria-pressed:font-medium max-md:min-h-[40px]';
/** Shows on its line. Without a mouse it always shows. */
const SMALL =
  'inline-flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-[6px] text-fg-3 opacity-0 hover:bg-bar hover:text-fg group-hover/row:opacity-100 group-focus-within/row:opacity-100 aria-pressed:opacity-100 max-md:h-10 max-md:w-10 [@media(hover:none)]:opacity-100';

/** Projects that few people look for stand behind one line of their kind. */
type Fold = 'unused' | 'temporary';

function foldOf({ lastUsed, temporary }: Pick<Project, 'lastUsed' | 'temporary'>) {
  if (temporary) return 'temporary';
  return isUnused(lastUsed) ? 'unused' : undefined;
}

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
  // A pin moves no line while the person looks at it, and a new project comes last.
  const [order, setOrder] = useState(() => projects.map(({ id }) => id));
  const added = projects.filter(({ id }) => !order.includes(id));
  if (added.length > 0) setOrder([...order, ...added.map(({ id }) => id)]);
  const isWanted = (id: string) => pins.includes(id) || chosen.includes(id);
  // Each with its fold from when the list opened, so that a new session moves nothing either.
  const [aside, setAside] = useState(() => {
    // With nothing else to show, those of one kind are the list.
    const isAll = projects.every(foldOf);
    const main = isAll && (projects.every(({ temporary }) => temporary) ? 'temporary' : 'unused');
    return new Map(
      projects.flatMap((project): Array<[string, Fold]> => {
        const kind = foldOf(project);
        return kind && kind !== main && !isWanted(project.id) ? [[project.id, kind]] : [];
      })
    );
  });
  const [openFolds, setOpenFolds] = useState<readonly Fold[]>([]);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLUListElement>(null);
  const place = usePlaceBelow(anchor);
  const hintId = useId();
  const box = useRef<HTMLElement>(null);
  const hasMouse = useMediaQuery('(hover: hover)');
  // On a phone the keyboard would cover the list, so it comes only with a tap on the field.
  useEffect(() => (hasMouse ? input : box).current?.focus(), [hasMouse]);

  const wanted = text.trim().toLowerCase();
  const found = order
    .flatMap((id) => projects.find((project) => project.id === id) ?? [])
    .filter(({ hint, name, path }) =>
      [name, hint, path].some((part) => part?.toLowerCase().includes(wanted))
    );
  const hasAll = wanted === '';
  const isAside = ({ id }: Project) => hasAll && aside.has(id);
  const first = hasAll ? 'all projects' : found[0] && `only ${fullName(found[0])}`;

  const pick = (event: MouseEvent, id: string) => (event.shiftKey ? onToggle(id) : onOnly(id));
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.nativeEvent.isComposing) return;
    const lines = [...(list.current?.querySelectorAll<HTMLElement>('[data-line]') ?? [])];
    const inField = event.target === input.current;
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (event.key === 'Escape') {
      onClose(true);
    } else if (event.key === 'Tab') {
      // The page behind the list is covered, so the focus goes round in the list.
      const stops = [...event.currentTarget.querySelectorAll<HTMLElement>('input, button')];
      const [end, next] = event.shiftKey ? [stops[0], stops.at(-1)] : [stops.at(-1), stops[0]];
      if (event.target === end || event.target === event.currentTarget) {
        event.preventDefault();
        next?.focus();
      }
    } else if (event.key === 'Enter' && event.repeat) {
      // The key that opened the list is still down.
      event.preventDefault();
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

  const line = (project: Project) => {
    const { hadProblem, hint, id, lastUsed, name } = project;
    const isOn = chosen.includes(id);
    const addLabel = `${isOn ? 'Leave out' : 'Also show'} ${fullName(project)}`;
    const pinned = pins.includes(id);
    const used = isUnused(lastUsed) ? `used ${ageText(lastUsed, new Date())}` : undefined;
    return (
      <li key={id} className={`${ROW} ${hasAll || isOn ? '' : FIRST}`}>
        <button
          type="button"
          data-line=""
          aria-label={fullName(project)}
          aria-description={
            [hadProblem ? 'the last session had a problem' : '', used].filter(Boolean).join(', ') ||
            undefined
          }
          aria-pressed={isOn}
          onClick={(event) => pick(event, id)}
          className={MAIN}
        >
          <span className="relative flex shrink-0">
            <ProjectIcon name={name} tint={lookOf(id).tint} />
            {hadProblem ? (
              <span
                aria-hidden="true"
                className="absolute -right-[3px] -top-[3px] h-[7px] w-[7px] rounded-full bg-alarm ring-2 ring-raised"
              />
            ) : null}
          </span>
          <span className="min-w-0 py-1 leading-[1.35] [overflow-wrap:anywhere]">
            {name}
            {hint || used ? (
              <span className="ml-2 text-xs font-normal text-fg-3">{hint ?? used}</span>
            ) : null}
          </span>
          {isOn ? <Mark /> : null}
        </button>
        <button type="button" aria-label={addLabel} onClick={() => onToggle(id)} className={SMALL}>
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
          onClick={() => onPin(id)}
          className={`${SMALL} aria-pressed:text-fg-2`}
        >
          <Pin aria-hidden="true" className={`h-3.5 w-3.5 ${pinned ? 'fill-current' : ''}`} />
        </button>
      </li>
    );
  };

  const fold = (kind: Fold, label: (count: number) => string) => {
    const own = found.filter((project) => isAside(project) && aside.get(project.id) === kind);
    if (own.length === 0) return null;
    const isOpen = openFolds.includes(kind);
    const change = () => {
      setOpenFolds(isOpen ? openFolds.filter((other) => other !== kind) : [...openFolds, kind]);
      // What was chosen or pinned in there stays in view, with the others above.
      if (!isOpen) return;
      setAside(new Map([...aside].filter(([id]) => !isWanted(id))));
      // Then nothing is left to fold, and this button goes away.
      if (own.every(({ id }) => isWanted(id))) box.current?.focus();
    };
    return (
      <>
        <li className={ROW}>
          <button
            type="button"
            data-line=""
            aria-expanded={isOpen}
            onClick={change}
            className={`${MAIN} !text-fg-3`}
          >
            {isOpen ? 'Hide' : 'Show'} {label(own.length)}
          </button>
        </li>
        {isOpen ? own.map(line) : null}
      </>
    );
  };

  return createPortal(
    <>
      <div aria-hidden="true" className="fixed inset-0 z-40" onClick={() => onClose(true)} />
      <section
        ref={box}
        role="dialog"
        aria-label="Choose projects"
        tabIndex={-1}
        onKeyDown={onKeyDown}
        onBlur={({ currentTarget, relatedTarget }) => {
          if (relatedTarget && !currentTarget.contains(relatedTarget)) onClose(false);
        }}
        style={place}
        className="group/pop fixed z-50 flex w-[min(400px,calc(100*var(--vw)-20px))] flex-col overflow-hidden rounded-[10px] border border-line-strong bg-raised shadow-[0_16px_40px_rgba(0,0,0,.35)] outline-none"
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
          className="m-0 min-h-0 list-none space-y-px overflow-y-auto overscroll-contain p-1"
        >
          {hasAll ? (
            <li className={ROW}>
              <button
                type="button"
                data-line=""
                aria-pressed={chosen.length === 0}
                onClick={() => onOnly()}
                className={MAIN}
              >
                <Folder aria-hidden="true" strokeWidth={1.75} className="h-4 w-4 shrink-0" />
                All projects
                {chosen.length === 0 ? <Mark /> : null}
              </button>
            </li>
          ) : null}
          {found.filter((project) => !isAside(project)).map(line)}
          {fold('unused', (count) => `${count} not used for ${UNUSED_DAYS} days`)}
          {fold('temporary', (count) => plural(count, 'temporary folder'))}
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

/** On a chosen line. */
const Mark = () => <Check aria-hidden="true" strokeWidth={2.5} className="h-3.5 w-3.5 shrink-0" />;

/** The place below an element, also after the page moves. */
function usePlaceBelow(anchor: HTMLElement) {
  const [place, setPlace] = useState({ left: 0, top: 0, maxHeight: ROOM });
  useLayoutEffect(() => {
    const measure = () => {
      const zoom = zoomOf(anchor);
      const { bottom, left } = anchor.getBoundingClientRect();
      const height = windowHeightFor(anchor);
      const top = Math.max(EDGE, Math.min(bottom / zoom + 4, height - ROOM - EDGE));
      setPlace({ left: left / zoom, top, maxHeight: height - top - EDGE });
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
