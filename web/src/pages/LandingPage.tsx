import { Moon, Sun } from 'lucide-react';
import { useEffect, type ReactNode } from 'react';
import { Link } from 'react-router-dom';
import { useRuntimeAuth } from '../auth/runtime';
import { useTheme } from '../hooks/useTheme';
import { BrandMark } from '../components/BrandMark';
import { CopyButton } from '../components/CopyButton';
import { SdkCodeWindow } from '../components/landing/SdkCodeWindow';
import { TraceTape } from '../components/landing/TraceTape';
import repoStats from '../data/repo-stats.json';
import '../styles/landing.css';

const GITHUB_REPO_URL = 'https://github.com/aryanVijaywargia/Continua';
const DOCS_URL = 'https://www.continua.in/docs';
const GITHUB_LICENSE_URL = `${GITHUB_REPO_URL}/blob/main/LICENSE`;
const API_REFERENCE_URL = `${DOCS_URL}/api-reference`;
const PYTHON_SDK_DOCS_URL = `${DOCS_URL}/sdk/python/overview`;
const ARCHITECTURE_DOCS_URL = `${DOCS_URL}/concepts/overview`;
const RUN_LOCALLY_DOCS_URL = `${DOCS_URL}/guides/installation`;

const LANDING_SECTION_IDS = ['debugger', 'sdk', 'engine', 'open-source'] as const;
const INSTALL_COMMAND =
  'git clone https://github.com/aryanVijaywargia/Continua.git\ncd Continua\nmake demo';
const SESSION_TRACES = [
  ['Find sources', '6 spans', '4.20s'],
  ['Refine the answer', '4 spans', '2.18s'],
  ['Add citations', '3 spans', '1.06s'],
] as const;
const ENGINE_CAPABILITIES = [
  'Activities + retries',
  'Timers + signals',
  'Child workflows',
  'Continue-as-new',
] as const;

