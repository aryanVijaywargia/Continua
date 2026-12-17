import { ArrowUp, Square } from 'lucide-react';
import { useState, type FormEvent, type KeyboardEvent } from 'react';
import type { AIRunMode } from '../../api/client';
import { SegmentedToggle } from '../trace/SegmentedToggle';

const MODE_OPTIONS = [
  ['fast', 'Fast'],
  ['pro', 'Pro'],
] as const;

const ICON_BUTTON_CLASS =
  'inline-flex h-7 w-7 items-center justify-center rounded-[3px] bg-fg text-ground hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-40';

/** The question field. Enter sends, Shift+Enter starts a line. */
export function AIComposer({
  canPlan,
  disabled,
  mode,
  note,
  onModeChange,
  onSend,
  onStop,
}: {
  /** Whether the model can do a Pro run, which needs tool calls. */
  canPlan: boolean;
  disabled: boolean;
  mode: AIRunMode;
  /** What goes with the question, such as the selected step. */
  note?: string;
  onModeChange: (mode: AIRunMode) => void;
  onSend: (message: string) => void;
  /** Set while a run is active: the button then stops it. */
  onStop?: () => void;
}) {
  const [draft, setDraft] = useState('');
  const message = draft.trim();

  const send = (event: FormEvent | KeyboardEvent) => {
    event.preventDefault();
    if (message && !disabled) {
      onSend(message);
      setDraft('');
    }
  };

  return (
    <form
      className="flex flex-col gap-2 rounded-[3px] border border-line-strong bg-panel p-2 focus-within:border-accent"
      onSubmit={send}
    >
      <textarea
        autoFocus
        aria-label="Question"
        className="max-h-40 min-h-[40px] w-full resize-none bg-transparent px-1 text-[13px] text-fg placeholder:text-fg-3 focus-visible:!outline-none"
        placeholder="Ask about this data"
        rows={2}
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        onKeyDown={(event) => {
          // Enter also ends the input of a composed character, such as in Japanese.
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
            send(event);
          }
        }}
      />
      <div className="flex items-center gap-2">
        {canPlan ? (
          <SegmentedToggle
            label="Answer mode"
            options={MODE_OPTIONS}
            value={mode}
            onChange={onModeChange}
          />
        ) : null}
        <span className="min-w-0 flex-1 truncate text-[11px] text-fg-3" title={note}>
          {note}
        </span>
        {onStop ? (
          <button type="button" aria-label="Stop" className={ICON_BUTTON_CLASS} onClick={onStop}>
            <Square aria-hidden="true" className="h-3 w-3 fill-current" />
          </button>
        ) : (
          <button
            type="submit"
            aria-label="Send"
            className={ICON_BUTTON_CLASS}
            disabled={!message || disabled}
          >
            <ArrowUp aria-hidden="true" className="h-4 w-4" />
          </button>
        )}
      </div>
    </form>
  );
}
