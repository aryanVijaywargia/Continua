import { useState, type ReactNode } from 'react';
import type { UndoPlanItem } from '../../api/client';
import { JsonViewer } from '../../components/JsonViewer';
import { StatusPill } from '../../components/ui/StatusPill';
import { queryErrorMessage } from '../traceDetail/queryError';
import { undoCallName, undoItemName } from './undoView';
import { useUndoArgs } from './usePayloadValue';

/** The items of an undo in the order in which they run, each with what undoes it. */
export function UndoItems({
  actions,
  items,
  label,
}: {
  /** The controls of an item. */
  actions?: (item: UndoPlanItem) => ReactNode;
  items: UndoPlanItem[];
  label: string;
}) {
  return (
    <ol aria-label={label} className="m-0 grid list-none gap-2 p-0 text-xs">
      {items.map((item) => (
        <li
          key={item.seq}
          className={`grid gap-1 rounded-[3px] border px-3 py-2 ${
            item.blocks_plan ? 'border-warn-line bg-warn-bg' : 'border-line'
          }`}
        >
          <div className="flex flex-wrap items-center gap-2">
            <span className="min-w-0 font-mono [overflow-wrap:anywhere]">
              {item.seq} {undoItemName(item)}
            </span>
            <StatusPill className="ml-auto text-xs" status={item.state} />
          </div>
          <UndoItemDetails item={item} />
          {actions?.(item)}
        </li>
      ))}
    </ol>
  );
}

function UndoItemDetails({ item }: { item: UndoPlanItem }) {
  const call = undoCallName(item);
  const [open, setOpen] = useState(false);
  const texts = new Set([item.instruction, item.reason].filter(Boolean));
  return (
    <>
      {call ? (
        <details onToggle={(event) => setOpen(event.currentTarget.open)}>
          <summary className="cursor-pointer text-fg-2">
            Calls <span className="font-mono [overflow-wrap:anywhere]">{call}</span>
          </summary>
          {open ? <UndoArguments item={item} /> : null}
        </details>
      ) : null}
      {[...texts].map((text) => (
        <span key={text} className="whitespace-pre-wrap text-fg-2 [overflow-wrap:anywhere]">
          {text}
        </span>
      ))}
      {item.note ? (
        <span className="whitespace-pre-wrap text-fg-2 [overflow-wrap:anywhere]">
          Your note: {item.note}
        </span>
      ) : null}
    </>
  );
}

function UndoArguments({ item }: { item: UndoPlanItem }) {
  const args = useUndoArgs(item);
  if (args.error) {
    return (
      <p className="m-0 text-err">Could not load the arguments: {queryErrorMessage(args.error)}</p>
    );
  }
  return args.loading ? (
    <p className="m-0 text-fg-2">Loading the arguments…</p>
  ) : (
    <JsonViewer className="mt-1 max-h-56 overflow-y-auto" data={args.value} />
  );
}
