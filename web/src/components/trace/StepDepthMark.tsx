/**
 * The depth of a step whose indent stops short of it (see `getStepIndent`),
 * so that deep steps keep their place in the hierarchy.
 */
export function StepDepthMark({
  className = '',
  depth,
  id,
}: {
  className?: string;
  depth: number;
  id: string;
}) {
  return (
    <span
      id={id}
      title={`Depth ${depth}`}
      className={`shrink-0 rounded-[3px] border border-line px-1 font-mono text-[10px] tabular-nums text-fg-3 ${className}`}
    >
      <span aria-hidden="true">{depth}</span>
      <span className="sr-only">Depth {depth}</span>
    </span>
  );
}
