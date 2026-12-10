/** A row of joined buttons where exactly one option is pressed. */
export function SegmentedToggle<T extends string>({
  label,
  onChange,
  options,
  value,
}: {
  label: string;
  onChange: (value: T) => void;
  options: ReadonlyArray<readonly [T, string]>;
  value: T;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex overflow-hidden rounded-[3px] border border-line-strong text-xs"
    >
      {options.map(([id, optionLabel], index) => (
        <button
          key={id}
          type="button"
          aria-pressed={value === id}
          onClick={() => onChange(id)}
          className={`h-[26px] px-2.5 ${index > 0 ? 'border-l border-line-strong' : ''} ${
            value === id ? 'bg-sel font-semibold text-fg' : 'text-fg-2 hover:bg-hover hover:text-fg'
          }`}
        >
          {optionLabel}
        </button>
      ))}
    </div>
  );
}
