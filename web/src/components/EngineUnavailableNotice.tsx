import { Workflow } from 'lucide-react';

/**
 * Takes the place of an engine page on a server without the engine: one that
 * stores its data in SQLite (no DATABASE_URL). The engine needs Postgres
 * until the next release.
 */
export function EngineUnavailableNotice() {
  return (
    <section
      data-state="engine-unavailable"
      className="flex flex-col items-center gap-2.5 px-6 py-14 text-center"
    >
      <span className="inline-flex h-[38px] w-[38px] items-center justify-center rounded-full bg-code text-fg-2">
        <Workflow aria-hidden="true" className="h-[19px] w-[19px]" strokeWidth={1.5} />
      </span>
      <h2 className="font-condensed text-base font-semibold text-fg">
        The engine is available in the next release
      </h2>
      <p className="max-w-[430px] text-[13px] leading-[1.6] text-fg-2">
        This server stores its data in SQLite. Durable engine runs still need Postgres: to use
        them now, start the server with <code className="font-mono text-xs">DATABASE_URL</code>{' '}
        set.
      </p>
    </section>
  );
}
