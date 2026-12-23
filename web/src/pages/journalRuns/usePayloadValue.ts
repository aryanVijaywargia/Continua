import { useQuery } from '@tanstack/react-query';
import {
  fetchGate,
  fetchJournalPayload,
  fetchRunStep,
  type Gate,
  type PayloadRef,
  type RunStep,
  type UndoPlanItem,
} from '../../api/client';

/**
 * The arguments of a step, those that it ran with after an edit, or its result. A run that the page polls has no values, so this
 * loads the step, or the payload that the journal stores by hash. `value` is undefined while
 * it loads, and when the step has no such value.
 */
export function useStepValue(step: RunStep | undefined, field: 'input' | 'effective_input' | 'output') {
  return usePayloadValue(
    step?.[field],
    // A step gets a result when its status changes, or when it runs again.
    ['journal-step', step?.run_id, step?.seq, step?.status, step?.attempt, field],
    async () => (await fetchRunStep(step!.run_id, step!.seq))[field]
  );
}

/** The arguments of the call that waits on the gate, as useStepValue gives those of a step. */
export function useGateInput(gate: Gate) {
  return usePayloadValue(
    gate.input,
    ['journal-gate-input', gate.id],
    async () => (await fetchGate(gate.id)).input
  );
}

/** The arguments that the approval of the gate put in the place of those of the call. */
export function useGateEdits(gate: Gate) {
  return usePayloadValue(
    gate.decision?.edited_args,
    ['journal-gate-edits', gate.id],
    async () => (await fetchGate(gate.id)).decision?.edited_args
  );
}

/** The arguments of the call that undoes the item's step. The plan has a large value by its hash. */
export function useUndoArgs(item: UndoPlanItem) {
  const args = item.undo_spec?.args;
  return usePayloadValue(args, ['journal-undo-args', item.seq], () => Promise.resolve(args));
}

/** The value of ref: its inline one, or the one that its hash names, or the one of load. */
function usePayloadValue(
  ref: PayloadRef | undefined,
  key: unknown[],
  load: () => Promise<PayloadRef | undefined>
) {
  const sha256 = ref?.sha256;
  const inline = ref !== undefined && ref.value !== undefined;
  const query = useQuery({
    queryKey: sha256 === undefined ? key : ['journal-payload', sha256],
    queryFn: async () => {
      if (sha256 !== undefined) {
        return fetchJournalPayload(sha256);
      }
      const loaded = await load();
      if (!loaded) {
        throw new Error('This value changed. Open it again.');
      }
      return loaded.sha256 === undefined ? loaded.value : fetchJournalPayload(loaded.sha256);
    },
    enabled: ref !== undefined && !inline,
    // A recorded value never changes.
    staleTime: Infinity,
  });
  if (!ref || inline) {
    return { error: null, loading: false, value: ref?.value };
  }
  return { error: query.error, loading: query.isPending, value: query.data };
}
