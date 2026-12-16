import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { TimelineEvent } from '../../api/client';
import {
  TRACE_ONE,
  buildFetchHandler,
  createDeferredResponse,
  createSpan,
  createTimelineEvent,
  jsonResponse,
  renderTraceRoutes,
  resetTestEntityCounter,
} from '../testUtils';

const CHARGE_ERROR = 'CardError: card_declined';

/** checkout.run → plan, then charge.create failing. TRACE_ONE is a failed trace. */
function createFailedChargeSpans() {
  const at = (seconds: string) => `2026-03-14T10:00:${seconds}Z`;
  return [
    createSpan({
      span_id: 'root',
      name: 'checkout.run',
      kind: 'AGENT',
      status: 'FAILED',
      started_at: at('00.000'),
      ended_at: at('05.000'),
    }),
    createSpan({
      span_id: 'plan',
      name: 'plan',
      kind: 'LLM',
      parent_span_id: 'root',
      started_at: at('01.000'),
      ended_at: at('02.000'),
    }),
    createSpan({
      span_id: 'charge',
      name: 'charge.create',
      kind: 'TOOL',
      parent_span_id: 'root',
      status: 'FAILED',
      error_message: CHARGE_ERROR,
      started_at: at('02.000'),
      ended_at: at('02.500'),
    }),
  ];
}

function createStepEvent(spanId: string, message: string): TimelineEvent {
  return createTimelineEvent({ span_id: spanId, event_type: 'log', message });
}

function timelineResponse(events: TimelineEvent[]) {
  return jsonResponse({ events, trace_status: 'FAILED', has_more: false });
}

let fetchMock: ReturnType<typeof vi.fn>;

function serveTrace(timeline: () => Promise<Response> | Response) {
  fetchMock.mockImplementation(
    buildFetchHandler({
      spans: () => jsonResponse({ spans: createFailedChargeSpans() }),
      timeline,
    })
  );
}

/**
 * Waits for the inspector of the named step. Level 2 is the step's own heading:
 * until the failed step is auto-selected, the trace summary names it at level 3.
 */
async function findStepInspector(stepName: string): Promise<HTMLElement> {
  await screen.findByRole('heading', { level: 2, name: stepName });
  return screen.getByRole('complementary', { name: 'Inspector' });
}

function stepTabs(inspector: HTMLElement): HTMLElement {
  return within(inspector).getByRole('tablist', { name: 'Step inspector' });
}

function selectedStepTab(inspector: HTMLElement): HTMLElement {
  return within(stepTabs(inspector)).getByRole('tab', { selected: true });
}

/** The page's Events section counts every event, so it shows when the timeline has loaded. */
async function waitForTimelineEvents(count: number) {
  const sectionTabs = screen.getByRole('tablist', { name: 'Trace detail sections' });
  await within(sectionTabs).findByRole('tab', { name: `Events ${count}` });
}

beforeEach(() => {
  resetTestEntityCounter();
  fetchMock = vi.fn();
  vi.stubGlobal('fetch', fetchMock);
  localStorage.clear();
});

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

describe('TraceInspector step tabs', () => {
  it('opens a failed step with no events on its Error tab', async () => {
    serveTrace(() => timelineResponse([createStepEvent('plan', 'Planned the charge')]));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const inspector = await findStepInspector('charge.create');
    await waitForTimelineEvents(1);
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Error');
    expect(within(stepTabs(inspector)).getByRole('tab', { name: 'Events 0' })).toBeInTheDocument();
    expect(within(within(inspector).getByRole('tabpanel')).getByText(CHARGE_ERROR)).toBeInTheDocument();
  });

  it('opens a failed step that has events on its Events tab', async () => {
    serveTrace(() => timelineResponse([createStepEvent('charge', 'Card declined by the issuer')]));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const inspector = await findStepInspector('charge.create');
    await waitForTimelineEvents(1);
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Events 1');
    expect(within(inspector).getByText('Card declined by the issuer')).toBeInTheDocument();
  });

  it('opens a step that did not fail on its Payload tab, with no Error tab', async () => {
    serveTrace(() => timelineResponse([createStepEvent('plan', 'Planned the charge')]));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}?span=plan`]);

    const inspector = await findStepInspector('plan');
    await waitForTimelineEvents(1);
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Payload');
    expect(within(stepTabs(inspector)).queryByRole('tab', { name: 'Error' })).not.toBeInTheDocument();
  });

  it('moves a failed step to its Events tab when its events load after the first render', async () => {
    const timeline = createDeferredResponse();
    serveTrace(() => timeline.promise);

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const inspector = await findStepInspector('charge.create');
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Error');

    timeline.resolve(timelineResponse([createStepEvent('charge', 'Card declined by the issuer')]));

    await waitFor(() => expect(selectedStepTab(inspector)).toHaveAccessibleName('Events 1'));
  });

  it.each(['Payload', 'Error'])(
    'keeps the %s tab the user picked when the step events load later',
    async (pickedTab) => {
      const user = userEvent.setup();
      const timeline = createDeferredResponse();
      serveTrace(() => timeline.promise);

      renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

      const inspector = await findStepInspector('charge.create');
      await user.click(within(stepTabs(inspector)).getByRole('tab', { name: pickedTab }));

      timeline.resolve(timelineResponse([createStepEvent('charge', 'Card declined by the issuer')]));

      await within(stepTabs(inspector)).findByRole('tab', { name: 'Events 1' });
      expect(selectedStepTab(inspector)).toHaveAccessibleName(pickedTab);
    }
  );

  it('opens each newly selected step on its own default tab', async () => {
    const user = userEvent.setup();
    serveTrace(() => timelineResponse([]));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    let inspector = await findStepInspector('charge.create');
    await user.click(within(stepTabs(inspector)).getByRole('tab', { name: 'Attributes' }));

    await user.click(screen.getByRole('button', { name: 'Select step plan' }));
    inspector = await findStepInspector('plan');
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Payload');

    await user.click(screen.getByRole('button', { name: 'Select step charge.create' }));
    inspector = await findStepInspector('charge.create');
    expect(selectedStepTab(inspector)).toHaveAccessibleName('Error');
  });

  it('shows the events load error, not "none recorded", on the Events and State diff tabs', async () => {
    const user = userEvent.setup();
    serveTrace(() => jsonResponse({ code: 'internal', message: 'boom' }, 500));

    renderTraceRoutes([`/traces/${TRACE_ONE.id}`]);

    const inspector = await findStepInspector('charge.create');
    await user.click(within(stepTabs(inspector)).getByRole('tab', { name: 'Events' }));
    expect(await within(inspector).findByRole('alert')).toHaveTextContent(
      'Error loading events: boom'
    );
    expect(within(inspector).queryByText(/No events were recorded/)).not.toBeInTheDocument();

    await user.click(within(stepTabs(inspector)).getByRole('tab', { name: 'State diff' }));
    expect(within(inspector).getByRole('alert')).toHaveTextContent('Error loading events: boom');
    expect(within(inspector).queryByText(/No state changes were recorded/)).not.toBeInTheDocument();
  });
});
