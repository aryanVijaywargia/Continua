import { useState } from 'react';
import { CopyButton } from '../CopyButton';
import { TabPanel, Tabs } from '../ui/Tabs';
import { highlightPython } from './highlightPython';

const SDK_EXAMPLES = [
  {
    file: 'retries.py',
    code: `# fetch_data is supplied by your application
from continua import span, trace

@trace(name="resilient_agent")
def run(task_id):
    for attempt in range(1, 4):
        with span("fetch", kind="tool") as s:
            try:
                return fetch_data(task_id)
            except TimeoutError as exc:
                s.exception(exc, payload={"attempt": attempt})
                if attempt == 3: raise`,
  },
  {
    file: 'agent.py',
    code: `# call_llm is supplied by your application
from continua import Continua, span, trace

Continua.init(api_key="<project-api-key>", endpoint="http://localhost:8080")

@trace(name="research_agent")
def run(query):
    with span("plan", kind="llm") as s:
        s.set_input({"query": query})
        result = call_llm(query)
        s.set_llm_response("gpt-4", query, result)
    return {"answer": result}`,
  },
  {
    file: 'sessions.py',
    code: `# parse_code and call_llm belong to your application
from continua import session, span, trace

@trace(name="code_review")
def review(code):
    with span("parse", kind="tool"):
        parsed = parse_code(code)
    with span("review", kind="llm"):
        return call_llm({"parsed": parsed})

def review_all(files):
    with session("demo-review", user_id="u_123"):
        for code in files:
            review(code)`,
  },
] as const;

type ExampleFile = (typeof SDK_EXAMPLES)[number]['file'];

const TABS = SDK_EXAMPLES.map((example) => ({ id: example.file, label: example.file }));

export function SdkCodeWindow() {
  const [active, setActive] = useState<ExampleFile>(SDK_EXAMPLES[0].file);
  const example = SDK_EXAMPLES.find((item) => item.file === active) ?? SDK_EXAMPLES[0];

  return (
    <div className="cl-code-window">
      <Tabs
        className="cl-code-tabs"
        idPrefix="sdk-example"
        label="Python SDK examples"
        onChange={setActive}
        size="sm"
        tabs={TABS}
        value={active}
      />
      <TabPanel id={example.file} idPrefix="sdk-example">
        <pre tabIndex={0}>
          <code>
            {highlightPython(example.code).map((token, index) => (
              <span
                className={token.kind === 'plain' ? undefined : `cl-code-${token.kind}`}
                key={index}
              >
                {token.text}
              </span>
            ))}
          </code>
        </pre>
      </TabPanel>
      <div className="cl-code-footer">
        <span>Python instrumentation pattern</span>
        <CopyButton value={example.code} aria-label="Copy Python example" />
      </div>
    </div>
  );
}
