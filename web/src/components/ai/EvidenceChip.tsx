import { Link } from 'react-router-dom';
import type { AIEntity } from '../../api/client';
import { shortId } from '../../utils/format';

/** The trace that the page shows, and how to select one of its steps. */
export interface OpenTrace {
  id: string;
  onSelectSpan: (spanId: string) => void;
}

const KIND_LABELS: Record<AIEntity['kind'], string> = {
  trace: 'Trace',
  span: 'Step',
  session: 'Session',
  run: 'Run',
};

const CHIP_CLASS =
  'mx-0.5 inline-flex max-w-full items-baseline gap-1 rounded-[3px] border border-line-strong bg-panel px-1.5 align-baseline text-xs leading-[18px]';
const ACTIVE_CHIP_CLASS = `${CHIP_CLASS} cursor-pointer text-accent hover:bg-accent-bg`;

/**
 * A citation that the server checked. A step of the open trace is selected in
 * place, the open trace itself needs no link, and the rest link to their page.
 */
export function EvidenceChip({ entity, openTrace }: { entity: AIEntity; openTrace?: OpenTrace }) {
  const content = (
    <>
      <span className="shrink-0 text-[11px] text-fg-3">{KIND_LABELS[entity.kind]}</span>
      <bdi className="truncate font-medium">{entity.name || shortId(entity.id)}</bdi>
      {entity.status?.toLowerCase() === 'failed' ? (
        <span className="shrink-0 text-[11px] text-err">failed</span>
      ) : null}
    </>
  );

  if (openTrace && entity.kind === 'span' && entity.trace_id === openTrace.id) {
    return (
      <button
        type="button"
        className={ACTIVE_CHIP_CLASS}
        title={entity.id}
        onClick={() => openTrace.onSelectSpan(entity.id)}
      >
        {content}
      </button>
    );
  }
  if (
    openTrace &&
    (entity.id === openTrace.id || (entity.kind === 'run' && entity.trace_id === openTrace.id))
  ) {
    return (
      <span className={CHIP_CLASS} title={entity.id}>
        {content}
      </span>
    );
  }
  return (
    <Link className={ACTIVE_CHIP_CLASS} title={entity.id} to={entity.url}>
      {content}
    </Link>
  );
}