export function LandingPage() {
  const auth = useRuntimeAuth();
  const { resolvedTheme, toggleTheme } = useTheme();
  const available = auth.console_available !== false;
  const demo = auth.public_demo_enabled === true;
  const label = !available ? 'Run locally' : demo ? 'Open demo' : 'Open the console';
  useLandingSectionHashSync();

  return (
    <div className="continua-landing" id="top">
      <a href="#landing-main" className="cl-skip">
        Skip to content
      </a>
      <header className="cl-wrap cl-header">
        <a className="cl-brand" href="#top">
          <BrandMark />
          <span>Continua</span>
        </a>
        <nav aria-label="Landing sections" className="cl-nav">
          <a href="#debugger">Debugger</a>
          <a href="#sdk">Python SDK</a>
          <a href="#engine">Engine</a>
          <a href="#open-source">Open source</a>
          <ExternalLink href={DOCS_URL}>Docs</ExternalLink>
        </nav>
        <button
          type="button"
          className="cl-theme-toggle"
          aria-label="Toggle theme"
          onClick={toggleTheme}
        >
          {resolvedTheme === 'dark' ? <Sun size={17} /> : <Moon size={17} />}
        </button>
        <ConsoleLink available={available} label={label} className="cl-button cl-button-small" />
      </header>

      <main id="landing-main">
        <section className="cl-wrap cl-hero" aria-labelledby="hero-title">
          <h1 id="hero-title">
            Know what your agent <span className="cl-highlight">actually</span> did.
          </h1>
          <div className="cl-hero-side">
            <p className="cl-lead">
              Every call, retry, and unexpected turn. Trace your agents, inspect their state, and
              find where a run went wrong.
            </p>
            <div className="cl-actions">
              <ConsoleLink available={available} label={label} />
              <a className="cl-underline cl-mono" href="#open-source">
                make demo
              </a>
            </div>
            <p className="cl-mono cl-footnote">Self-hosted. MIT licensed. Your data stays yours.</p>
            {demo ? (
              <p className="cl-hosting-note">
                This hosted debugger uses seeded sample traces only.{' '}
                <ExternalLink href={RUN_LOCALLY_DOCS_URL} className="cl-underline">
                  Run locally
                </ExternalLink>{' '}
                to inspect your own traces and sessions.
              </p>
            ) : !available ? (
              <p className="cl-hosting-note">
                Run Continua locally to inspect your own traces and sessions.
              </p>
            ) : null}
          </div>
        </section>

        <TraceTape />

        <section id="debugger" className="cl-wrap cl-section cl-debugger">
          <div className="cl-intro">
            <span className="cl-eyebrow">Debugger</span>
            <h2>See the failure, the input, and the retry.</h2>
            <p>
              Built to make agent runs understandable. Trace the execution, inspect the payload,
              follow the session.
            </p>
          </div>
          <div className="cl-articles">
            <article>
              <div className="cl-article-copy">
                <h3>The failed request has a record.</h3>
                <p>
                  Open a span to inspect inputs, outputs, exceptions, and state changes. Follow a
                  failed call through to its next attempt.
                </p>
              </div>
              <div className="cl-record" role="img" aria-label="Example of a failed span record">
                <div className="cl-record-row cl-record-head">
                  <span className="cl-muted">TOOL</span>
                  <span className="cl-grow">search_sources</span>
                  <span className="cl-error-text">Failed · 1.30s</span>
                </div>
                <div className="cl-record-row cl-record-error">
                  TimeoutError: Source request exceeded 1,300ms.
                </div>
                <div className="cl-record-row cl-record-fields">
                  <span className="cl-muted">input</span>
                  <span>{'{ "task_id": "t_42" }'}</span>
                  <span className="cl-muted">payload</span>
                  <span>{'{ "attempt": 1 }'}</span>
                </div>
                <div className="cl-record-row cl-secondary">Next attempt completed in 630ms.</div>
              </div>
            </article>
            <article>
              <div className="cl-article-copy">
                <h3>Keep related runs in one session.</h3>
                <p>
                  Group related runs into sessions. Move between traces and compare executions
                  with their shared context in view.
                </p>
              </div>
              <div
                className="cl-record"
                role="img"
                aria-label="Example session with three related traces"
              >
                <div className="cl-record-row cl-record-head">
                  <span className="cl-grow">research-session-42</span>
                  <span className="cl-muted">3 traces</span>
                </div>
                {SESSION_TRACES.map(([name, spans, duration]) => (
                  <div className="cl-record-row cl-record-trace" key={name}>
                    <span>{name}</span>
                    <span className="cl-muted">{spans}</span>
                    <span className="cl-right">{duration}</span>
                  </div>
                ))}
              </div>
            </article>
          </div>
        </section>

        <section id="sdk" className="cl-band">
          <div className="cl-wrap cl-band-inner">
            <div className="cl-intro">
              <span className="cl-eyebrow">Python SDK</span>
              <h2>Trace the call you need to explain.</h2>
              <p>
                Put a trace around the agent entry point and spans around the work inside it.
                Continua records the inputs, outputs, and errors.
              </p>
              <p className="cl-small">
                The Python SDK batches spans, polls async ingest, and includes helpers for traces,
                spans, and sessions.
              </p>
              <ExternalLink href={PYTHON_SDK_DOCS_URL} className="cl-underline cl-strong">
                Read the SDK guide
              </ExternalLink>
            </div>
            <SdkCodeWindow />
          </div>
        </section>

        <section id="engine" className="cl-wrap cl-section cl-engine">
          <ol className="cl-history" aria-label="Example workflow history across a worker restart">
            <li>
              <span className="cl-muted">1</span>
              <span>workflow started</span>
              <span className="cl-muted">worker a</span>
            </li>
            <li>
              <span className="cl-muted">2</span>
              <span>activity completed · charge_card</span>
              <span className="cl-muted">worker a</span>
            </li>
            <li className="cl-history-stop">worker a stopped</li>
            <li>
              <span />
              <span className="cl-secondary">Execution history retained</span>
              <span className="cl-muted">Postgres</span>
            </li>
            <li>
              <span className="cl-muted">2</span>
              <span>
                <mark className="cl-mark">Completed activity restored from history</mark>
              </span>
              <span className="cl-muted">worker b</span>
            </li>
            <li>
              <span className="cl-muted">3</span>
              <span>Continued with the next activity · send_receipt</span>
              <span className="cl-muted">worker b</span>
            </li>
          </ol>
          <div className="cl-intro">
            <span className="cl-eyebrow">Durable engine · Preview</span>
            <h2>Resume work after the worker stops.</h2>
            <p>
              Run Go-defined workflows that resume from persisted history after a process restart.
              Inspect their execution in the same debugger.
            </p>
            <ul className="cl-capabilities">
              {ENGINE_CAPABILITIES.map((capability) => (
                <li key={capability}>{capability}</li>
              ))}
            </ul>
            <p className="cl-small">
              The engine is a working preview. Workflows are written in Go and run in your own Go
              program that embeds the engine runtime.
            </p>
            <ExternalLink href={ARCHITECTURE_DOCS_URL} className="cl-underline cl-strong">
              Explore the architecture
            </ExternalLink>
          </div>
        </section>

        <section id="open-source" className="cl-open-source">
          <div className="cl-wrap cl-open-source-inner">
            <div className="cl-intro">
              <span className="cl-eyebrow">Open source</span>
              <h2>Run the debugger with your own data.</h2>
              <p>
                Run Continua on your own stack. Read the code, follow the development, and help
                build what comes next.
              </p>
              <div className="cl-actions">
                <ExternalLink href={GITHUB_REPO_URL} className="cl-button">
                  Star on GitHub
                </ExternalLink>
                <ExternalLink href={RUN_LOCALLY_DOCS_URL} className="cl-underline cl-strong">
                  Get started locally
                </ExternalLink>
              </div>
            </div>
            <div className="cl-install-column">
              <div className="cl-install">
                <div className="cl-install-head">
                  <span>Start the local demo</span>
                  <CopyButton value={INSTALL_COMMAND} aria-label="Copy local setup commands" />
                </div>
                <pre>
                  <code>{INSTALL_COMMAND}</code>
                </pre>
              </div>
              <p className="cl-mono cl-footnote">
                {repoStats.commitTotal} commits
                {repoStats.firstCommitAt
                  ? ` · since ${new Date(repoStats.firstCommitAt).toLocaleDateString('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' })}`
                  : ''}
                {' · MIT licensed · Alpha'}
              </p>
            </div>
          </div>
        </section>
      </main>

      <footer className="cl-footer">
        <div className="cl-wrap cl-footer-inner">
          <a href="#top" className="cl-brand cl-footer-brand">
            <BrandMark />
            <span>Continua</span>
          </a>
          <span className="cl-footer-tagline">Open-source observability for AI agents.</span>
          <nav aria-label="Footer" className="cl-footer-nav">
            <a href="#open-source">Open source</a>
            <ExternalLink href={DOCS_URL}>Docs</ExternalLink>
            <ExternalLink href={API_REFERENCE_URL}>API reference</ExternalLink>
            <ExternalLink href={GITHUB_LICENSE_URL}>License</ExternalLink>
            {available ? (
              <Link to="/dashboard">Console</Link>
            ) : (
              <ExternalLink href={RUN_LOCALLY_DOCS_URL}>Console</ExternalLink>
            )}
          </nav>
        </div>
      </footer>
    </div>
  );
}

