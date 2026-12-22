import type { ReactNode } from 'react';
import { PageHeader } from '../src/components/ui/PageHeader';
import { SectionTitle } from '../src/pages/coding/parts';

/** Ideas after the first version, so the owner can say which one is worth building. */
export function LaterPage() {
  return (
    <>
      <PageHeader
        title="Later"
        description="Three ideas that are not in the first version. Say which one you would use."
      />
      <div className="max-w-[920px] space-y-11 px-5 pb-16 pt-6">
        <Idea
          title="The same command failed in 3 sessions; this worked instead"
          text="When an agent finds its way around a problem, the next session starts from zero. Continua could show the command that worked, ready for the instructions of the repository."
        >
          <div className="grid gap-x-8 gap-y-3 md:grid-cols-2">
            <CommandNote label="Failed in 3 sessions of harbor-api" tone="text-err">
              pytest -q
            </CommandNote>
            <CommandNote label="Worked each time after that" tone="text-ok">
              uv run pytest -q
            </CommandNote>
          </div>
        </Idea>
        <Idea
          title="You repeat this often"
          text="The same few commands in the same order, in many sessions. They could become one script or one skill."
        >
          <ol className="m-0 list-none border-t border-line-strong p-0">
            {[
              ['git fetch, git rebase origin/main, pnpm install', 'tidepool-shop', 11],
              ['go vet ./..., go test ./..., git diff --stat', 'quill-parser', 8],
              ['npm run build:radar, du -sh dist', 'weather-kiosk', 5],
            ].map(([commands, repository, times]) => (
              <li
                key={commands}
                className="flex flex-wrap items-baseline justify-between gap-x-6 border-b border-line py-2.5"
              >
                <span className="font-mono text-xs text-fg">{commands}</span>
                <span className="text-xs text-fg-2">
                  {repository}, {times} sessions
                </span>
              </li>
            ))}
          </ol>
        </Idea>
        <Idea
          title="This problem stopped by itself"
          text="Some problems go away with a new version of an agent or a model. Continua could say so, and say which old instructions you may no longer need."
        >
          <div className="flex max-w-[560px] items-end gap-[3px]" role="img" aria-label="Failed edits per week: 9, 7, 8, 10, 6, 1, 0, 0">
            {[9, 7, 8, 10, 6, 1, 0, 0].map((count, week) => (
              <span
                key={week}
                className={`flex-1 ${count > 0 ? 'bg-err' : 'bg-line-strong'}`}
                style={{ height: `${Math.max(2, count * 6)}px` }}
              />
            ))}
          </div>
          <p className="m-0 mt-2 text-xs text-fg-2">
            Failed edits per week in ferry-maps. The last three weeks used a newer version of the
            agent.
          </p>
        </Idea>
      </div>
    </>
  );
}

function Idea({ children, text, title }: { children: ReactNode; text: string; title: string }) {
  return (
    <section>
      <SectionTitle>{title}</SectionTitle>
      <p className="m-0 mt-1.5 max-w-[64ch] text-[14px] leading-[21px] text-fg-2">{text}</p>
      <div className="mt-4">{children}</div>
    </section>
  );
}

function CommandNote({ children, label, tone }: { children: string; label: string; tone: string }) {
  return (
    <div className="rounded-[3px] bg-code px-3.5 py-3">
      <div className={`text-xs font-medium ${tone}`}>{label}</div>
      <code className="mt-1 block font-mono text-[13px] text-fg">{children}</code>
    </div>
  );
}
