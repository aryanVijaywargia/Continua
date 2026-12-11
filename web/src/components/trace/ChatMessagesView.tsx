import type { ChatMessage } from './chatMessages';

/** A chat payload as one card per message, labelled by role. */
export function ChatMessagesView({ messages }: { messages: ChatMessage[] }) {
  return (
    <ol aria-label="Messages" className="flex flex-col gap-1.5">
      {messages.map((message, index) => (
        <li
          key={index}
          className="flex flex-col gap-[3px] rounded-[3px] border border-line bg-code px-2.5 py-2"
        >
          <span className="font-mono text-[10px] uppercase tracking-[0.04em] text-fg-3">
            {message.role}
          </span>
          <span className="whitespace-pre-wrap break-words text-[13px] leading-5 text-fg">
            {message.text}
          </span>
        </li>
      ))}
    </ol>
  );
}
