import { useMutation, useQueryClient } from '@tanstack/react-query';
import { closedGateOf, decideGate, type Gate, type GateDecisionRequest } from '../../api/client';

/** The lists of gates, of every page that shows one. */
export const JOURNAL_GATES_KEY = ['journal-gates'];

/** One gate, as the last read or decision of it has it. */
export function journalGateKey(gateId: string): string[] {
  return ['journal-gate', gateId];
}

export function newDecisionId(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID();
  }
  return `decision-${Date.now()}-${Math.random().toString(16).slice(2)}`;
}

/**
 * Sends the decision on a gate. The gate that the server answers goes into the cache, also the
 * one of a 409: somebody else decided first, or the gate expired.
 */
export function useGateDecision(gate: Gate, onDecided?: () => void) {
  const queryClient = useQueryClient();
  const store = (stored: Gate) => queryClient.setQueryData(journalGateKey(gate.id), stored);
  return useMutation({
    // The server is on this machine, so it is there without a network too.
    networkMode: 'always',
    mutationFn: (request: GateDecisionRequest) => decideGate(gate.id, request),
    onSuccess: (stored) => {
      store(stored);
      onDecided?.();
    },
    onError: (error) => {
      const stored = closedGateOf(error);
      if (stored) {
        store(stored);
      }
    },
    onSettled: () =>
      Promise.all(
        [['journal-run'], ['journal-run-undo'], JOURNAL_GATES_KEY].map((queryKey) =>
          queryClient.invalidateQueries({ queryKey })
        )
      ),
  });
}
