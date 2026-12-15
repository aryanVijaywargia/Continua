const KIND_TAGS: Record<string, { label: string; color: string }> = {
  AGENT: { label: 'AGENT', color: 'text-kind-agent' },
  LLM: { label: 'LLM', color: 'text-kind-llm' },
  TOOL: { label: 'TOOL', color: 'text-kind-tool' },
  RETRIEVAL: { label: 'RETR', color: 'text-kind-retr' },
  RETR: { label: 'RETR', color: 'text-kind-retr' },
  EMBEDDING: { label: 'EMBED', color: 'text-kind-embed' },
  EMBED: { label: 'EMBED', color: 'text-kind-embed' },
  GENERATION: { label: 'GEN', color: 'text-kind-llm' },
  EVALUATOR: { label: 'EVAL', color: 'text-fg-2' },
  GUARDRAIL: { label: 'GUARD', color: 'text-fg-2' },
  STATE: { label: 'STATE', color: 'text-kind-state' },
  CHAIN: { label: 'CHAIN', color: 'text-fg-2' },
};

/**
 * The short mono tag for a span kind (LLM, TOOL, RETR, STATE, ...) in its
 * kind color. `boxed` adds the border used in the inspector header.
 */
export function SpanKindTag({
  boxed = false,
  className = '',
  kind,
}: {
  boxed?: boolean;
  className?: string;
  kind: string;
}) {
  const key = kind.toUpperCase();
  const tag = KIND_TAGS[key] ?? { label: key, color: 'text-fg-3' };

  return (
    <span
      data-kind={key}
      className={`font-mono text-[10px] uppercase tracking-[0.04em] ${tag.color} ${
        boxed ? 'rounded-[4px] border border-line-strong px-[5px] py-px' : ''
      } ${className}`}
    >
      {tag.label}
    </span>
  );
}
