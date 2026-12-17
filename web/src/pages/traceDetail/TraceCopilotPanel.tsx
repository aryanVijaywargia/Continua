import { useMemo } from 'react';
import { CopilotPanel } from '../../components/ai/CopilotPanel';
import { stepLabel } from '../../utils/format';
import { copilotStarters } from './copilotStarters';
import { useTraceDetailWorkspace } from './traceDetailWorkspaceContext';

/** The copilot of the open trace, which also knows the selected step. */
export function TraceCopilotPanel({
  initialDraft,
  onClose,
  onDraftChange,
  onOpenStep,
}: {
  initialDraft?: string;
  onClose: () => void;
  onDraftChange: (draft: string) => void;
  onOpenStep: (spanId: string) => void;
}) {
  const { projectId, selectedSpan, timelineStatus, trace } = useTraceDetailWorkspace();
  const openRecord = useMemo(
    () => ({ id: trace.id, onSelectSpan: onOpenStep }),
    [onOpenStep, trace.id]
  );

  return (
    <CopilotPanel
      context={selectedSpan ? { trace_id: trace.id, span_id: selectedSpan.span_id } : undefined}
      initialDraft={initialDraft}
      note={selectedSpan ? `Selected step: ${stepLabel(selectedSpan.name)}` : undefined}
      openRecord={openRecord}
      projectId={projectId}
      scope={{ kind: 'trace', id: trace.id }}
      starters={copilotStarters(timelineStatus ?? trace.status, trace.engine?.status)}
      onClose={onClose}
      onDraftChange={onDraftChange}
    />
  );
}
