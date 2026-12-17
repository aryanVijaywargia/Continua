import { Plus, Sparkles, X } from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';
import { AIChat } from '../../components/ai/AIChat';
import { useAIChat } from '../../components/ai/useAIChat';
import { formatRelativeTime, stepLabel } from '../../utils/format';
import { copilotStarters } from './copilotStarters';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

const ICON_BUTTON_CLASS =
  'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg';

/**
 * The chat about the open trace. It is a column of the page from 1280px up, lies
 * over the right side of it from 768px up, and fills a narrow page.
 */
export function TraceCopilotPanel({
  initialDraft,
  onClose,
  onDraftChange,
  onOpenStep,
}: {
  initialDraft?: string;
  onClose: () => void;
  onDraftChange: (draft: string) => void;
  onOpenStep: (spanId: string) => void;
}) {
  const { projectId, selectedSpan, timelineStatus, trace } = useTraceDetailWorkspace();
  const chat = useAIChat({ kind: 'trace', id: trace.id });
  const panelRef = useRef<HTMLElement>(null);
  const openTrace = useMemo(
    () => ({ id: trace.id, onSelectSpan: onOpenStep }),
    [onOpenStep, trace.id]
  );

  // The question field takes the focus when it shows. Until then the panel has it.
  useEffect(() => {
    if (!panelRef.current!.contains(document.activeElement)) {
      panelRef.current!.focus();
    }
  }, []);

  return (
    <aside
      ref={panelRef}
      aria-label="Copilot"
      tabIndex={-1}
      className="flex min-h-0 w-full flex-col bg-ground max-md:h-[calc(100dvh-44px)] md:w-[25rem] md:shrink-0 md:border-l md:border-line-strong md:max-xl:absolute md:max-xl:inset-y-0 md:max-xl:right-0 md:max-xl:z-30 md:max-xl:shadow-2xl"
      onKeyDown={(event) => {
        if (event.key === 'Escape') {
          onClose();
        }
      }}
    >
      <div className="flex items-center gap-2 border-b border-line px-4 py-2">
        <Sparkles aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-fg-3" />
        <h2 className="m-0 shrink-0 text-[13px] font-semibold text-fg">Copilot</h2>
        {chat.threads.length > 0 ? (
          <select
            aria-label="Chat"
            className="h-7 min-w-0 flex-1 truncate rounded-[3px] border border-line-strong bg-panel px-1.5 text-xs text-fg"
            value={chat.threadId ?? ''}
            onChange={(event) =>
              event.target.value ? void chat.openThread(event.target.value) : chat.newChat()
            }
          >
            <option value="">New chat</option>
            {chat.threads.map((thread) => (
              <option key={thread.id} value={thread.id}>
                {thread.title || 'Untitled chat'} · {formatRelativeTime(thread.updated_at)}
              </option>
            ))}
          </select>
        ) : (
          <span className="flex-1" />
        )}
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
      <AIChat
        chat={chat}
        context={selectedSpan ? { trace_id: trace.id, span_id: selectedSpan.span_id } : undefined}
        note={selectedSpan ? `Selected step: ${stepLabel(selectedSpan.name)}` : undefined}
        initialDraft={initialDraft}
        openTrace={openTrace}
        projectId={projectId}
        onDraftChange={onDraftChange}
        starters={copilotStarters(timelineStatus ?? trace.status, trace.engine?.status)}
      />
    </aside>
  );
}
