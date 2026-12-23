import { useEffect, useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { undoRun, type RunDetail, type UndoPlanItem, type UndoRequest } from '../../api/client';
import { currentUndoItem } from './undoView';
import { useRefreshUndo, useUndoPlan } from './useUndoPlan';

/** The states of a step in a preview that a new undo changes. */
const NEEDS_UNDO: Array<UndoPlanItem['state']> = ['planned', 'manual', 'in_doubt'];

/** The preview of an undo of the selected steps, and what starts it. */
export function useUndoStart(
  run: RunDetail,
  selection: Pick<UndoRequest, 'from_seq' | 'seqs'>,
  {
    enabled = true,
    keepSkipped = false,
    onStarted,
  }: {
    enabled?: boolean;
    /** Leaves out the steps that the user skipped in an earlier undo. */
    keepSkipped?: boolean;
    onStarted?: () => void;
  } = {}
) {
  const refresh = useRefreshUndo();
  // The steps that the user accepted as they stay. A plan that has others now asks again.
  const [accepted, setAccepted] = useState<string | null>(null);
  const current = useUndoPlan(run);
  const plan = current.data;
  const preview = useQuery({
    // The preview changes with the undo of the run.
    queryKey: [
      'journal-run-undo',
      run.id,
      'preview',
      selection,
      plan?.items.map((item) => [item.seq, item.state, item.settled]),
    ],
    queryFn: () => undoRun(run.id, { ...selection, dry_run: true }),
    enabled: enabled && !current.isLoading && !(current.error && !plan),
    gcTime: 0,
    placeholderData: (previous, query) =>
      JSON.stringify(query?.queryKey[3]) === JSON.stringify(selection) ? previous : undefined,
    staleTime: Infinity,
  });
  const isOld = preview.isPlaceholderData;
  // Until the next preview arrives, the undo knows better how far its steps are.
  const now = new Map(isOld ? plan?.items.map((item) => [item.seq, item]) : []);
  const selected = (preview.data?.items ?? []).map((item) => now.get(item.seq) ?? item);
  const isStartedElsewhere =
    !isOld &&
    selected.some(
      (item) =>
        ['queued', 'running', 'failed'].includes(item.state) &&
        !plan?.items.some(({ seq }) => seq === item.seq)
    );
  const { refetch } = current;
  useEffect(() => {
    if (isStartedElsewhere) {
      void refetch();
    }
  }, [isStartedElsewhere, refetch]);
  const items = keepSkipped
    ? selected.filter((item) => !(item.settled && NEEDS_UNDO.includes(item.state)))
    : selected;
  // A request keeps a step of an undo that has not ended as it is.
  const inUndo = plan && currentUndoItem(plan) ? plan.items.map((item) => item.seq) : [];
  const fresh = items.filter((item) => !inUndo.includes(item.seq));
  const cannot = fresh.filter((item) => item.state === 'cannot_undo');
  const cannotSeqs = cannot.map((item) => item.seq).join(' ');
  const hasWork = fresh.some((item) => NEEDS_UNDO.includes(item.state));
  const needsWord = hasWork && cannot.length > 0;
  const mutation = useMutation({
    // The steps that the preview shows: the run can have more by now.
    mutationFn: () =>
      undoRun(run.id, {
        seqs: fresh.map((item) => item.seq),
        acknowledge_cannot_undo: cannot.length > 0,
      }),
    onSettled: refresh,
    onSuccess: (started) => {
      // A preview comes back when the server queued nothing: the run changed since the last one.
      if (!started.dry_run) {
        onStarted?.();
      }
    },
  });
  return {
    accept: (yes: boolean) => setAccepted(yes ? cannotSeqs : null),
    canStart:
      hasWork &&
      !mutation.isPending &&
      !preview.isFetching &&
      (!needsWord || accepted === cannotSeqs),
    cannot,
    error: preview.error ?? (plan ? null : current.error),
    hasAccepted: accepted === cannotSeqs,
    hasWork,
    /** Steps of the selection that are in an undo that has not ended. */
    inUndo: items.length - fresh.length,
    items,
    mutation,
    needsWord,
    plan,
    preview,
    reload: () => void refresh(),
    /** False while a step of the selection holds up a fork that waits for the undo. */
    settled: selected.every((item) => item.settled),
    /** True when a new undo has to undo a step, and not the one that is open. */
    toStart: fresh.some((item) => !item.settled),
  };
}
