import { useEffect, useRef, useState } from 'react';
import { Search, X } from 'lucide-react';

/** The longest text that the contract allows. */
const MAX_SEARCH = 200;
const SEARCH_DELAY_MS = 250;

/** A search field that gives its text on when the person stops typing. */
export function SearchBox({
  label,
  onChange,
  placeholder,
  value,
}: {
  label: string;
  onChange: (value: string) => void;
  placeholder: string;
  value: string;
}) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [draft, setDraft] = useState(value);
  // The value has no space at its end, so writing it back while the person types would eat one.
  useEffect(() => setDraft((current) => (current.trim() === value ? current : value)), [value]);
  useEffect(() => {
    const text = draft.trim();
    if (text === value) return;
    const timer = window.setTimeout(() => onChange(text), SEARCH_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [draft, onChange, value]);

  return (
    <div className="flex h-8 w-full items-center gap-2 rounded-[8px] border border-line-strong bg-raised px-2.5 text-fg-3 focus-within:outline focus-within:outline-2 focus-within:outline-offset-1 focus-within:outline-accent max-md:h-10">
      <Search aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
      <input
        ref={inputRef}
        aria-label={label}
        maxLength={MAX_SEARCH}
        placeholder={placeholder}
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        className="h-full min-w-0 flex-1 bg-transparent text-fg placeholder:text-fg-3 focus-visible:!outline-none"
      />
      {draft ? (
        <button
          type="button"
          aria-label="Empty the search field"
          onClick={() => {
            setDraft('');
            inputRef.current?.focus();
          }}
          className="-mr-1.5 inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-[6px] hover:bg-hover hover:text-fg max-md:h-10 max-md:w-10"
        >
          <X aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      ) : null}
    </div>
  );
}
