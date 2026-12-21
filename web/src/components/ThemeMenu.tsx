import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react';
import { Check, Monitor, Moon, Sun, type LucideIcon } from 'lucide-react';
import { useTheme, type ThemeMode } from '../hooks/useTheme';

const THEME_OPTIONS: ReadonlyArray<{ mode: ThemeMode; label: string; icon: LucideIcon }> = [
  { mode: 'system', label: 'System', icon: Monitor },
  { mode: 'light', label: 'Light', icon: Sun },
  { mode: 'dark', label: 'Dark', icon: Moon },
];

/**
 * The theme button of the console frame: its icon shows the chosen mode, and
 * its menu offers System, Light and Dark, like the docs site.
 */
export function ThemeMenu() {
  const { mode, setMode } = useTheme();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const menuId = useId();
  const currentIndex = Math.max(
    THEME_OPTIONS.findIndex((option) => option.mode === mode),
    0
  );
  const current = THEME_OPTIONS[currentIndex];
  const CurrentIcon = current.icon;

  useEffect(() => {
    if (!open) {
      return;
    }

    itemRefs.current[currentIndex]?.focus();
    const closeOnOutsidePress = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener('pointerdown', closeOnOutsidePress);
    return () => document.removeEventListener('pointerdown', closeOnOutsidePress);
  }, [open, currentIndex]);

  const close = () => {
    setOpen(false);
    buttonRef.current?.focus();
  };

  const handleMenuKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const items = itemRefs.current;
    const index = items.findIndex((item) => item === document.activeElement);
    const focusItem = (next: number) =>
      items[(next + THEME_OPTIONS.length) % THEME_OPTIONS.length]?.focus();

    switch (event.key) {
      case 'Escape':
        event.preventDefault();
        close();
        break;
      case 'Tab':
        setOpen(false);
        break;
      case 'ArrowDown':
        event.preventDefault();
        focusItem(index + 1);
        break;
      case 'ArrowUp':
        event.preventDefault();
        focusItem(index - 1);
        break;
      case 'Home':
        event.preventDefault();
        focusItem(0);
        break;
      case 'End':
        event.preventDefault();
        focusItem(THEME_OPTIONS.length - 1);
        break;
    }
  };

  return (
    <div ref={rootRef} className="relative shrink-0">
      <button
        ref={buttonRef}
        type="button"
        title={`Theme: ${current.label}`}
        aria-label={`Theme: ${current.label}`}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        className="inline-flex h-7 w-7 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
        onClick={() => setOpen((isOpen) => !isOpen)}
      >
        <CurrentIcon className="h-3.5 w-3.5" />
      </button>
      {open ? (
        <div
          id={menuId}
          role="menu"
          aria-label="Theme"
          className="absolute right-0 top-full z-50 mt-1 w-36 rounded-[4px] border border-line-strong bg-panel p-1 shadow-lg"
          onKeyDown={handleMenuKeyDown}
        >
          {THEME_OPTIONS.map((option, index) => {
            const selected = option.mode === mode;
            const Icon = option.icon;
            return (
              <button
                key={option.mode}
                ref={(element) => {
                  itemRefs.current[index] = element;
                }}
                type="button"
                role="menuitemradio"
                aria-checked={selected}
                tabIndex={-1}
                className={`flex w-full items-center gap-2 rounded-[3px] px-2 py-1.5 text-left text-[13px] outline-none hover:bg-hover focus-visible:bg-hover ${
                  selected ? 'text-accent' : 'text-fg-2'
                }`}
                onClick={() => {
                  setMode(option.mode);
                  close();
                }}
              >
                <Icon className="h-3.5 w-3.5 shrink-0" />
                <span className="flex-1">{option.label}</span>
                {selected ? <Check className="h-3.5 w-3.5 shrink-0" /> : null}
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}
