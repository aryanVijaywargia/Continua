import { useEffect, useRef } from 'react';

const placeIn = (text: string, part: string) =>
  new RegExp(part.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'i').exec(text);

/** The first place of a found text. A JSON text has a quote or a line end in its escaped form. */
export const findPlace = (text: string, q: string) =>
  q ? (placeIn(text, q) ?? placeIn(text, JSON.stringify(q).slice(1, -1))) : null;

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
