import { useState } from 'react';
import { useMutation, useQuery } from '@tanstack/react-query';
import { undoRun, type RunDetail, type UndoRequest } from '../../api/client';
import { currentUndoItem } from './undoView';
import { useRefreshUndo, useUndoPlan } from './useUndoPlan';

/** The preview of an undo of the selected steps, and what starts it. */
export function useUndoStart(
  run: RunDetail,
  selection: Pick<UndoRequest, 'from_seq' | 'seqs'>,
  { enabled = true, onStarted }: { enabled?: boolean; onStarted?: () => void } = {}
) {
  const refresh = useRefreshUndo();
  // The steps that the user accepted as they stay. A plan that has others now asks again.
  const [accepted, setAccepted] = useState<string | null>(null);
  const current = useUndoPlan(run);
  const plan = current.data;
  const preview = useQuery({
    queryKey: ['journal-run-undo', run.id, 'preview', selection],
    queryFn: () => undoRun(run.id, { ...selection, dry_run: true }),
    enabled,
    gcTime: 0,
    staleTime: Infinity,
  });
  const items = preview.data?.items ?? [];
  // A request keeps a step of an undo that has not ended as it is.
  const inUndo = plan && currentUndoItem(plan) ? plan.items.map((item) => item.seq) : [];
  const fresh = items.filter((item) => !inUndo.includes(item.seq));
  const cannot = fresh.filter((item) => item.state === 'cannot_undo');
  const cannotSeqs = cannot.map((item) => item.seq).join(' ');
  const hasWork = fresh.some((item) => ['planned', 'manual', 'in_doubt'].includes(item.state));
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
    error: preview.error ?? current.error,
    hasAccepted: accepted === cannotSeqs,
    hasWork,
    /** Steps of the selection that are in an undo that has not ended. */
    inUndo: items.length - fresh.length,
    items,
    mutation,
    needsWord,
    plan,
    preview,
  };
}
