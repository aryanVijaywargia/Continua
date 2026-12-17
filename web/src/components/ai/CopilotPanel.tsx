import { Plus, Sparkles, X } from 'lucide-react';
import { useEffect, useRef, type ComponentProps } from 'react';
import type { AIScope } from '../../api/client';
import { AIChat } from './AIChat';
import { AIThreadSelect } from './AIThreadSelect';
import { DeleteChat } from './DeleteChat';
import { useAIChat } from './useAIChat';

const ICON_BUTTON_CLASS =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg';

type ChatProps = Pick<
  ComponentProps<typeof AIChat>,
  'context' | 'initialDraft' | 'note' | 'onDraftChange' | 'openRecord' | 'projectId' | 'starters'
>;

/**
 * The chat about the trace or the session of the page. It is a column of the
 * page from 1280px up, lies over the right side of it from 768px up, and fills a
 * narrow page. It stays in view while the page scrolls. The page around it is a
 * relative flex row.
 */
export function CopilotPanel({
  onClose,
  scope,
  ...chatProps
}: ChatProps & { onClose: () => void; scope: AIScope }) {
  const chat = useAIChat(scope, chatProps.projectId);
  const panelRef = useRef<HTMLElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);

  // The question field takes the focus when it shows. Until then the panel has it.
  useEffect(() => {
    if (!panelRef.current!.contains(document.activeElement)) {
      panelRef.current!.focus();
    }
  }, []);

  return (
    <div className="w-full md:w-[25rem] md:shrink-0 md:max-xl:absolute md:max-xl:inset-y-0 md:max-xl:right-0 md:max-xl:z-30">
      <aside
        ref={panelRef}
        aria-label="Copilot"
        tabIndex={-1}
        className="flex w-full flex-col bg-ground max-md:h-[calc(100dvh-44px)] md:sticky md:top-0 md:h-screen md:border-l md:border-line-strong md:max-xl:shadow-2xl md:supports-[height:100dvh]:h-dvh"
        onKeyDown={(event) => {
          if (event.key === 'Escape') {
            onClose();
          }
        }}
      >
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2">
          <Sparkles aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-fg-3" />
          <h2 className="m-0 shrink-0 text-[13px] font-semibold text-fg">Copilot</h2>
          {chat.threads.length > 0 ? (
            <AIThreadSelect chat={chat} className="basis-0" />
          ) : (
            <span className="flex-1" />
          )}
          {chat.threadId ? (
            <DeleteChat
              key={chat.threadId}
              confirmClassName="order-last w-full"
              threadId={chat.threadId}
              onDeleted={() => {
                chat.newChat();
                (inputRef.current ?? panelRef.current)?.focus();
              }}
            />
          ) : null}
          <button
            type="button"
            aria-label="New chat"
            title="New chat"
            className={ICON_BUTTON_CLASS}
            onClick={chat.newChat}
          >
            <Plus aria-hidden="true" className="h-4 w-4" />
          </button>
          <button
            type="button"
            aria-label="Close the copilot"
            className={ICON_BUTTON_CLASS}
            onClick={onClose}
          >
            <X aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
        <AIChat {...chatProps} chat={chat} inputRef={inputRef} />
      </aside>
    </div>
  );
}
