import { act, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  SESSION_COMPARE,
  SESSION_EXTERNAL_ID,
  SESSION_ID,
  SESSION_ONE,
  TRACE_DETAIL,
  TRACE_ONE,
  buildFetchHandler,
  createDeferredResponse,
  jsonResponse,
  renderTraceRoutes,
} from './testUtils';

let fetchMock: ReturnType<typeof vi.fn>;

beforeEach(() => {
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('page titles', () => {
  it('names the traces page, then the trace it opens', async () => {
    const deferredTrace = createDeferredResponse();
    fetchMock.mockImplementation(buildFetchHandler({ detail: () => deferredTrace.promise }));

    const { router } = renderTraceRoutes(['/traces']);
    await waitFor(() => expect(document.title).toBe('Traces · Continua'));

    await act(() => router.navigate(`/traces/${TRACE_ONE.id}`));
    await waitFor(() => expect(document.title).toBe('Trace · Continua'));

    deferredTrace.resolve(jsonResponse(TRACE_DETAIL));
    await waitFor(() => expect(document.title).toBe('Checkout Trace · Trace · Continua'));
  });

  it('uses the unnamed-trace wording for a blank trace name', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({ detail: () => jsonResponse({ ...TRACE_DETAIL, name: ' \n\t ' }) })
    );

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    await waitFor(() => expect(document.title).toBe('Unnamed trace · Trace · Continua'));
  });

  it('names a session by its name, else by its external ID', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse({ ...SESSION_ONE, name: 'Refund\nflow' }),
      })
    );
    const { unmount } = renderTraceRoutes([`/sessions/${SESSION_ID}`]);
    await waitFor(() => expect(document.title).toBe('Refund flow · Session · Continua'));
    unmount();
    expect(document.title).toBe('Continua');

    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse({ ...SESSION_ONE, name: undefined }),
      })
    );
    renderTraceRoutes([`/sessions/${SESSION_ID}`]);
    await waitFor(() =>
      expect(document.title).toBe(`${SESSION_EXTERNAL_ID} · Session · Continua`)
    );
  });

  it('uses the unnamed-session wording for a session with a blank name and external ID (#674)', async () => {
    const blankSession = { ...SESSION_ONE, name: ' ', external_id: '   ' };
    fetchMock.mockImplementation(
      buildFetchHandler({
        sessionDetail: () => jsonResponse(blankSession),
        sessionCompare: () =>
          jsonResponse({ ...SESSION_COMPARE, session: { ...SESSION_COMPARE.session, ...blankSession } }),
      })
    );
    const { unmount } = renderTraceRoutes([`/sessions/${SESSION_ID}`]);
    await waitFor(() => expect(document.title).toBe('Unnamed session · Session · Continua'));
    unmount();

    renderTraceRoutes([
      `/sessions/${SESSION_ID}/compare?baseline_trace_id=${SESSION_COMPARE.baseline.id}&candidate_trace_id=${SESSION_COMPARE.candidate.id}`,
    ]);
    await waitFor(() => expect(document.title).toBe('Compare · Unnamed session · Continua'));
  });

  it('names the compare page by its session', async () => {
    fetchMock.mockImplementation(
      buildFetchHandler({ sessionCompare: () => jsonResponse(SESSION_COMPARE) })
    );

    renderTraceRoutes([
      `/sessions/${SESSION_ID}/compare?baseline_trace_id=${SESSION_COMPARE.baseline.id}&candidate_trace_id=${SESSION_COMPARE.candidate.id}`,
    ]);

    await waitFor(() => expect(document.title).toBe('Compare · Checkout Session · Continua'));
  });
});
