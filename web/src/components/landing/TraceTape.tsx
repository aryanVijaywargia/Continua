const SCALE = ['0.0s', '0.7s', '1.4s', '2.1s', '2.8s', '3.5s', '4.2s'];

// Positions are percentages of the 4.2s trace.
const BARS = [
  { label: 'research_agent · trace · 4.20s · 1 retry', left: 0, width: 100, tone: 'trace' },
  { label: 'plan · llm · 0.90s', left: 0, width: 21.4, tone: 'llm' },
  { label: 'search_sources · timeout 1,300ms', left: 21.4, width: 31, tone: 'err' },
  { label: 'retry · 630ms', left: 53.6, width: 15, tone: 'tool' },
  { label: 'write_answer · llm · 1.32s', left: 68.6, width: 31.4, tone: 'llm' },
] as const;

/** The hero figure: one sample trace drawn as a recorder tape. */
export function TraceTape() {
  return (
    <figure
      className="cl-tape-figure"
      aria-label="Sample trace of research_agent. A tool call times out at 1,300 milliseconds. The next attempt completes in 630 milliseconds."
    >
      <div className="cl-tape">
        <div className="cl-tape-inner">
          <div className="cl-tape-holes" />
          <div className="cl-tape-track">
            <span className="cl-tape-pen" aria-hidden="true" />
            <div className="cl-tape-scale">
              {SCALE.map((mark) => (
                <span key={mark}>{mark}</span>
              ))}
            </div>
            {BARS.map((bar) => (
              <div className="cl-tape-row" key={bar.label}>
                <span
                  className={`cl-tape-bar cl-tape-bar-${bar.tone}`}
                  style={{ left: `${bar.left}%`, width: `${bar.width}%` }}
                >
                  {bar.label}
                </span>
              </div>
            ))}
            <div className="cl-tape-notes">
              <span className="cl-tape-note cl-tape-note-err" style={{ left: '21.4%' }}>
                TimeoutError
                <br />
                Source request exceeded 1,300ms.
              </span>
              <span className="cl-tape-note" style={{ left: '53.6%' }}>
                Next attempt
                <br />
                completed in 630ms.
              </span>
            </div>
          </div>
          <div className="cl-tape-holes" />
        </div>
      </div>
      <figcaption className="cl-wrap cl-tape-caption">
        Sample trace. A timeout, a retry, and the whole story, as the debugger records it.
      </figcaption>
    </figure>
  );
}
