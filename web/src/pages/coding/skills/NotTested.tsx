/** No model has a result yet, so this is the only mark that the pages have. */
export function NotTested({ quiet = false }: { quiet?: boolean }) {
  return (
    <span className="inline-flex items-center gap-1.5 whitespace-nowrap" title="not tested">
      <span
        aria-hidden="true"
        className="h-[9px] w-[9px] shrink-0 rounded-full border-[1.5px] border-fg-3 opacity-60"
      />
      <span className={quiet ? 'sr-only' : ''}>not tested</span>
    </span>
  );
}
