import { useId, useState, type FormEvent } from 'react';
import { useMutation } from '@tanstack/react-query';
import { testPolicy, type PolicyTestResponse, type PolicyVerdict } from '../../api/client';
import { Btn } from '../../components/DebuggerKit';
import { JsonSyntaxError, lineCounter, readRawJson } from '../../utils/rawJson';
import { queryErrorMessage } from '../traceDetail/queryError';

const VERDICTS: Record<PolicyVerdict, { className: string; label: string }> = {
  allow: { className: 'text-ok', label: 'Allow' },
  deny: { className: 'text-err', label: 'Deny' },
  require_approval: { className: 'text-warn', label: 'Require approval' },
};

/** Asks the server what the active policy says about one call. Nothing runs. */
export function TestCallPanel({
  hasUnsavedText,
  lineOfRule,
  onShowLine,
  version,
}: {
  hasUnsavedText: boolean;
  /** The line in the editor of a rule of the active version, when the editor still has it. */
  lineOfRule: (place: string) => number | undefined;
  onShowLine: (line: number) => void;
  version: number;
}) {
  const headingId = useId();
  const errorId = useId();
  const [server, setServer] = useState('');
  const [tool, setTool] = useState('');
  const [argsText, setArgsText] = useState('{}');
  const [readOnlyHint, setReadOnlyHint] = useState(false);
  const test = useMutation({
    networkMode: 'always',
    mutationFn: async () => {
      readRawJson(argsText);
      return testPolicy({ server: server.trim(), tool: tool.trim(), argsText, readOnlyHint });
    },
  });
  const argsError =
    test.error instanceof JsonSyntaxError
      ? `Line ${lineCounter(argsText)(test.error.offset)}: ${test.error.message}`
      : null;
  // A new version can say something else about the call.
  const result = test.data && test.data.policy_version >= version ? test.data : null;
  // A result is about the call that was sent, so a change of the call removes it.
  const change = <T,>(set: (value: T) => void) => (value: T) => {
    set(value);
    test.reset();
  };

  return (
    <section aria-labelledby={headingId} className="grid gap-3 rounded-[3px] border border-line-strong bg-panel p-3.5">
      <div>
        <h2 id={headingId} className="m-0 text-[13px] font-semibold text-fg">
          Test a call
        </h2>
        <p className="m-0 mt-0.5 text-xs text-fg-2">
          See what {version === 0 ? 'the built-in default' : `version ${version}`} says about a
          call. The call does not run.
          {hasUnsavedText ? ' Your unsaved text is not part of the test: save it first.' : null}
        </p>
      </div>
      <form
        className="grid gap-2.5"
        onSubmit={(event: FormEvent) => {
          event.preventDefault();
          if (!test.isPending) {
            test.mutate();
          }
        }}
      >
        <TextField label="Server" placeholder="github" value={server} onChange={change(setServer)} />
        <TextField label="Tool" placeholder="merge_pull_request" value={tool} onChange={change(setTool)} />
        <label className="grid gap-1 text-xs font-medium text-fg">
          Arguments (JSON)
          <textarea
            aria-describedby={argsError ? errorId : undefined}
            aria-invalid={argsError !== null}
            className="app-input min-h-[5rem] font-mono text-xs font-normal"
            spellCheck={false}
            value={argsText}
            onChange={(event) => change(setArgsText)(event.target.value)}
          />
        </label>
        {argsError ? (
          <p id={errorId} role="alert" className="m-0 text-xs text-err">
            {argsError}
          </p>
        ) : null}
        <label className="flex items-start gap-2 text-xs text-fg">
          <input
            type="checkbox"
            className="mt-0.5"
            checked={readOnlyHint}
            onChange={(event) => change(setReadOnlyHint)(event.target.checked)}
          />
          The tool says that it only reads: the readOnlyHint of an MCP tool, or the effect of an SDK tool
        </label>
        <Btn busy={test.isPending} className="justify-self-start" kind="secondary" size="sm" type="submit">
          {test.isPending ? 'Testing…' : 'Test'}
        </Btn>
      </form>
      <div aria-live="polite">
        {result ? (
          <TestResult
            // Another client can have stored a version that the page does not show yet.
            line={
              result.rule !== undefined && result.policy_version === version
                ? lineOfRule(result.rule)
                : undefined
            }
            result={result}
            onShowLine={onShowLine}
          />
        ) : test.error && !argsError ? (
          <p className="m-0 text-xs text-err">Could not test the call: {queryErrorMessage(test.error)}</p>
        ) : null}
      </div>
    </section>
  );
}

function TextField({
  label,
  onChange,
  placeholder,
  value,
}: {
  label: string;
  onChange: (value: string) => void;
  placeholder: string;
  value: string;
}) {
  return (
    <label className="grid gap-1 text-xs font-medium text-fg">
      {label}
      <input
        required
        type="text"
        autoCapitalize="off"
        autoComplete="off"
        className="app-input font-mono text-xs font-normal"
        placeholder={placeholder}
        spellCheck={false}
        value={value}
        onChange={(event) => onChange(event.target.value)}
      />
    </label>
  );
}

function TestResult({
  line,
  onShowLine,
  result,
}: {
  /** The line of the rule in the editor. */
  line: number | undefined;
  onShowLine: (line: number) => void;
  result: PolicyTestResponse;
}) {
  const verdict = VERDICTS[result.verdict];
  return (
    <dl className="m-0 grid grid-cols-[64px_minmax(0,1fr)] gap-x-3 gap-y-1 border-t border-line pt-3 text-xs leading-5">
      <dt className="text-fg-3">Verdict</dt>
      <dd className={`m-0 font-semibold ${verdict.className}`}>{verdict.label}</dd>
      <dt className="text-fg-3">Effect</dt>
      <dd className="m-0 text-fg">{result.effect === 'read' ? 'Read' : 'Write'}</dd>
      <dt className="text-fg-3">Rule</dt>
      <dd className="m-0 text-fg">
        {result.rule === undefined ? (
          'No rule. A default decides.'
        ) : (
          <>
            <span className="font-mono [overflow-wrap:anywhere]">{result.rule}</span>{' '}
            {line === undefined ? null : (
              <button type="button" className="text-accent hover:underline" onClick={() => onShowLine(line)}>
                Line {line}
              </button>
            )}
          </>
        )}
      </dd>
      {result.gate_timeout ? (
        <>
          <dt className="text-fg-3">Wait</dt>
          <dd className="m-0 text-fg">
            Up to {result.gate_timeout} for a decision. Without one, the verdict is{' '}
            {result.on_timeout}.
          </dd>
        </>
      ) : null}
      <dt className="text-fg-3">Policy</dt>
      <dd className="m-0 text-fg">
        {result.policy_version === 0 ? 'Built-in default' : `Version ${result.policy_version}`}
      </dd>
    </dl>
  );
}
