import { Search } from 'lucide-react';
import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react';
import { shortcutLabel } from '../utils/platform';

export interface CommandPaletteCommand {
  id: string;
  title: string;
  keywords?: string[];
  action: () => void;
}

interface CommandPaletteProps {
  commands: CommandPaletteCommand[];
  /** A command for the text that the user typed. It comes after the ones that match. */
  textCommand?: (text: string) => CommandPaletteCommand;
}

export function CommandPalette({ commands, textCommand }: CommandPaletteProps) {
  const [isOpen, setIsOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const openerRef = useRef<HTMLElement | null>(null);
  const listboxId = useId();
  const shortcutHint = shortcutLabel('K');
  const filteredCommands = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase();
    if (!normalizedQuery) {
      return commands;
    }

    const matches = commands.filter((command) => {
      const haystack = [
        command.title,
        ...(command.keywords ?? []),
      ]
        .join(' ')
        .toLowerCase();

      return haystack.includes(normalizedQuery);
    });
    return textCommand ? [...matches, textCommand(query.trim())] : matches;
  }, [commands, query, textCommand]);

  /** Closes without a command, so the user goes on where the palette opened. */
  const dismiss = () => {
    setIsOpen(false);
    openerRef.current?.focus();
  };

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        if (!isOpen && shouldSuppressShortcut(document.activeElement)) {
          return;
        }

        event.preventDefault();
        if (isOpen) {
          dismiss();
        } else {
          setIsOpen(true);
        }
        return;
      }

      if (isOpen && event.key === 'Escape') {
        dismiss();
      }
    };

    window.addEventListener('keydown', handleKeyDown);
    return () => {
      window.removeEventListener('keydown', handleKeyDown);
    };
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) {
      return;
    }

    setQuery('');
    setActiveIndex(0);
  }, [isOpen]);

  useEffect(() => {
    if (!isOpen) {
      return;
    }

    openerRef.current = document.activeElement as HTMLElement | null;
    searchInputRef.current?.focus();
  }, [isOpen]);

  useEffect(() => {
    if (filteredCommands.length === 0) {
      setActiveIndex(0);
      return;
    }

    if (activeIndex >= filteredCommands.length) {
      setActiveIndex(0);
    }
  }, [activeIndex, filteredCommands.length]);

  const executeCommand = (command: CommandPaletteCommand) => {
    command.action();
    setIsOpen(false);
  };

  const handleSearchKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      setActiveIndex((current) =>
        filteredCommands.length === 0 ? 0 : (current + 1) % filteredCommands.length
      );
      return;
    }

    if (event.key === 'ArrowUp') {
      event.preventDefault();
      setActiveIndex((current) =>
        filteredCommands.length === 0
          ? 0
          : (current - 1 + filteredCommands.length) % filteredCommands.length
      );
      return;
    }

    // Enter also ends the input of a composed character, such as in Japanese.
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      event.preventDefault();
      const command = filteredCommands[activeIndex];
      if (command) {
        executeCommand(command);
      }
    }
  };

  return (
    <>
      <button
        type="button"
        aria-keyshortcuts="Meta+K Control+K"
        onClick={() => setIsOpen(true)}
        className="flex w-full min-w-0 items-center gap-2 border-b border-line-strong px-2 py-[7px] text-left text-fg-3 hover:bg-hover hover:text-fg"
      >
        <Search aria-hidden="true" className="h-4 w-4 shrink-0" strokeWidth={1.5} />
        <span className="min-w-0 flex-1 truncate">Search or jump to</span>
        <kbd aria-hidden="true" className="font-mono text-[11px]">
          {shortcutHint}
        </kbd>
      </button>

      {isOpen ? (
        <div
          data-testid="command-palette-backdrop"
          className="fixed inset-0 z-[80] flex items-start justify-center bg-black/40 px-4 py-20"
          onClick={dismiss}
        >
          <div
            role="dialog"
            aria-label="Command palette"
            aria-modal="true"
            className="w-full max-w-2xl overflow-hidden rounded-[4px] border border-line-strong bg-panel shadow-2xl"
            onClick={(event) => event.stopPropagation()}
          >
            <div className="border-b border-line px-4 py-4">
              <label className="sr-only" htmlFor="command-palette-search">
                Search commands
              </label>
              <input
                id="command-palette-search"
                ref={searchInputRef}
                type="search"
                value={query}
                onChange={(event) => setQuery(event.target.value)}
                onKeyDown={handleSearchKeyDown}
                placeholder="Search commands"
                role="combobox"
                aria-expanded="true"
                aria-controls={listboxId}
                aria-activedescendant={
                  filteredCommands[activeIndex]
                    ? `command-option-${filteredCommands[activeIndex].id}`
                    : undefined
                }
                className="app-input"
              />
            </div>

            <div className="max-h-[24rem] overflow-y-auto p-2">
              {filteredCommands.length === 0 ? (
                <div className="px-4 py-12 text-center text-sm text-fg-3">
                  No commands match your search.
                </div>
              ) : (
                <ul id={listboxId} role="listbox" className="space-y-1">
                  {filteredCommands.map((command, index) => {
                    const isActive = index === activeIndex;

                    return (
                      <li key={command.id}>
                        <button
                          id={`command-option-${command.id}`}
                          type="button"
                          role="option"
                          aria-selected={isActive}
                          className={`flex w-full items-center justify-between gap-3 rounded-[3px] px-4 py-2.5 text-left text-sm ${
                            isActive ? 'bg-sel text-fg' : 'text-fg-2 hover:bg-hover'
                          }`}
                          onMouseEnter={() => setActiveIndex(index)}
                          onClick={() => executeCommand(command)}
                        >
                          <span className="min-w-0 truncate font-medium">{command.title}</span>
                          <span className="font-mono text-[11px] text-fg-3">Enter</span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>
          </div>
        </div>
      ) : null}
    </>
  );
}

function shouldSuppressShortcut(activeElement: Element | null) {
  // In the question field of a chat, Enter sends what the user meant for the palette.
  if (!activeElement || activeElement.matches('[data-palette-shortcut]')) {
    return false;
  }

  if (activeElement instanceof HTMLTextAreaElement) {
    return true;
  }

  if (activeElement instanceof HTMLInputElement) {
    return true;
  }

  if (activeElement instanceof HTMLElement && activeElement.isContentEditable) {
    return true;
  }

  return Boolean(activeElement.closest('[contenteditable="true"]'));
}
