import { useQuery } from '@tanstack/react-query';
import { useId, type ReactNode, type RefObject } from 'react';
import { Lock, ShieldAlert, X } from 'lucide-react';
import { fetchProjects, type AIProviderKey, type AISettings } from '../../api/client';
import { CHAT_KEY_ENV, PROVIDER_LABELS } from '../../components/ai/aiSetup';
import { Btn } from '../../components/DebuggerKit';
import { Dialog } from '../../components/ui/Dialog';

function fieldClass(readOnly: boolean): string {
  return `h-8 w-full min-w-0 rounded-[3px] border border-line-strong px-2 font-mono text-[13px] outline-none focus-visible:border-accent ${
    readOnly ? 'cursor-not-allowed border-dashed bg-code text-fg-2' : 'bg-panel text-fg'
  }`;
}

/**
 * The options of a provider select: first the providers that have one of the keys. The key of
 * CHAT_KEY_ENV does not count, because the chat model takes it for any provider and the semantic
 * search only for one server.
 */
export function ProviderOptions({
  keys = [],
  providers,
}: {
  keys?: AIProviderKey[];
  providers: AISettings['providers'];
}) {
  const ready = new Set(keys.filter((key) => key.api_key.set && key.env_var !== CHAT_KEY_ENV).map((key) => key.provider));
  const kindOf = (p: AISettings['providers'][number]) => {
    if (p.sign_in === 'plan') {
      return 'plan';
    }
    return ready.has(p.name) ? 'ready' : p.needs_key ? 'hosted' : p.base_url ? 'local' : 'custom';
  };
  const options = (kind: ReturnType<typeof kindOf>) =>
    providers
      .filter((p) => kind === kindOf(p))
      .map((p) => (
        <option key={p.name} value={p.name}>
          {PROVIDER_LABELS[p.name] ?? p.name}
        </option>
      ));
  return (
    <>
      <option value="">None</option>
      {providers.some((p) => ready.has(p.name)) ? (
        <optgroup label="Ready, with a key">{options('ready')}</optgroup>
      ) : null}
      <optgroup label="Hosted, with your API key">{options('hosted')}</optgroup>
      {providers.some((p) => kindOf(p) === 'plan') ? (
        <optgroup label="Hosted, with a sign-in">{options('plan')}</optgroup>
      ) : null}
      <optgroup label="Local endpoint">{options('local')}</optgroup>
      <optgroup label="Custom endpoint">{options('custom')}</optgroup>
    </>
  );
}

export function Field({
  children,
  label,
  note,
  readOnly = false,
}: {
  children: (control: { id: string; className: string; 'aria-describedby'?: string }) => ReactNode;
  label: string;
  note?: string;
  readOnly?: boolean;
}) {
  const id = useId();
  const noteId = `${id}-note`;

  return (
    <div className="flex min-w-0 flex-col gap-1">
      <label htmlFor={id} className="inline-flex items-center gap-1 text-xs text-fg-2">
        {label}
        {readOnly ? <Lock aria-hidden="true" className="h-3 w-3 text-fg-3" /> : null}
      </label>
      {children({ id, className: fieldClass(readOnly), 'aria-describedby': note ? noteId : undefined })}
      {note ? (
        <p id={noteId} className="m-0 break-words text-[11px] text-fg-3">
          {note}
        </p>
      ) : null}
    </div>
  );
}

export function Fact({ label, value }: { label: string; value: ReactNode }) {
  return (
    <div className="flex gap-1.5">
      <dt className="text-fg-3">{label}</dt>
      <dd className="m-0 font-medium text-fg">{value}</dd>
    </div>
  );
}

export function ConsentDialog({
  acceptLabel,
  host,
  keySender,
  projectId,
  redact,
  returnFocusRef,
  onAccept,
  onCancel,
}: {
  acceptLabel: string;
  host: string;
  /** What sends the API key to the host; none without a key. */
  keySender?: string;
  projectId?: string;
  redact: boolean;
  returnFocusRef?: RefObject<HTMLElement>;
  onAccept: () => void;
  onCancel: () => void;
}) {
  const textId = useId();
  const projectsQuery = useQuery({ queryKey: ['projects'], queryFn: fetchProjects });
  const projectName =
    projectsQuery.data?.projects.find((project) => project.id === projectId)?.name ??
    'this project';
  const hostName = <span className="font-mono text-fg">{host}</span>;
  const project = <span className="font-semibold text-fg">{projectName}</span>;

  return (
    <Dialog
      describedBy={textId}
      label={`Send data to ${host}?`}
      overlayClassName="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4"
      className="w-full max-w-md rounded-[3px] border border-line-strong bg-panel text-fg shadow-2xl"
      returnFocusRef={returnFocusRef}
      onClose={onCancel}
    >
      <div className="flex items-start gap-3 border-b border-line px-5 py-4">
        <ShieldAlert aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-warn" />
        <div className="min-w-0 flex-1">
          <h2 className="m-0 text-[15px] font-semibold">Send data to {host}?</h2>
          <div id={textId}>
            {keySender ? (
              <p className="m-0 mt-1.5 text-[13px] text-fg-2">
                {keySender} sends your API key to {hostName}.
              </p>
            ) : null}
            <p className="m-0 mt-1.5 text-[13px] text-fg-2">
              After you agree, the AI features can send trace data to {hostName}. The consent
              covers this host for all projects, not only {project}.
            </p>
            <p className="m-0 mt-1.5 text-xs text-fg-3">
              {redact
                ? `Redaction is on for ${projectName}: secrets and PII become placeholders first.`
                : `Redaction is off for ${projectName}.`}
            </p>
          </div>
        </div>
        <button
          type="button"
          aria-label="Close"
          className="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-[3px] text-fg-3 hover:bg-hover hover:text-fg"
          onClick={onCancel}
        >
          <X aria-hidden="true" className="h-3.5 w-3.5" />
        </button>
      </div>
      <div className="flex justify-end gap-2 px-5 py-3.5">
        <Btn autoFocus kind="secondary" type="button" onClick={onCancel}>
          Cancel
        </Btn>
        <Btn kind="primary" type="button" onClick={onAccept}>
          {acceptLabel}
        </Btn>
      </div>
    </Dialog>
  );
}
