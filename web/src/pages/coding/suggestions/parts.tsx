import type { ReactNode } from 'react';

export function Body({ change, children }: { change?: ReactNode; children: ReactNode }) {
  return (
    <div className="mt-3.5 grid gap-x-10 gap-y-5 lg:grid-cols-2">
      <div className="min-w-0 space-y-3.5">{children}</div>
      {change ? <div className="min-w-0">{change}</div> : null}
    </div>
  );
}

export function Part({ children, title }: { children: ReactNode; title: string }) {
  return (
    <div>
      <h3 className="m-0 text-[13px] font-bold text-fg-3">{title}</h3>
      <div className="mt-1 max-w-[62ch] leading-[1.5] text-fg-2">{children}</div>
    </div>
  );
}

export function Draft({ children, file }: { children: ReactNode; file?: string }) {
  return (
    <Part title="The change, as a draft">
      <div className="max-w-none break-words rounded-[7px] border border-line bg-soft px-3.5 py-2.5 font-mono text-[12.5px] leading-[1.55] text-fg">
        {file ? <div className="text-fg-3">{file}</div> : null}
        {children}
      </div>
    </Part>
  );
}
