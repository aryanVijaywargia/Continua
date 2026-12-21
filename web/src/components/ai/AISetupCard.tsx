import { useQuery } from '@tanstack/react-query';
import { useState, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { fetchProjects, updateAISettings, type AISettings } from '../../api/client';
import { buildProjectPath } from '../../utils/projectSearchParams';
import { CopyButton } from '../CopyButton';
import { Btn } from '../DebuggerKit';
import { describeAIError } from './aiRunView';
import { PROVIDER_LABELS } from './aiSetup';

const SETTINGS_LINK_CLASS = 'w-fit font-medium text-accent hover:underline';

/**
 * What the user has to do before a model can answer: see missingSetup. A chat
 * about the whole project also needs a model with tool calls.
 */
export function AISetupCard({
  missing,
  onChange,
  projectId,
  settings,
}: {
  missing: 'model' | 'key' | 'consent' | 'tools';
  onChange: (settings: AISettings) => void;
  projectId?: string;
  settings: AISettings;
}) {
  const projectsQuery = useQuery({ queryKey: ['projects'], queryFn: fetchProjects });
  const projectName = projectsQuery.data?.projects.find(({ id }) => id === projectId)?.name;
  const settingsPath = buildProjectPath('/settings', projectId);

  if (missing === 'consent') {
    return (
      <ConsentCard projectName={projectName ?? 'this project'} settings={settings} onChange={onChange} />
    );
  }
  if (missing === 'key') {
    if (settings.providers.find(({ name }) => name === settings.provider)?.sign_in === 'plan') {
      return (
        <Card title="You are not signed in">
          <p className="m-0">The provider is your ChatGPT plan, which needs a sign-in.</p>
          <Link className={SETTINGS_LINK_CLASS} to={settingsPath}>
            Sign in with ChatGPT in Settings
          </Link>
        </Card>
      );
    }
    const provider = PROVIDER_LABELS[settings.provider] ?? settings.provider;
    return (
      <Card title="The API key is missing">
        <p className="m-0">
          The provider is {provider}, and the server has no API key for it.
        </p>
        <Link className={SETTINGS_LINK_CLASS} to={settingsPath}>
          Add the key in Settings
        </Link>
      </Card>
    );
  }
  if (missing === 'tools') {
    return (
      <Card title="This page needs a model that calls tools">
        <p className="m-0">
          To answer about the whole project, the model searches its traces with tools.{' '}
          {settings.capabilities?.tested_at
            ? `The connection test found no tool calls in ${settings.model}.`
            : `Continua does not know yet if ${settings.model} calls tools.`}
        </p>
        <Link className={SETTINGS_LINK_CLASS} to={settingsPath}>
          {settings.capabilities?.tested_at
            ? 'Choose another model in Settings'
            : 'Test the connection in Settings'}
        </Link>
      </Card>
    );
  }
  const command = `continua mcp serve --project ${shellQuote(projectName ?? 'default')}`;
  return (
    <Card title="Connect a model to ask questions">
      <section className="flex flex-col gap-1">
        <h3 className="m-0 text-xs font-semibold text-fg">Use a model here</h3>
        <p className="m-0">
          A hosted model with your API key or your ChatGPT plan, or a local one such as Ollama.
        </p>
        <Link className={SETTINGS_LINK_CLASS} to={settingsPath}>
          Connect a model in Settings
        </Link>
      </section>
      <section className="flex flex-col gap-1 border-t border-line pt-3">
        <h3 className="m-0 text-xs font-semibold text-fg">Or use your coding agent</h3>
        <p className="m-0">
          Add this command to Claude Code, Codex or Cursor as an MCP server, with{' '}
          <code className="text-[11px]">CONTINUA_AI_PREVIEW=1</code> in its environment.
        </p>
        <div className="flex items-start gap-2 rounded-[3px] border border-line bg-code p-2">
          <code className="min-w-0 flex-1 text-[11px] text-fg [overflow-wrap:anywhere]">{command}</code>
          <CopyButton aria-label="Copy the MCP command" value={command} />
        </div>
      </section>
    </Card>
  );
}

function ConsentCard({
  onChange,
  projectName,
  settings,
}: {
  onChange: (settings: AISettings) => void;
  projectName: string;
  settings: AISettings;
}) {
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const host = settings.remote_host;

  const agree = async () => {
    setSaving(true);
    setError(null);
    try {
      onChange(await updateAISettings({ consent_host: host }));
    } catch (err) {
      setError(describeAIError(err));
    }
    setSaving(false);
  };

  return (
    <Card title={`Send data to ${host}?`}>
      <p className="m-0">
        To answer, Continua sends your questions and trace data of{' '}
        <span className="font-semibold text-fg">{projectName}</span> to{' '}
        <span className="font-mono text-fg">{host}</span>. Your consent covers this host for all
        projects.
      </p>
      <p className="m-0 text-fg-3">
        {settings.redact
          ? `Redaction is on for ${projectName}: secrets and PII become placeholders first.`
          : `Redaction is off for ${projectName}.`}
      </p>
      {error ? (
        <p role="alert" className="m-0 text-err">
          {error}
        </p>
      ) : null}
      <Btn
        className="self-start"
        disabled={saving}
        kind="primary"
        size="sm"
        type="button"
        onClick={() => void agree()}
      >
        Agree and continue
      </Btn>
    </Card>
  );
}

function Card({ children, title }: { children: ReactNode; title: string }) {
  return (
    <section
      aria-label={title}
      className="flex flex-col gap-3 rounded-[3px] border border-line-strong bg-panel p-3.5 text-xs text-fg-2"
    >
      <h2 className="m-0 text-[13px] font-semibold text-fg">{title}</h2>
      {children}
    </section>
  );
}

/** A project name as one argument of a POSIX shell. */
function shellQuote(name: string): string {
  return /^[\w.-]+$/.test(name) ? name : `'${name.replaceAll("'", `'\\''`)}'`;
}
