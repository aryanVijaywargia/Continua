import { lettersOf } from './projectLook';

/** The icon of a project. Its name always stands beside it. */
export function ProjectIcon({
  name,
  size = 16,
  tint,
}: {
  name: string;
  size?: number;
  tint: string;
}) {
  return (
    <span
      aria-hidden="true"
      className="inline-flex shrink-0 items-center justify-center rounded-[25%] font-mono text-[8px] font-bold leading-none tracking-[-0.02em]"
      style={{
        background: `color-mix(in srgb, ${tint} 17%, transparent)`,
        color: `color-mix(in srgb, ${tint}, var(--letters))`,
        height: size,
        width: size,
      }}
    >
      {lettersOf(name)}
    </span>
  );
}

/** The name of a project, with what tells it from another one of the same name. */
export function ProjectName({ hint, name }: { hint?: string; name: string }) {
  return (
    <>
      <span className="min-w-0 truncate">{name}</span>
      {hint ? (
        <span className="max-w-[45%] shrink-0 truncate text-xs font-normal text-fg-3">{hint}</span>
      ) : null}
    </>
  );
}
