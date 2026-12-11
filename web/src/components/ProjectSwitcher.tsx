import { Check, ChevronsUpDown } from 'lucide-react';
import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { Link } from 'react-router-dom';

interface SwitcherProject {
  id: string;
  name: string;
}

type OpenFocus = 'current' | 'last';

const CHIP_CLASS =
  'flex w-full min-w-0 items-center gap-2 rounded-[3px] border border-line-strong bg-panel px-2 py-[7px] text-left text-fg';
const MENU_ITEM_CLASS =
  'flex w-full min-w-0 items-center gap-2 px-2 py-[6px] text-left text-fg-2 hover:bg-hover hover:text-fg focus:bg-hover focus:text-fg aria-checked:font-medium aria-checked:text-fg';

const NEXT_INDEX: Record<string, (index: number, length: number) => number> = {
  ArrowDown: (index, length) => (index + 1) % length,
  ArrowUp: (index, length) => (index - 1 + length) % length,
  Home: () => 0,
  End: (_index, length) => length - 1,
};

function menuItems(menu: HTMLElement | null): HTMLElement[] {
  return Array.from(
    menu?.querySelectorAll<HTMLElement>('[role="menuitemradio"], [role="menuitem"]') ?? []
  );
}

/**
 * The shell's project chip. When the operator can switch projects it is a
 * menu button (role="menu"; Up/Down/Home/End move, Escape closes and returns
 * focus to the chip) that lists the projects and links to project
 * management. Otherwise it only names the current project.
 */
export function ProjectSwitcher({
  canSwitch,
  manageHref,
  onProjectChange,
  projects,
  selectedProject,
}: {
  canSwitch: boolean;
  manageHref: string;
  onProjectChange: (projectId: string) => void;
  projects: SwitcherProject[];
  selectedProject: SwitcherProject;
}) {
  const [openFocus, setOpenFocus] = useState<OpenFocus | null>(null);
  const containerRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuId = useId();
  const isOpen = openFocus !== null;

  useEffect(() => {
    if (!openFocus) {
      return;
    }
    const items = menuItems(menuRef.current);
    const target =
      openFocus === 'last'
        ? items[items.length - 1]
        : (items.find((item) => item.getAttribute('aria-checked') === 'true') ?? items[0]);
    target?.focus();
  }, [openFocus]);

  useEffect(() => {
    if (!isOpen) {
      return;
    }
    const handlePointerDown = (event: PointerEvent) => {
      if (!containerRef.current?.contains(event.target as Node)) {
        setOpenFocus(null);
      }
    };
    document.addEventListener('pointerdown', handlePointerDown);
    return () => document.removeEventListener('pointerdown', handlePointerDown);
  }, [isOpen]);

  const chipContent = (
    <>
      <ProjectInitial name={selectedProject.name} />
      <span className="sr-only">Active project: </span>
      <span className="min-w-0 flex-1 truncate font-medium">{selectedProject.name}</span>
    </>
  );

  if (!canSwitch) {
    return <div className={CHIP_CLASS}>{chipContent}</div>;
  }

  const closeMenu = () => {
    setOpenFocus(null);
    buttonRef.current?.focus();
  };

  const selectProject = (projectId: string) => {
    closeMenu();
    if (projectId !== selectedProject.id) {
      onProjectChange(projectId);
    }
  };

  const handleButtonKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault();
      setOpenFocus(event.key === 'ArrowUp' ? 'last' : 'current');
    }
  };

  const handleMenuKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      closeMenu();
      return;
    }
    // Focus returns to the chip first so Tab and Shift+Tab move on from it.
    if (event.key === 'Tab') {
      closeMenu();
      return;
    }
    const nextIndex = NEXT_INDEX[event.key];
    if (!nextIndex) {
      return;
    }
    event.preventDefault();
    const items = menuItems(menuRef.current);
    const currentIndex = items.indexOf(document.activeElement as HTMLElement);
    items[nextIndex(currentIndex, items.length)]?.focus();
  };

  return (
    <div ref={containerRef} className="relative">
      <button
        ref={buttonRef}
        type="button"
        aria-haspopup="menu"
        aria-expanded={isOpen}
        aria-controls={isOpen ? menuId : undefined}
        onClick={() => setOpenFocus(isOpen ? null : 'current')}
        onKeyDown={handleButtonKeyDown}
        className={`${CHIP_CLASS} hover:border-fg-3 aria-expanded:border-fg-3`}
      >
        {chipContent}
        <ChevronsUpDown aria-hidden="true" className="h-4 w-4 shrink-0 text-fg-3" strokeWidth={1.4} />
      </button>
      {isOpen ? (
        <div
          ref={menuRef}
          id={menuId}
          role="menu"
          aria-label="Switch project"
          onKeyDown={handleMenuKeyDown}
          className="absolute inset-x-0 top-full z-10 mt-1 rounded-[3px] border border-line-strong bg-panel py-1 shadow-lg"
        >
          <div role="group" aria-label="Projects" className="max-h-64 overflow-y-auto">
            {projects.map((project) => (
              <button
                key={project.id}
                type="button"
                role="menuitemradio"
                aria-checked={project.id === selectedProject.id}
                tabIndex={-1}
                onClick={() => selectProject(project.id)}
                className={MENU_ITEM_CLASS}
              >
                <ProjectInitial name={project.name} />
                <span className="min-w-0 flex-1 truncate">{project.name}</span>
                {project.id === selectedProject.id ? (
                  <Check aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-fg-3" />
                ) : null}
              </button>
            ))}
          </div>
          <div role="separator" className="my-1 border-t border-line" />
          <Link
            to={manageHref}
            role="menuitem"
            tabIndex={-1}
            onClick={() => setOpenFocus(null)}
            className={MENU_ITEM_CLASS}
          >
            Manage projects
          </Link>
        </div>
      ) : null}
    </div>
  );
}

function ProjectInitial({ name }: { name: string }) {
  return (
    <span
      aria-hidden="true"
      className="flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-[2px] bg-fg text-[11px] font-semibold text-ground"
    >
      {name.trim().charAt(0).toUpperCase()}
    </span>
  );
}
