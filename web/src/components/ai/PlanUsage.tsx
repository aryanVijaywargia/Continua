import { ArrowUpRight } from 'lucide-react';

const USAGE_URL = 'https://chatgpt.com/settings/usage';

/** OpenAI's page with what the plan of the user has left. */
export function ManageUsageLink({ className = 'text-accent hover:underline' }: { className?: string }) {
  return (
    <a
      className={`inline-flex items-center gap-1 whitespace-nowrap font-medium ${className}`}
      href={USAGE_URL}
      rel="noreferrer"
      target="_blank"
    >
      Manage usage
      <ArrowUpRight aria-hidden="true" className="h-3 w-3" />
    </a>
  );
}

/** Tells who pays, wherever a request can use the ChatGPT plan of the user. */
export function PlanUsage() {
  return (
    <p className="m-0 flex flex-wrap items-center gap-x-2 text-[11px] text-fg-3">
      Using ChatGPT plan <ManageUsageLink />
    </p>
  );
}
