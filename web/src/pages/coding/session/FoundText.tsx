import { useEffect, useRef } from 'react';

/** A text with the first place of `q` marked and in view. */
export function FoundText({
  place,
  scrollTo,
  text,
}: {
  place: RegExpExecArray;
  /** Brings the mark into view. The caller knows what scrolls. */
  scrollTo: (mark: HTMLElement) => void;
  text: string;
}) {
  const markRef = useRef<HTMLElement>(null);
  const scroll = useRef(scrollTo);
  scroll.current = scrollTo;
  const [found] = place;
  const { index } = place;
  useEffect(() => {
    if (markRef.current) scroll.current(markRef.current);
  }, [found, index, text]);
  return (
    <>
      {text.slice(0, index)}
      <mark ref={markRef} className="bg-sel font-medium text-fg">
        {found}
      </mark>
      {text.slice(index + found.length)}
    </>
  );
}
