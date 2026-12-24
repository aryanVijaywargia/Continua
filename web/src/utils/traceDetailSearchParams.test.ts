import { describe, expect, it } from 'vitest';
import {
  parseEventsViewParam,
  parseSectionParam,
  parseSpanParam,
  serializeEventsViewParam,
  serializeSectionParam,
  serializeSpanParam,
} from './traceDetailSearchParams';

describe('traceDetailSearchParams', () => {
  it('parses a present span parameter', () => {
    expect(parseSpanParam(new URLSearchParams('span=abc'))).toBe('abc');
  });

  it('normalizes empty and missing span parameters to null', () => {
    expect(parseSpanParam(new URLSearchParams('span='))).toBeNull();
    expect(parseSpanParam(new URLSearchParams('debug=true'))).toBeNull();
  });

  it('preserves unrelated params when serializing span changes', () => {
    const next = serializeSpanParam(
      new URLSearchParams('debug=true&span=abc'),
      'def'
    );

    expect(next.toString()).toBe('debug=true&span=def');
  });

  it('removes span while preserving unrelated params', () => {
    const next = serializeSpanParam(
      new URLSearchParams('debug=true&span=abc'),
      null
    );

    expect(next.toString()).toBe('debug=true');
  });

  it('parses the tab and reads a missing, empty, or unknown tab as Execution', () => {
    expect(parseSectionParam(new URLSearchParams('tab=events'))).toBe('events');
    expect(parseSectionParam(new URLSearchParams('tab=metrics'))).toBe('metrics');
    expect(parseSectionParam(new URLSearchParams('tab=metrics'))).toBe('metrics');
    expect(parseSectionParam(new URLSearchParams('tab=replay'))).toBe('replay');
    expect(parseSectionParam(new URLSearchParams('view=tree'))).toBe('execution');
    expect(parseSectionParam(new URLSearchParams('tab='))).toBe('execution');
    expect(parseSectionParam(new URLSearchParams('tab=bogus'))).toBe('execution');
  });

  it('writes the tab, and removes it for Execution, while keeping other params', () => {
    const params = new URLSearchParams('span=abc&view=tree');

    expect(serializeSectionParam(params, 'metrics').toString()).toBe(
      'span=abc&view=tree&tab=metrics'
    );
    expect(
      serializeSectionParam(new URLSearchParams('tab=events&span=abc'), 'execution').toString()
    ).toBe('span=abc');
    expect(params.toString()).toBe('span=abc&view=tree');
  });

  it('parses the events view and reads anything but logs as the timeline', () => {
    expect(parseEventsViewParam(new URLSearchParams('events_view=logs'))).toBe('logs');
    expect(parseEventsViewParam(new URLSearchParams('tab=events'))).toBe('timeline');
    expect(parseEventsViewParam(new URLSearchParams('events_view=bogus'))).toBe('timeline');
  });

  it('writes the events view, and removes it for the timeline, while keeping other params', () => {
    expect(
      serializeEventsViewParam(new URLSearchParams('tab=events'), 'logs').toString()
    ).toBe('tab=events&events_view=logs');
    expect(
      serializeEventsViewParam(
        new URLSearchParams('tab=events&events_view=logs'),
        'timeline'
      ).toString()
    ).toBe('tab=events');
  });
});
