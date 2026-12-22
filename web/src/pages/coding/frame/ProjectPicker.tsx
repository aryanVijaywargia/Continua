import { useState } from 'react';
import { Check } from 'lucide-react';
import { useCodingFacets, useProjectCounts } from '../queries';
import { Label } from '../kit';
import { useCodingView } from '../view';

/** With more projects than this, the list scrolls and has a field to find one. */
const MANY = 8;

/** The projects: tick some to combine them, or click a name to see only that one. */
export function ProjectPicker() {
  const { projects: chosen, query, setProjects } = useCodingView();
  const known = useCodingFacets().data?.repositories ?? [];
  const counts = useProjectCounts(query);
  const [filter, setFilter] = useState('');
  const all = known.map(({ value }) => value);
  const isOn = (id: string) => chosen.length === 0 || chosen.includes(id);
  /** All of them ticked, or none, is the same as no filter. */
  const choose = (ids: readonly string[]) =>
    setProjects(all.every((id) => ids.includes(id)) ? [] : ids);
  const toggle = (id: string) =>
    choose(isOn(id) ? all.filter((other) => other !== id && isOn(other)) : [...chosen, id]);
  const showOnly = (id: string) =>
    setProjects(chosen.length === 1 && chosen[0] === id ? [] : [id]);

  if (known.length === 0) return null;
  const text = filter.trim().toLowerCase();
  const shown = known.filter(({ label, value }) => (label ?? value).toLowerCase().includes(text));

  return (
    <div role="group" aria-label="Projects" className="flex flex-col gap-0.5">
      <div className="mb-1 flex items-center justify-between pl-2.5 pr-1.5">
        <Label as="div">Projects</Label>
        <button
          type="button"
          aria-pressed={chosen.length === 0}
          onClick={() => setProjects([])}
          className="rounded-[6px] border border-transparent px-2 py-0.5 text-[12.5px] font-semibold text-accent hover:underline aria-pressed:border-line-strong aria-pressed:bg-raised aria-pressed:text-fg max-md:py-2"
        >
          All
        </button>
      </div>
      {known.length > MANY ? (
        <input
          type="search"
          aria-label="Find a project"
          placeholder="Find a project"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
          className="mx-2 mb-1.5 rounded-[7px] border border-line-strong bg-raised px-2.5 py-1 text-[13px] placeholder:text-fg-3"
        />
      ) : null}
      <ul className="m-0 max-h-[290px] list-none overflow-y-auto p-0">
        {shown.map(({ label, value }) => {
          const name = label ?? value;
          return (
            <li key={value} className="flex items-center gap-2 pl-2.5 pr-2">
              <label className="relative -m-1.5 inline-flex shrink-0 cursor-pointer p-1.5 max-md:-m-3 max-md:p-3">
                <input
                  type="checkbox"
                  aria-label={`Include ${name}`}
                  checked={isOn(value)}
                  onChange={() => toggle(value)}
                  className="h-4 w-4 cursor-pointer appearance-none rounded-[4px] border border-line-strong bg-raised checked:border-accent checked:bg-accent"
                />
                <Check
                  aria-hidden="true"
                  strokeWidth={3}
                  className={`pointer-events-none absolute left-[8px] top-[8px] h-3 w-3 text-accent-on max-md:left-[14px] max-md:top-[14px] ${isOn(value) ? '' : 'hidden'}`}
                />
              </label>
              <button
                type="button"
                title={`Show only ${name}`}
                onClick={() => showOnly(value)}
                className={`min-h-[32px] min-w-0 flex-1 truncate text-left font-semibold hover:underline max-md:min-h-[42px] ${
                  isOn(value) ? 'text-fg' : 'text-fg-3'
                }`}
              >
                {name}
              </button>
              <span className="text-right text-[12.5px] tabular-nums text-fg-3">
                {counts?.get(value) ?? (counts ? 0 : '')}
              </span>
            </li>
          );
        })}
      </ul>
      <p className="m-0 px-2.5 pt-1.5 text-[12.5px] leading-[1.4] text-fg-3">
        Tick boxes to combine projects. Click a name to see only that one.
      </p>
    </div>
  );
}