function ConsoleLink({
  available,
  label,
  className = 'cl-button',
}: {
  available: boolean;
  label: string;
  className?: string;
}) {
  return available ? (
    <Link to="/dashboard" className={className}>
      {label}
    </Link>
  ) : (
    <ExternalLink href={RUN_LOCALLY_DOCS_URL} className={className}>
      {label}
    </ExternalLink>
  );
}

function useLandingSectionHashSync() {
  useEffect(() => {
    if (typeof IntersectionObserver !== 'function') {
      return;
    }

    const sections = LANDING_SECTION_IDS.map((id) => document.getElementById(id)).filter(
      (section): section is HTMLElement => Boolean(section)
    );
    if (sections.length === 0) {
      return;
    }

    let activeSectionId = window.location.hash.slice(1);
    const updateHash = (sectionId: string) => {
      if (activeSectionId === sectionId) {
        return;
      }

      activeSectionId = sectionId;
      window.history.replaceState(
        window.history.state,
        '',
        `${window.location.pathname}${window.location.search}#${sectionId}`
      );
    };

    const observer = new IntersectionObserver(
      (entries) => {
        const visibleEntry = entries
          .filter((entry) => entry.isIntersecting)
          .sort((left, right) => right.intersectionRatio - left.intersectionRatio)[0];

        if (visibleEntry?.target.id) {
          updateHash(visibleEntry.target.id);
        }
      },
      {
        rootMargin: '-35% 0px -50% 0px',
        threshold: [0, 0.2, 0.5, 0.8],
      }
    );

    sections.forEach((section) => observer.observe(section));

    return () => observer.disconnect();
  }, []);
}

function isSameOriginHref(href: string): boolean {
  if (typeof window === 'undefined') return false;
  if (href.startsWith('/') || href.startsWith('#')) return true;
  try {
    return new URL(href, window.location.href).origin === window.location.origin;
  } catch {
    return false;
  }
}

function ExternalLink({
  href,
  children,
  className,
}: {
  href: string;
  children: ReactNode;
  className?: string;
}) {
  const sameOrigin = isSameOriginHref(href);
  return (
    <a
      href={href}
      {...(sameOrigin ? {} : { target: '_blank', rel: 'noreferrer' })}
      className={className}
    >
      {children}
    </a>
  );
}
