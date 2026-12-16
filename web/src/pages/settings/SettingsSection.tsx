import { useId, type ReactNode } from 'react';

export function SettingsSection({
  title,
  description,
  children,
}: {
  title: string;
  description: string;
  children: ReactNode;
}) {
  const headingId = useId();

  return (
    <section
      aria-labelledby={headingId}
      className="flex flex-wrap gap-x-10 gap-y-3 border-t border-line-strong py-[22px] first:border-t-0"
    >
      <div className="flex min-w-0 flex-[1_1_220px] flex-col gap-1.5">
        <h2 id={headingId} className="m-0 text-[15px] font-semibold text-fg">
          {title}
        </h2>
        <p className="m-0 max-w-[34ch] text-xs text-fg-2">{description}</p>
      </div>
      <div className="min-w-0 flex-[3_1_480px]">{children}</div>
    </section>
  );
}
