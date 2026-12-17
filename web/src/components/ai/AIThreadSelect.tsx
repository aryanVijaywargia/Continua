import { formatRelativeTime } from '../../utils/format';
import type { AIChat } from './useAIChat';

/** Picks one of the earlier chats, or a new one. */
export function AIThreadSelect({ chat, className = '' }: { chat: AIChat; className?: string }) {
  return (
    <select
      aria-label="Chat"
      className={`h-7 min-w-0 flex-1 truncate rounded-[3px] border border-line-strong bg-panel px-1.5 text-xs text-fg ${className}`}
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
  );
}
