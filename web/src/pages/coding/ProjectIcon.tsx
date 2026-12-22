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
        color: tint,
        height: size,
        width: size,
      }}
    >
      {lettersOf(name)}
    </span>
  );
}
