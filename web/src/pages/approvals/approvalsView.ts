import { queryOptions } from '@tanstack/react-query';
import {
  ApiError,
  fetchPendingGateCount,
  type Gate,
  type GateKind,
} from '../../api/client';
import { formatDuration } from '../../utils/format';
import { indentedJson } from '../../utils/safeJson';
import { JOURNAL_GATES_KEY } from '../journalRuns/useGateDecision';

/** The most gates that the page lists. The others come when these are decided. */
export const MAX_LISTED_GATES = 100;

/** The badge is on every page, so it asks less often than the list. */
const PENDING_COUNT_POLL_MS = 10_000;

/** A verdict that a card takes without the dialog. */
export type CardVerdict = 'approve' | 'reject';

/**
 * What a card offers without the dialog, and the name of its button for the rest. A call in doubt
 * has no button that runs it: a click by mistake would make the write a second time.
 */
export const CARD_ACTIONS: Record<GateKind, { verdicts: readonly CardVerdict[]; more: string }> = {
  approval: { verdicts: ['approve', 'reject'], more: 'Decide with a comment…' },
  divergence: { verdicts: ['approve', 'reject'], more: 'Other choices…' },
  in_doubt: { verdicts: ['reject'], more: 'Other choices…' },
};

/** True on a server that stores its data in Postgres: it has no journal and no gates. */
export function hasNoGates(error: unknown): boolean {
  return error instanceof ApiError && error.status === 501;
}

/**
 * The count of the navigation badge. A server without gates, or one that refuses this console,
 * says so once: no poll, mount or focus asks again.
 */
export function pendingGateCountOptions(projectId: string | undefined) {
  const canAnswer = (query: { state: { error: unknown } }) => {
    const { error } = query.state;
    return !hasNoGates(error) && !(error instanceof ApiError && error.status === 403);
  };
  return queryOptions({
    queryKey: [...JOURNAL_GATES_KEY, 'count', projectId ?? null],
    queryFn: fetchPendingGateCount,
    refetchInterval: (query) => (canAnswer(query) ? PENDING_COUNT_POLL_MS : false),
    refetchOnReconnect: canAnswer,
    refetchOnWindowFocus: canAnswer,
    retryOnMount: canAnswer,
  });
}

/** The time until the gate expires: "23h 59m", "42s". */
export function formatTimeLeft(gate: Gate, nowMs: number): string {
  const left = Math.max(0, Date.parse(gate.expires_at) - nowMs);
  return left < 60_000 ? `${Math.ceil(left / 1000)}s` : formatDuration(left);
}

/**
 * The gates that the page has shown, with those of a new read: first the one that expires first,
 * as the server orders them. A gate that is no longer in the list keeps its place, so that no
 * other one moves under the pointer.
 */
export function mergeGates(shown: Gate[], listed: Gate[]): Gate[] {
  const gates = new Map([...shown, ...listed].map((gate) => [gate.id, gate]));
  return [...gates.values()].sort(
    (a, b) =>
      Date.parse(a.expires_at) - Date.parse(b.expires_at) ||
      Date.parse(b.requested_at) - Date.parse(a.requested_at) ||
      a.id.localeCompare(b.id)
  );
}

const PREVIEW_LINES = 16;
const PREVIEW_CHARACTERS = 1200;

/** The start of a value as JSON text, and whether the text leaves something out. */
export function previewJson(value: unknown): { text: string; isCut: boolean } {
  const all = indentedJson(value);
  const text = all.split('\n', PREVIEW_LINES).join('\n').slice(0, PREVIEW_CHARACTERS);
  return { text, isCut: text.length < all.length };
}
