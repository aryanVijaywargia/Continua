import { Plus } from 'lucide-react';
import { NavLink, useLocation } from 'react-router-dom';
import { describeAIError } from '../../components/ai/aiRunView';
import type { AIChat } from '../../components/ai/useAIChat';
import { Btn } from '../../components/DebuggerKit';
import { LoadErrorState } from '../../components/ui/PageState';
import { formatRelativeTime } from '../../utils/format';

/** The number of chats that the server lists. */
const LISTED_THREADS = 50;

/** The chats about the project, the last used first. */
export function ThreadList({ chat }: { chat: AIChat }) {
  const { search } = useLocation();
  const { threads, threadsQuery } = chat;
  return (
    <>
      <div className="p-3">
        <Btn
          className="w-full"
          kind="secondary"
          leadingIcon={Plus}
          size="sm"
          type="button"
          onClick={chat.newChat}
        >
          New chat
        </Btn>
      </div>
      <nav aria-label="Chats" className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {threadsQuery.isError ? (
          <LoadErrorState
            className="px-1"
            retrying={threadsQuery.isFetching}
            onRetry={() => void threadsQuery.refetch()}
          >
            The chats did not load. {describeAIError(threadsQuery.error)}
          </LoadErrorState>
        ) : threads.length === 0 ? (
          <p className="m-0 px-2 text-xs text-fg-3">
            {threadsQuery.isPending ? 'Loading the chats…' : 'No chats yet.'}
          </p>
        ) : (
          <ul className="m-0 flex list-none flex-col gap-px p-0">
            {threads.map((thread) => (
              <li key={thread.id}>
                <NavLink
                  className="flex flex-col gap-0.5 rounded-[3px] px-2 py-1.5 text-fg-2 hover:bg-hover aria-[current=page]:bg-sel aria-[current=page]:text-fg"
                  to={{ pathname: `/investigate/${thread.id}`, search }}
                >
                  <bdi className="truncate text-[13px]" title={thread.title}>
                    {thread.title || 'Untitled chat'}
                  </bdi>
                  <span className="text-[11px] text-fg-3">
                    {formatRelativeTime(thread.updated_at)}
                  </span>
                </NavLink>
              </li>
            ))}
          </ul>
        )}
        {threads.length === LISTED_THREADS ? (
          <p className="m-0 px-2 pt-2 text-[11px] text-fg-3">
            These are the {LISTED_THREADS} chats that you used last.
          </p>
        ) : null}
      </nav>
    </>
  );
}
