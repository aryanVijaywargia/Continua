import { useCallback, useState } from 'react';

export type TraceColumnId = 'session' | 'steps' | 'duration' | 'tokens' | 'cost' | 'started';

/** Columns the Columns menu can hide. Status and Trace always show. */
export const TRACE_COLUMNS: ReadonlyArray<{
  id: TraceColumnId;
  label: string;
  widthClass: string;
  align: 'left' | 'right';
}> = [
  { id: 'session', label: 'Session', widthClass: 'w-[11%]', align: 'left' },
  { id: 'steps', label: 'Failed steps', widthClass: 'w-[10%]', align: 'left' },
  { id: 'duration', label: 'Duration', widthClass: 'w-[11%]', align: 'right' },
  { id: 'tokens', label: 'Tokens', widthClass: 'w-[9%]', align: 'right' },
  { id: 'cost', label: 'Cost', widthClass: 'w-[8%]', align: 'right' },
  { id: 'started', label: 'Started', widthClass: 'w-[10%]', align: 'right' },
];

const STORAGE_KEY = 'continua.traces.hiddenColumns';

function readHiddenColumns(): Set<TraceColumnId> {
  const stored = window.localStorage.getItem(STORAGE_KEY)?.split(',') ?? [];
  return new Set(
    TRACE_COLUMNS.filter((column) => stored.includes(column.id)).map((column) => column.id)
  );
}

/** Hidden trace-list columns, kept in this browser's local storage. */
export function useHiddenTraceColumns() {
  const [hidden, setHidden] = useState<ReadonlySet<TraceColumnId>>(readHiddenColumns);

  const setColumnHidden = useCallback(
    (id: TraceColumnId, isHidden: boolean) => {
      const next = new Set(hidden);
      if (isHidden) {
        next.add(id);
      } else {
        next.delete(id);
      }
      window.localStorage.setItem(STORAGE_KEY, [...next].join(','));
      setHidden(next);
    },
    [hidden]
  );

  return [hidden, setColumnHidden] as const;
}
