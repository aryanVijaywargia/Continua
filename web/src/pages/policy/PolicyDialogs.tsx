import { useMemo, type ReactNode, type RefObject } from 'react';
import { Btn } from '../../components/DebuggerKit';
import { Dialog } from '../../components/ui/Dialog';
import { diffLines, type DiffLine } from '../../utils/diffLines';

function PolicyDialog({
  children,
  editorRef,
  footer,
  onClose,
  title,
  widthClass,
}: {
  children: ReactNode;
  editorRef: RefObject<HTMLTextAreaElement>;
  footer: ReactNode;
  onClose: () => void;
  title: string;
  widthClass: string;
}) {
  return (
    <Dialog
      label={title}
      overlayClassName="fixed inset-0 z-[90] flex items-center justify-center bg-black/45 p-4"
      className={`flex max-h-[88vh] w-full flex-col rounded-[3px] border border-line-strong bg-panel shadow-xl ${widthClass}`}
      returnFocusRef={editorRef}
      onClose={onClose}
    >
      <h2 className="m-0 border-b border-line px-5 py-4 font-condensed text-lg font-semibold text-fg">
        {title}
      </h2>
      <div className="min-h-0 overflow-auto px-5 py-4 text-[13px] leading-5 text-fg">{children}</div>
      <div className="flex justify-end gap-2 border-t border-line px-5 py-3">{footer}</div>
    </Dialog>
  );
}

export function DiscardDialog({
  editorRef,
  onClose,
  onDiscard,
  version,
}: {
  editorRef: RefObject<HTMLTextAreaElement>;
  onClose: () => void;
  onDiscard: () => void;
  /** The version that the editor shows after it. 0 is the built-in default. */
  version: number;
}) {
  return (
    <PolicyDialog
      editorRef={editorRef}
      title="Discard your text?"
      widthClass="max-w-md"
      footer={
        <>
          <Btn autoFocus kind="secondary" type="button" onClick={onClose}>
            Keep editing
          </Btn>
          <Btn kind="primary" type="button" onClick={onDiscard}>
            Discard my text
          </Btn>
        </>
      }
      onClose={onClose}
    >
      The editor then shows {version === 0 ? 'the built-in default' : `version ${version}`}. You
      cannot get your unsaved text back.
    </PolicyDialog>
  );
}

const DIFF_LINES: Record<DiffLine['kind'], { className: string; sign: string }> = {
  same: { className: 'text-fg-2', sign: ' ' },
  removed: { className: 'bg-err-bg text-err', sign: '-' },
  added: { className: 'bg-[var(--c-green-faint)] text-ok', sign: '+' },
};

export function CompareDialog({
  activeText,
  editorRef,
  onClose,
  text,
  version,
}: {
  activeText: string;
  editorRef: RefObject<HTMLTextAreaElement>;
  onClose: () => void;
  text: string;
  version: number;
}) {
  const lines = useMemo(() => diffLines(activeText, text), [activeText, text]);
  return (
    <PolicyDialog
      editorRef={editorRef}
      title={`Version ${version} and your text`}
      widthClass="max-w-4xl"
      footer={
        <Btn autoFocus kind="secondary" type="button" onClick={onClose}>
          Close
        </Btn>
      }
      onClose={onClose}
    >
      <p className="m-0 mb-3 text-xs text-fg-2">
        A line with - is only in version {version}. A line with + is only in your text.
      </p>
      <pre className="m-0 min-w-max font-mono text-xs leading-5">
        {lines.map(({ kind, text: line }, index) => (
          <div key={index} className={`px-2 ${DIFF_LINES[kind].className}`}>
            {DIFF_LINES[kind].sign} {line}
          </div>
        ))}
      </pre>
    </PolicyDialog>
  );
}
