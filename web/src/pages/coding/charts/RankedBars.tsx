import type { ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { Bar } from '../kit';

export interface RankedPart {
  id: string;
  name: string;
  /** Tells two parts of the same name apart, such as the folder above. */
  hint?: string;
  color?: string;
  value: number;
}

const ROW = 'block w-full rounded-[6px] px-2 py-1.5 text-left';

/** The parts of a total, the largest first, each with its share of all. A click opens one. */
export function RankedBars({
  onPick,
  parts,
  toOf,
  total,
  write,
}: {
  onPick?: (id: string) => void;
  parts: readonly RankedPart[];
  toOf?: (id: string) => string;
  /** Of all parts, also of those that are not in the list. Without it, no share shows. */
  total?: number;
  write: (value: number) => string;
}) {
  const most = Math.max(1e-9, ...parts.map(({ value }) => value));
  return (
    <ul className="-mx-2 my-0 list-none p-0">
      {parts.map(({ color, hint, id, name, value }) => {
        const content: ReactNode = (
          <>
            <span className="mb-[5px] flex items-baseline gap-2">
              <span className="min-w-0 truncate">{name}</span>
              {hint ? (
                <span className="max-w-[40%] shrink-0 truncate text-xs text-fg-3">{hint}</span>
              ) : null}
              <span className="ml-auto pl-2 font-medium">{write(value)}</span>
              {total ? (
                <span className="w-[34px] text-right text-xs text-fg-3">
                  {Math.round((value / total) * 100)}%
                </span>
              ) : null}
            </span>
            <Bar color={color} share={value / most} />
          </>
        );
        return (
          <li key={id}>
            {onPick ? (
              <button type="button" onClick={() => onPick(id)} className={`${ROW} hover:bg-hover`}>
                {content}
              </button>
            ) : toOf ? (
              <Link to={toOf(id)} className={`${ROW} hover:bg-hover`}>
                {content}
              </Link>
            ) : (
              <span className={ROW}>{content}</span>
            )}
          </li>
        );
      })}
    </ul>
  );
}
