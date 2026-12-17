import { Link, useLocation } from 'react-router-dom';
import type { AIEntity } from '../../api/client';
import { shortId } from '../../utils/format';
import { KIND_LABELS } from './aiRunView';

/** The trace or session that the page shows. A trace also selects its steps. */
export interface OpenRecord {
  id: string;
  onSelectSpan?: (spanId: string) => void;
}

const CHIP_CLASS =
  'mx-0.5 inline-flex max-w-full items-baseline gap-1 rounded-[3px] border border-line-strong bg-panel px-1.5 align-baseline text-xs leading-[18px]';
const ACTIVE_CHIP_CLASS = `${CHIP_CLASS} cursor-pointer text-accent hover:bg-accent-bg`;

/**
 * A citation that the server checked. A step of the open trace is selected in
 * place, the open record itself needs no link, and the rest link to their page.
 */
export function EvidenceChip({
  entity,
  openRecord,
}: {
  entity: AIEntity;
  openRecord?: OpenRecord;
}) {
  const { pathname, search } = useLocation();
  // Steps of two traces often have the same name, and this tells them apart.
  const title =
    entity.kind === 'span' && entity.trace_id !== openRecord?.id
      ? `${entity.id} in trace ${entity.trace_id}`
      : entity.id;
  const content = (
    <>
      <span className="shrink-0 text-[11px] text-fg-3">{KIND_LABELS[entity.kind]}</span>
      <bdi className="truncate font-medium">{entity.name || shortId(entity.id)}</bdi>
      {entity.status?.toLowerCase() === 'failed' ? (
        <span className="shrink-0 text-[11px] text-err">failed</span>
      ) : null}
    </>
  );

  const onSelectSpan = openRecord?.onSelectSpan;
  if (onSelectSpan && entity.kind === 'span' && entity.trace_id === openRecord.id) {
    return (
      <button
        type="button"
        className={ACTIVE_CHIP_CLASS}
        title={title}
        onClick={() => onSelectSpan(entity.id)}
      >
        {content}
      </button>
    );
  }
  if (
    openRecord &&
    (entity.id === openRecord.id || (entity.kind === 'run' && entity.trace_id === openRecord.id))
  ) {
    return (
      <span className={CHIP_CLASS} title={title}>
        {content}
      </span>
    );
  }
  return (
    <Link
      className={ACTIVE_CHIP_CLASS}
      state={{ returnTo: `${pathname}${search}`, openStep: entity.kind === 'span' }}
      title={title}
      to={entity.url}
    >
      {content}
    </Link>
  );
}
