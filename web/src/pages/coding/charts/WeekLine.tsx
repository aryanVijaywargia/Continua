import { Link } from 'react-router-dom';
import { Diamond, Tick } from './parts';
import { linePaths } from './scale';

export interface WeekPoint {
  key: string;
  /** From 0 to 1. Without one, nothing happened in this week. */
  share?: number;
  /** All of it in words. */
  name: string;
  to: string;
}

/** Something that happened between the first point, 0, and the last one, 1. */
export interface WeekMark {
  at: number;
  text: string;
}

const WIDTH = 600;
const HEIGHT = 120;
/** The top line is never lower, so a small share does not look like a disaster. */
const LOWEST_TOP = 0.4;

/** A share for each week as a line in the color of problems. Each point opens its sessions. */
export function WeekLine({
  label,
  marks = [],
  points,
}: {
  label: string;
  marks?: readonly WeekMark[];
  points: readonly WeekPoint[];
}) {
  const most = Math.max(LOWEST_TOP, ...points.map(({ share = 0 }) => share));
  const top = Math.min(1, Math.ceil(most * 5) / 5);
  const known = points.flatMap(({ share }, index) =>
    share === undefined ? [] : [{ index, share }]
  );
  const left = (index: number) => (points.length > 1 ? index / (points.length - 1) : 1);
  const first = known[0]?.index ?? 0;
  const last = known.at(-1)?.index ?? 0;
  // A week without a session has no share, so the line goes on from the one before.
  let before = 0;
  const values = points.slice(first, last + 1).map(({ share }) => (before = share ?? before));
  const paths = linePaths(values, top, WIDTH, HEIGHT);

  return (
    <div role="group" aria-label={label} className="relative mb-1 ml-[42px] mr-1.5 mt-3 h-[130px]">
      {[0, top / 2, top].map((tick) => (
        <Tick key={tick} at={tick / top}>
          {Math.round(tick * 100)}%
        </Tick>
      ))}
      {marks.map(({ at, text }) => (
        <span
          key={`${at}-${text}`}
          title={text}
          className="absolute inset-y-0 w-[9px] -translate-x-1/2"
          style={{ left: `${at * 100}%` }}
        >
          <span aria-hidden="true" className="absolute inset-y-0 left-1 border-l border-fg-3" />
          <span className="absolute left-px top-[-4px] leading-none">
            <Diamond />
          </span>
          <span className="sr-only">{text}</span>
        </span>
      ))}
      {values.length > 1 ? (
        <svg
          aria-hidden="true"
          viewBox={`0 0 ${WIDTH} ${HEIGHT}`}
          preserveAspectRatio="none"
          className="pointer-events-none absolute inset-y-0 h-full"
          style={{
            left: `${left(first) * 100}%`,
            width: `${(left(last) - left(first)) * 100}%`,
          }}
        >
          <path d={paths.area} fill="var(--alarm)" opacity={0.12} />
          <path
            d={paths.line}
            fill="none"
            stroke="var(--alarm)"
            strokeWidth={2}
            strokeLinejoin="round"
            vectorEffect="non-scaling-stroke"
          />
        </svg>
      ) : null}
      {known.map(({ index, share }) => {
        const { key, name, to } = points[index];
        const size = index === points.length - 1 ? 9 : 5;
        return (
          <Link
            key={key}
            to={to}
            title={name}
            aria-label={name}
            className="group absolute flex h-6 w-6 -translate-x-1/2 translate-y-1/2 items-center justify-center rounded-full"
            style={{
              left: `${left(index) * 100}%`,
              bottom: `${(share / top) * 100}%`,
            }}
          >
            <span
              className="rounded-full bg-alarm shadow-[0_0_0_2px_var(--panel)] group-hover:outline group-hover:outline-[3px] group-hover:outline-line-strong"
              style={{ height: size, width: size }}
            />
          </Link>
        );
      })}
    </div>
  );
}
