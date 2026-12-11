import type { InputHTMLAttributes } from 'react';

/** A labelled single-line input in the Settings style (mono value, label above). */
export function TextField({
  label,
  ...inputProps
}: { label: string } & Omit<InputHTMLAttributes<HTMLInputElement>, 'className'>) {
  return (
    <label className="flex min-w-0 flex-[1_1_220px] flex-col gap-1 text-xs text-fg-2">
      {label}
      <input
        {...inputProps}
        className="w-full min-w-0 rounded-[3px] border border-line-strong bg-panel px-[9px] py-[7px] font-mono text-[13px] text-fg placeholder:text-fg-3 aria-[invalid=true]:border-err"
      />
    </label>
  );
}
