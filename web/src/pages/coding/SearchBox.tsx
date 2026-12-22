import { useEffect, useState } from 'react';
import { SearchInput } from '../../components/DebuggerKit';

/** The longest text that the contract allows. */
const MAX_SEARCH = 200;
const SEARCH_DELAY_MS = 250;

/** A search field that gives its text on when the person stops typing. */
export function SearchBox({
  label,
  onChange,
  placeholder,
  value,
  widthClass,
}: {
  label: string;
  onChange: (value: string) => void;
  placeholder: string;
  value: string;
  widthClass: string;
}) {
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
    <SearchInput
      aria-label={label}
      maxLength={MAX_SEARCH}
      placeholder={placeholder}
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onClear={() => setDraft('')}
      widthClass={widthClass}
    />
  );
}
