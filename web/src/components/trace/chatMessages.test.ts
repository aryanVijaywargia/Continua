import { describe, expect, it } from 'vitest';
import { toChatMessages } from './chatMessages';

describe('toChatMessages', () => {
  it('reads a list of role messages', () => {
    expect(
      toChatMessages([
        { role: 'system', content: 'Be brief.' },
        { role: 'user', content: 'Refund order A-1.' },
      ])
    ).toEqual([
      { role: 'system', text: 'Be brief.' },
      { role: 'user', text: 'Refund order A-1.' },
    ]);
  });

  it('reads a messages object with a system prompt and content parts', () => {
    expect(
      toChatMessages({
        model: 'claude',
        system: 'You are support.',
        messages: [
          {
            role: 'user',
            content: [
              { type: 'text', text: 'Look at this' },
              { type: 'image', source: {} },
            ],
          },
          { role: 'assistant', tool_calls: [{ name: 'lookup' }] },
        ],
      })
    ).toEqual([
      { role: 'system', text: 'You are support.' },
      { role: 'user', text: 'Look at this\n[image]' },
      {
        role: 'assistant',
        text: JSON.stringify({ tool_calls: [{ name: 'lookup' }] }, null, 2),
      },
    ]);
  });

  it('shows the tool calls of a message whose content is null', () => {
    const toolCalls = [{ id: 'call_1', function: { name: 'lookup', arguments: '{}' } }];
    expect(toChatMessages([{ role: 'assistant', content: null, tool_calls: toolCalls }])).toEqual([
      { role: 'assistant', text: JSON.stringify({ tool_calls: toolCalls }, null, 2) },
    ]);
  });

  it('returns null for other payloads', () => {
    expect(toChatMessages({ order_id: 'A-1' })).toBeNull();
    expect(toChatMessages([{ role: 'user' }, { text: 'no role' }])).toBeNull();
    expect(toChatMessages([])).toBeNull();
    expect(toChatMessages('plain text')).toBeNull();
  });
});
