import type { ReactNode } from 'react';
import { useDocumentTitle } from '../../../hooks/useDocumentTitle';
import { Chip, PAGE, PageTitle, Planned, SectionTitle } from '../kit';

/** How a coding agent will ask Continua by itself. Nothing on this page works yet, and it says so. */
export function ConnectPage() {
  useDocumentTitle('Connect an agent');
  return (
    <div className={PAGE}>
      <PageTitle lead="You should not have to read logs. Your coding agent will ask Continua what went wrong before, which skills it really uses and what to change, and work with that in mind. These pages show you the same things.">
        <span className="mr-3">Connect an agent</span>
        <span className="align-[5px] text-sm">
          <Planned />
        </span>
      </PageTitle>
      <p className="m-0 mt-4 max-w-[76ch] rounded-[7px] bg-soft px-4 py-3 leading-[1.5]">
        <strong>This is not built yet.</strong>{' '}
        <span className="text-fg-2">
          Below is how it will go. The texts are examples, not from your sessions.
        </span>
      </p>
      <ol className="m-0 mt-6 list-none p-0">
        <Step number={1} title="You run one command in your project">
          <p className="m-0 max-w-[72ch] leading-[1.5] text-fg-2">
            It adds Continua to Claude Code or Codex. The command will be here once it works.
          </p>
        </Step>
        <Step number={2} title="It asks before it looks at anything">
          <Example>{`May I read the past sessions of this project?
They stay on this computer. I look for problems that come back,
work that you repeat, and tools that are loaded but not used.

May I test the skills of this project on the model that you use?
I say first how many runs that is.`}</Example>
        </Step>
        <Step number={3} title="Then it tells you what to ask, for this codebase">
          <Example>{`"What usually goes wrong in this project?"
"Which skills here does the agent really use?"
"What happened in the last session?"
"How do I spend fewer tokens here?"`}</Example>
        </Step>
        <Step number={4} title="You ask in plain words, and say yes where you are">
          <p className="m-0 max-w-[72ch] leading-[1.5] text-fg-2">
            A change needs your yes. You will be able to give it in the agent, or here under
            Suggestions. Both will show the same request.
          </p>
        </Step>
      </ol>
      <section aria-labelledby="when" className="mt-9">
        <SectionTitle id="when">When the agent will ask Continua</SectionTitle>
        <dl className="m-0 mt-3 grid gap-x-10 gap-y-5 md:grid-cols-3">
          {[
            ['When you ask', 'Any question about your past sessions, in your own words.'],
            [
              'When it fails twice the same way',
              'It asks if this happened before, and what worked.',
            ],
            ['The first time in a project', 'It offers the check-up from above, once.'],
          ].map(([title, text]) => (
            <div key={title}>
              <dt className="font-bold">{title}</dt>
              <dd className="m-0 mt-0.5 leading-[1.5] text-fg-2">{text}</dd>
            </div>
          ))}
        </dl>
      </section>
    </div>
  );
}

function Step({ children, number, title }: { children: ReactNode; number: number; title: string }) {
  return (
    <li className="flex gap-4 border-t border-line py-5">
      <span
        aria-hidden="true"
        className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-fg text-sm font-bold text-ground"
      >
        {number}
      </span>
      <div className="min-w-0 flex-1">
        <h2 className="m-0 mb-2 pt-0.5 text-base font-bold">{title}</h2>
        {children}
      </div>
    </li>
  );
}

function Example({ children }: { children: string }) {
  return (
    <figure className="m-0">
      <figcaption className="mb-1.5">
        <Chip>Example</Chip>
        <span className="sr-only"> of what the agent says</span>
      </figcaption>
      <pre className="m-0 whitespace-pre-wrap rounded-[7px] border border-line bg-soft px-4 py-3 font-mono text-[12.5px] leading-[1.55]">
        {children}
      </pre>
    </figure>
  );
}
