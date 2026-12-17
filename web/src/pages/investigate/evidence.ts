import type { AIEntity } from '../../api/client';
import { entityKey, type AIRunView, type AIToolCall } from '../../components/ai/aiRunView';
import { toCsv } from '../../utils/csv';

/** One record that the run read or cited. */
export interface EvidenceRow {
  key: string;
  entity: AIEntity;
  cited: boolean;
  /** The numbers of the steps whose results name it. None when an earlier answer read it. */
  steps: number[];
}

export const KIND_LABELS: Record<AIEntity['kind'], string> = {
  trace: 'Trace',
  span: 'Step',
  session: 'Session',
  run: 'Run',
};

/** The tool calls of a run in their order. The number of a step is its place here, from 1. */
export function toolCalls(view: AIRunView): AIToolCall[] {
  return view.parts.flatMap((part) => (part.kind === 'tools' ? part.calls : []));
}

/** The records of a run: first the cited ones, then the ones that it only read. */
export function collectEvidence(view: AIRunView): EvidenceRow[] {
  const rows = new Map<string, EvidenceRow>();
  view.evidence.forEach((entity, key) => rows.set(key, { key, entity, cited: true, steps: [] }));
  toolCalls(view).forEach(({ entities }, index) =>
    entities.forEach((entity) => {
      const key = entityKey(entity);
      const row = rows.get(key);
      if (!row) {
        rows.set(key, { key, entity, cited: false, steps: [index + 1] });
        return;
      }
      row.steps.push(index + 1);
      // Not every result has the name and the status.
      row.entity = {
        ...row.entity,
        name: entity.name || row.entity.name,
        status: entity.status || row.entity.status,
      };
    })
  );
  return [...rows.values()];
}

export function describeSteps({ steps }: EvidenceRow): string {
  return steps.length > 0 ? steps.join(', ') : 'Earlier answer';
}

/** The columns of the evidence table as CSV: nothing that the table does not show. */
export function evidenceCsv(rows: EvidenceRow[]): string {
  return toCsv([
    ['Kind', 'Name', 'ID', 'Trace ID', 'Status', 'Cited', 'Read in step'],
    ...rows.map((row) => [
      KIND_LABELS[row.entity.kind],
      row.entity.name ?? '',
      row.entity.id,
      row.entity.trace_id ?? '',
      row.entity.status ?? '',
      row.cited ? 'Yes' : 'No',
      describeSteps(row),
    ]),
  ]);
}
