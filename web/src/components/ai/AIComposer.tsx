import { ArrowUp, Square } from 'lucide-react';
import { useRef, useState, type FormEvent, type KeyboardEvent, type RefObject } from 'react';
import type { AIRunMode } from '../../api/client';
import { SegmentedToggle } from '../trace/SegmentedToggle';

const MODE_OPTIONS = [
  ['fast', 'Fast'],
  ['pro', 'Pro'],
] as const;

const ICON_BUTTON_CLASS = 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px]';

/**
 * The question field. Enter sends, Shift+Enter starts a line. Stop has its own
 * place beside Send, so a second click on it, or a late one, sends nothing.
 */
export function AIComposer({
  canPlan,
  disabled,
  initialDraft = '',
  inputRef,
  mode,
  note,
  onDraftChange,
  onModeChange,
  onSend,
  onStop,
}: {
  /** Whether the model can do a Pro run, which needs tool calls. */
  canPlan: boolean;
  disabled: boolean;
  /** The question that the user did not send before the field went away. */
  initialDraft?: string;
  inputRef?: RefObject<HTMLTextAreaElement>;
  mode: AIRunMode;
  /** What goes with the question, such as the selected step. */
  note?: string;
  onDraftChange?: (draft: string) => void;
  onModeChange: (mode: AIRunMode) => void;
  onSend: (message: string) => void;
  /** Set while a run is active. */
  onStop?: () => void;
}) {
  const [draft, setDraft] = useState(initialDraft);
  const ownRef = useRef<HTMLTextAreaElement>(null);
  const fieldRef = inputRef ?? ownRef;
  const message = draft.trim();

  const changeDraft = (next: string) => {
    setDraft(next);
    onDraftChange?.(next);
  };

  const send = (event: FormEvent | KeyboardEvent) => {
    event.preventDefault();
    if (message && !disabled) {
      onSend(message);
      changeDraft('');
    }
  };

  return (
    <form
      className="flex flex-col gap-2 rounded-[3px] border border-line-strong bg-panel p-2 focus-within:border-accent"
      onSubmit={send}
    >
      <textarea
        ref={fieldRef}
        data-palette-shortcut
        autoFocus
        aria-label="Question"
        className="max-h-40 min-h-[40px] w-full resize-none bg-transparent px-1 text-[13px] text-fg placeholder:text-fg-3 focus-visible:!outline-none"
        placeholder="Ask about this data"
        rows={2}
        value={draft}
        onChange={(event) => changeDraft(event.target.value)}
        onKeyDown={(event) => {
          // Enter also ends the input of a composed character, such as in Japanese.
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) {
            // A held key repeats: the Enter that opened this page is not for this field.
            if (event.repeat) {
              event.preventDefault();
            } else {
              send(event);
            }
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
        <bdi className="min-w-0 flex-1 truncate text-[11px] text-fg-3" title={note}>
          {note}
        </bdi>
        {onStop ? (
          <button
            type="button"
            aria-label="Stop"
            title="Stop"
            className={`${ICON_BUTTON_CLASS} border border-line-strong text-fg hover:bg-hover`}
            onClick={() => {
              onStop();
              // The button goes away when the run ends.
              fieldRef.current?.focus();
            }}
          >
            <Square aria-hidden="true" className="h-3 w-3 fill-current" />
          </button>
        ) : null}
        <button
          type="submit"
          aria-label="Send"
          className={`${ICON_BUTTON_CLASS} bg-fg text-ground hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-40`}
          disabled={!message || disabled}
        >
          <ArrowUp aria-hidden="true" className="h-4 w-4" />
        </button>
      </div>
    </form>
  );
}
