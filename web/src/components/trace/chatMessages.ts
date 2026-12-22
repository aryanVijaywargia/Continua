import { stringifyExactJson } from '../../utils/exactJson';

export interface ChatMessage {
  role: string;
  text: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function isRoleMessage(value: unknown): value is Record<string, unknown> & { role: string } {
  return isRecord(value) && typeof value.role === 'string' && value.role.length > 0;
}

/** Text of one message's content: a string, or the text of its content parts. */
function contentText(message: Record<string, unknown>): string {
  const { content } = message;
  if (typeof content === 'string') {
    return content;
  }
  if (Array.isArray(content)) {
    return content
      .map((part) => {
        if (typeof part === 'string') return part;
        if (isRecord(part) && typeof part.text === 'string') return part.text;
        if (isRecord(part) && typeof part.type === 'string') return `[${part.type}]`;
        return stringifyExactJson(part);
      })
      .join('\n');
  }
  if (content !== undefined && content !== null) {
    return stringifyExactJson(content, 2);
  }
  // No content (e.g. an assistant tool call): show the other fields.
  return stringifyExactJson(
    Object.fromEntries(Object.entries(message).filter(([key]) => key !== 'role' && key !== 'content')),
    2
  );
}

/**
 * Reads a chat payload as messages by role: a list of `{ role, content }`
 * objects, or an object with such a `messages` list (and an optional
 * `system` prompt). Returns null for any other payload.
 */
export function toChatMessages(value: unknown): ChatMessage[] | null {
  const list = Array.isArray(value) ? value : isRecord(value) ? value.messages : undefined;
  if (!Array.isArray(list) || list.length === 0 || !list.every(isRoleMessage)) {
    return null;
  }

  const messages = list.map((message) => ({ role: message.role, text: contentText(message) }));
  if (isRecord(value) && typeof value.system === 'string' && value.system.length > 0) {
    messages.unshift({ role: 'system', text: value.system });
  }
  return messages;
}
