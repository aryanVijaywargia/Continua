import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { PolicyProblem, PolicyTestResponse, PolicyWarning } from '../api/client';
import { readRawJson } from '../utils/rawJson';
import examplePolicy from './policy/examplePolicy.json?raw';
import { jsonResponse, readRequestUrl, renderTraceRoutes, type RequestInput } from './testUtils';

const BUILT_IN = '{"version":1,"defaults":{"verdict":"allow"},"servers":{}}';
const REFUND =
  '{"servers":{"payments":{"tools":[{"match":"get_*","effect":"read"},{"match":"refund","verdict":"allow","undo":"irreversible","when":{"path":"$.id","op":"==","value":9007199254740993}}]}}}';
const IRREVERSIBLE: PolicyWarning = {
  code: 'irreversible_allowed',
  message: 'Nothing can undo this write, and the rule allows it without an approval.',
  rule: 'servers.payments.tools[1]',
};

/** The answer of the server to a Policy request. Its document has the digits of doc. */
function policyResponse(version: number, doc: string, warnings: PolicyWarning[] = []): Response {
  const createdAt = version > 0 ? '"created_at":"2026-12-20T10:00:00Z",' : '';
  return new Response(
    `{"version":${version},${createdAt}"warnings":${JSON.stringify(warnings)},"doc":${doc}}`,
    { headers: { 'Content-Type': 'application/json' } }
  );
}

function invalidPolicy(problems: PolicyProblem[]): Response {
  return jsonResponse(
    { code: 'invalid_policy', message: 'invalid policy', detail: { problems } },
    400
  );
}

type Answer = () => Response | Promise<Response>;

/** A server whose answers a test can change. It records the bodies as they came. */
function fakeServer(answers: { get: Answer; put?: Answer; test?: Answer }) {
  const server = { ...answers, puts: [] as string[], tests: [] as string[] };
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInput, init?: RequestInit) => {
      const { pathname } = new URL(readRequestUrl(input), 'http://localhost');
      if (pathname === '/v1/policy' && init?.method === 'PUT') {
        server.puts.push(String(init.body));
        return server.put!();
      }
      if (pathname === '/v1/policy') {
        return server.get();
      }
      if (pathname === '/v1/policy:test') {
        server.tests.push(String(init?.body));
        return server.test!();
      }
      if (pathname === '/api/traces') {
        return jsonResponse({ traces: [], total: 0 });
      }
      throw new Error(`Unhandled request: ${pathname}`);
    })
  );
  return server;
}

async function openPolicyPage() {
  const user = userEvent.setup();
  const view = renderTraceRoutes(['/engine/policy']);
  const editor = await screen.findByRole<HTMLTextAreaElement>('textbox', {
    name: 'Policy document (JSON)',
  });
  const type = (text: string) => fireEvent.change(editor, { target: { value: text } });
  const save = () => user.click(screen.getByRole('button', { name: 'Save' }));
  return { ...view, editor, save, type, user };
}

const RULE_A = '{"match":"delete_a","verdict":"deny"}';
const RULE_B = '{"match":"merge_b","verdict":"deny"}';

function policyOf(...rules: string[]): string {
  return readRawJson(`{"servers":{"s":{"tools":[${rules.join(',')}]}}}`).formatted;
}

function notEnforced(index: number): PolicyWarning {
  return {
    code: 'verdict_not_enforced',
    message: `not enforced ${index}`,
    rule: `servers.s.tools[${index}].verdict`,
  };
}

/** For each finding of a region: the match of the rule on its line, or null without a line. */
function rulesOfFindings(editor: HTMLTextAreaElement, region: string): Array<string | null> {
  const lines = editor.value.split('\n');
  return within(screen.getByRole('region', { name: region }))
    .getAllByRole('listitem')
    .map((item) => {
      const line = /Line (\d+)/.exec(item.textContent!)?.[1];
      const before = lines.slice(0, Number(line)).reverse();
      return line ? (/"match": "(.*)"/.exec(before.find((text) => text.includes('match'))!)?.[1] ?? '') : null;
    });
}

function selectedText(editor: HTMLTextAreaElement): string {
  return editor.value.slice(editor.selectionStart, editor.selectionEnd);
}

afterEach(() => {
  vi.unstubAllGlobals();
  window.sessionStorage.clear();
});

describe('PolicyPage', () => {
  it('shows the warning about an irreversible tool with allow beside its rule', async () => {
    fakeServer({ get: () => policyResponse(3, REFUND, [IRREVERSIBLE]) });
    const { editor, user } = await openPolicyPage();

    const warnings = within(screen.getByRole('region', { name: 'Warnings' }));
    expect(warnings.getByRole('heading')).toHaveTextContent('1 warning about version 3');
    expect(warnings.getByText('Warnings do not stop a save.')).toBeInTheDocument();
    const warning = warnings.getByRole('listitem');
    expect(warning).toHaveTextContent('Warning');
    expect(warning).toHaveTextContent('refund');
    expect(warning).toHaveTextContent(IRREVERSIBLE.message);
    expect(editor).toHaveAttribute('aria-invalid', 'false');

    const line = editor.value.split('\n').findIndex((text) => text.includes('"refund"'));
    await user.click(within(warning).getByRole('button', { name: `Line ${line}` }));
    expect(editor).toHaveFocus();
    expect(editor.value.slice(editor.selectionStart).startsWith('{\n')).toBe(true);
    expect(document.title).toBe('Policy · Continua');
  });

  it('says in one place that verdicts are not enforced', async () => {
    fakeServer({ get: () => policyResponse(0, BUILT_IN) });
    await openPolicyPage();

    expect(screen.getAllByText(/not enforce/)).toHaveLength(1);
    expect(screen.getByRole('region', { name: 'Verdicts are not enforced' })).toHaveTextContent(
      'This policy does not protect you today.'
    );
  });

  it('stores the example as the first policy, with its warnings', async () => {
    const server = fakeServer({
      get: () => policyResponse(0, BUILT_IN),
      put: () =>
        policyResponse(1, JSON.stringify(JSON.parse(examplePolicy)), [
          {
            code: 'verdict_not_enforced',
            message: 'The verdict deny is not enforced.',
            rule: 'servers.github.tools[2].verdict',
          },
        ]),
    });
    const { editor, save, user } = await openPolicyPage();
    expect(screen.getByText(/No policy is stored/)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Save' })).toHaveAttribute('aria-disabled', 'true');

    await user.click(screen.getByRole('button', { name: 'Insert the example' }));
    expect(editor).toHaveValue(examplePolicy.trimEnd());
    expect(readRawJson(examplePolicy).formatted).toBe(examplePolicy.trimEnd());
    await save();

    expect(await screen.findByText('Saved as version 1. It applies to new runs.')).toBeInTheDocument();
    expect(server.puts).toEqual([`{"base_version":0,"doc":${examplePolicy.trimEnd()}}`]);
    const warning = within(screen.getByRole('region', { name: 'Warnings' })).getByRole('listitem');
    expect(warning).toHaveTextContent('delete_*');
    await user.click(within(warning).getByRole('button'));
    expect(selectedText(editor)).toBe('"verdict": "deny"');
    expect(screen.queryByRole('button', { name: 'Insert the example' })).not.toBeInTheDocument();
  });

  it('keeps the digits of a large number, in the editor and in the request', async () => {
    const server = fakeServer({
      get: () => policyResponse(3, REFUND),
      put: () => policyResponse(4, REFUND.replace('get_*', 'list_*')),
    });
    const { editor, save, type } = await openPolicyPage();
    expect(editor.value).toContain('"value": 9007199254740993\n');

    type(editor.value.replace('get_*', 'list_*'));
    await save();
    await screen.findByText(/Saved as version 4/);
    expect(server.puts[0]).toContain('"value": 9007199254740993\n');
    expect(server.puts[0]).toMatch(/^{"base_version":3,/);
  });

  it('shows the problems of a refused save and goes to the first one', async () => {
    const problems = [
      { place: 'servers.payments.tools[1].verdict', message: 'must be one of allow, deny' },
      { place: 'servers.payments.tools[0].efect', message: 'unknown field' },
    ];
    fakeServer({ get: () => policyResponse(3, REFUND), put: () => invalidPolicy(problems) });
    const { editor, save, type } = await openPolicyPage();
    const text = editor.value.replace('"effect"', '"efect"').replace('"allow"', '"ask"');
    type(text);
    await save();

    const region = within(await screen.findByRole('region', { name: 'Problems' }));
    expect(region.getByRole('alert')).toHaveTextContent('Not saved: 2 problems');
    const [first, second] = region.getAllByRole('listitem');
    expect(first).toHaveTextContent('get_*');
    expect(first).toHaveTextContent('unknown field');
    expect(second).toHaveTextContent('refund');
    expect(editor).toHaveFocus();
    expect(selectedText(editor)).toBe('"efect": "read"');
    expect(editor).toHaveAttribute('aria-invalid', 'true');
    expect(editor).toHaveAccessibleDescription(/^unknown field/);
    expect(editor).toHaveValue(text);

    // A correction above it moves the second problem. The first line changed.
    type(text.replace('"efect": "read"', '"effect":\n"read"'));
    expect(first).toHaveTextContent('line changed');
    const line = editor.value.split('\n').findIndex((item) => item.includes('"ask"')) + 1;
    expect(within(second).getByRole('button', { name: `Line ${line}` })).toBeInTheDocument();
  });

  it('moves a mark only with its whole rule', async () => {
    fakeServer({
      get: () => policyResponse(3, policyOf(RULE_A, RULE_B), [notEnforced(0), notEnforced(1)]),
    });
    const { editor, type } = await openPolicyPage();
    const marked = () => rulesOfFindings(editor, 'Warnings');
    expect(marked()).toEqual(['delete_a', 'merge_b']);

    type(policyOf('{"match":"get_*","verdict":"allow"}', RULE_A, RULE_B));
    expect(marked()).toEqual(['delete_a', 'merge_b']);
    type(policyOf(RULE_B, RULE_A));
    expect(marked()).toEqual(['delete_a', 'merge_b']);
    // Only the format differs.
    type(JSON.stringify(JSON.parse(policyOf(RULE_A, RULE_B))).replace(/,"verdict/g, ',\n"verdict'));
    expect(screen.queryByText('line changed')).not.toBeInTheDocument();
    // The verdict did not change, but it belongs to another rule now.
    type(policyOf(RULE_A.replace('delete_a', 'other'), RULE_B));
    expect(marked()).toEqual([null, 'merge_b']);
    type(policyOf(RULE_B));
    expect(marked()).toEqual([null, 'merge_b']);
  });

  it('gives no line to one of two equal rules when it is not certain which it is', async () => {
    fakeServer({
      get: () => policyResponse(3, policyOf(RULE_A, RULE_A), [notEnforced(0), notEnforced(1)]),
    });
    const { editor, type } = await openPolicyPage();
    type(policyOf('{"match":"get_*"}', RULE_A, RULE_A));
    const buttons = within(screen.getByRole('region', { name: 'Warnings' })).getAllByRole('button');
    const verdictLines = editor.value
      .split('\n')
      .flatMap((text, index) => (text.includes('"verdict"') ? [`Line ${index + 1}`] : []));
    expect(buttons.map((button) => button.textContent)).toEqual(verdictLines);

    type(policyOf(RULE_A));
    expect(rulesOfFindings(editor, 'Warnings')).toEqual([null, null]);
  });

  it('moves a problem with its rule and drops it when the text is the stored one', async () => {
    fakeServer({
      get: () => policyResponse(3, policyOf(RULE_B)),
      put: () => invalidPolicy([{ place: 'servers.s.tools[0].verdct', message: 'unknown field' }]),
    });
    const { editor, save, type } = await openPolicyPage();
    const wrong = RULE_A.replace('verdict', 'verdct');
    type(policyOf(wrong, RULE_B));
    await save();
    await screen.findByRole('region', { name: 'Problems' });
    type(policyOf('{"match":"get_*"}', wrong, RULE_B));
    expect(rulesOfFindings(editor, 'Problems')).toEqual(['delete_a']);

    type(policyOf(RULE_B));
    expect(screen.queryByRole('region', { name: 'Problems' })).not.toBeInTheDocument();
    expect(editor).toHaveAttribute('aria-invalid', 'false');
  });

  it('finds out that a save was stored although its answer was lost', async () => {
    const server = fakeServer({ get: () => policyResponse(3, '{"version":1}') });
    server.put = () => {
      server.get = () => policyResponse(4, '{"servers":{}}');
      return Promise.reject(new TypeError('Failed to fetch'));
    };
    const { save, type } = await openPolicyPage();
    type('{"servers": {}}');
    await save();

    expect(await screen.findByText(/^Your text is stored: it is version 4\./)).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(window.sessionStorage).toHaveLength(0);
    type('{"servers": {"s": {}}}');
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByText(/^Unsaved text/)).toBeInTheDocument();
  });

  it('keeps a newer text when the answer of an older save comes late', async () => {
    let answer!: (response: Response) => void;
    fakeServer({
      get: () => policyResponse(3, '{"version":1}'),
      put: () => new Promise<Response>((resolve) => (answer = resolve)),
    });
    const { router, save, type, editor } = await openPolicyPage();
    type('{"servers": {}}');
    await save();
    await act(() => router.navigate('/traces'));
    await waitFor(() => expect(editor).not.toBeInTheDocument());
    await act(() => router.navigate('/engine/policy'));
    const name = 'Policy document (JSON)';
    const newer = '{"servers": {"newer": {}}}';
    fireEvent.change(await screen.findByRole('textbox', { name }), { target: { value: newer } });

    answer(policyResponse(4, '{"servers":{}}'));
    expect(await screen.findByRole('heading', { name: 'Version 4 is active now' })).toBeInTheDocument();
    expect(screen.getByRole('textbox', { name })).toHaveValue(newer);
    expect(window.sessionStorage.getItem('continua_policy_draft')).toContain('newer');
  });

  it('sends one request for two clicks in a row', async () => {
    const server = fakeServer({
      get: () => policyResponse(3, '{"version":1}'),
      put: () => policyResponse(4, '{"servers":{}}'),
    });
    const { type } = await openPolicyPage();
    type('{"servers": {}}');
    const button = screen.getByRole('button', { name: 'Save' });
    act(() => {
      button.click();
      button.click();
    });
    await screen.findByText(/Saved as version 4/);
    expect(server.puts).toHaveLength(1);
  });

  it('does not promise a copy of the text when the browser tab has no room for it', async () => {
    fakeServer({ get: () => policyResponse(3, '{"version":1}') });
    const { type } = await openPolicyPage();
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('full', 'QuotaExceededError');
    });
    type('{"servers": {}}');
    setItem.mockRestore();
    expect(screen.getByText(/no room for a copy of it: save it before/)).toBeInTheDocument();
    type('{"servers": {"s": {}}}');
    expect(screen.getByText(/This browser tab keeps it/)).toBeInTheDocument();
  });

  it('shows where a text stops to be JSON and sends nothing', async () => {
    const server = fakeServer({ get: () => policyResponse(3, REFUND) });
    const { editor, save, type } = await openPolicyPage();
    type('{\n  "version": 1,\n}');
    await save();

    const problems = within(await screen.findByRole('region', { name: 'Problems' }));
    expect(problems.getByRole('listitem')).toHaveTextContent('Remove the comma before this "}"');
    expect(problems.getByRole('button', { name: 'Line 3' })).toBeInTheDocument();
    expect(selectedText(editor)).toBe('}');
    expect(server.puts).toEqual([]);
  });

  it('keeps the text when another version came in between, and compares or replaces it', async () => {
    const server = fakeServer({
      get: () => policyResponse(3, '{"version":1}'),
      put: () => jsonResponse({ code: 'policy_changed', message: 'version 4 is active' }, 409),
    });
    const { editor, save, type, user } = await openPolicyPage();
    const mine = '{"version": 1, "servers": {"mine": {}}}';
    type(mine);
    server.get = () => policyResponse(4, '{"version":1,"servers":{"theirs":{}}}');
    await save();

    const conflict = within(
      (await screen.findByRole('heading', { name: 'Version 4 is active now' })).closest('section')!
    );
    expect(editor).toHaveValue(mine);
    expect(screen.getByRole('button', { name: 'Save' })).toHaveAttribute('aria-disabled', 'true');

    await user.click(conflict.getByRole('button', { name: 'Compare' }));
    const dialog = screen.getByRole('dialog', { name: 'Version 4 and your text' });
    expect(dialog).toHaveTextContent(/- +"theirs": \{\}/);
    expect(dialog).toHaveTextContent(/\+ +"mine": \{\}/);
    await user.keyboard('{Escape}');

    await user.click(conflict.getByRole('button', { name: /^Keep my text/ }));
    server.put = () => policyResponse(5, '{"version":1,"servers":{"mine":{}}}');
    await save();
    await screen.findByText(/Saved as version 5/);
    expect(server.puts[1]).toBe(`{"base_version":4,"doc":${mine}}`);
  });

  it('loads the new version only after the user agrees to lose the text', async () => {
    const server = fakeServer({ get: () => policyResponse(3, '{"version":1}') });
    const { editor, queryClient, type, user } = await openPolicyPage();
    type('{"servers": {}}');
    // The page finds the new version by itself, such as when the window gets the focus.
    server.get = () => policyResponse(4, '{"version":1,"servers":{"theirs":{}}}');
    await queryClient.invalidateQueries({ queryKey: ['policy'] });

    await user.click(await screen.findByRole('button', { name: 'Load version 4' }));
    await user.click(screen.getByRole('button', { name: 'Keep editing' }));
    expect(editor).toHaveValue('{"servers": {}}');
    await user.click(screen.getByRole('button', { name: 'Load version 4' }));
    await user.click(screen.getByRole('button', { name: 'Discard my text' }));
    expect(editor.value).toContain('theirs');
    expect(editor).toHaveFocus();
    expect(screen.queryByRole('heading', { name: 'Version 4 is active now' })).not.toBeInTheDocument();
  });

  it('keeps the text after a failed request and after the user leaves the page', async () => {
    const server = fakeServer({
      get: () => policyResponse(3, '{"version":1}'),
      put: () => Promise.reject(new TypeError('Failed to fetch')),
    });
    const { editor, router, save, type } = await openPolicyPage();
    type('{"servers": {}}');
    await save();
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'this page does not know if your text was stored. It is still in the editor, and you can save it again: Failed to fetch'
    );
    expect(editor).toHaveValue('{"servers": {}}');
    const unload = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(unload);
    expect(unload.defaultPrevented).toBe(true);

    await act(() => router.navigate('/traces'));
    await waitFor(() => expect(editor).not.toBeInTheDocument());
    await act(() => router.navigate('/engine/policy'));
    expect(await screen.findByRole('textbox', { name: 'Policy document (JSON)' })).toHaveValue(
      '{"servers": {}}'
    );
    server.put = () => policyResponse(4, '{"servers":{}}');
    await save();
    await screen.findByText(/Saved as version 4/);
    expect(window.sessionStorage).toHaveLength(0);
    const quiet = new Event('beforeunload', { cancelable: true });
    window.dispatchEvent(quiet);
    expect(quiet.defaultPrevented).toBe(false);
  });

  it('tests a call against the stored policy', async () => {
    const result: PolicyTestResponse = {
      verdict: 'require_approval',
      effect: 'write',
      policy_version: 3,
      rule: 'servers.payments.tools[1]',
      gate_timeout: '30m',
      on_timeout: 'deny',
    };
    const server = fakeServer({
      get: () => policyResponse(3, REFUND),
      test: () => jsonResponse(result),
    });
    const { editor, type, user } = await openPolicyPage();
    const panel = within(screen.getByRole('region', { name: 'Test a call' }));
    await user.type(panel.getByLabelText('Server'), 'payments');
    await user.type(panel.getByLabelText('Tool'), 'refund');
    const args = panel.getByLabelText('Arguments (JSON)');
    fireEvent.change(args, { target: { value: '{"id": 1' } });
    await user.click(panel.getByRole('button', { name: 'Test' }));
    expect(await panel.findByRole('alert')).toHaveTextContent('Line 1: "," or "}" is missing here');
    expect(server.tests).toEqual([]);

    fireEvent.change(args, { target: { value: '{"id": 9007199254740993}' } });
    await user.click(panel.getByRole('button', { name: 'Test' }));
    expect(await panel.findByText('Require approval')).toBeInTheDocument();
    expect(panel.getByText('Write')).toBeInTheDocument();
    expect(panel.getByText('Up to 30m for a decision. Without one, the verdict is deny.')).toBeInTheDocument();
    expect(server.tests).toEqual([
      '{"server":"payments","tool":"refund","read_only_hint":false,"args":{"id": 9007199254740993}}',
    ]);
    await user.click(panel.getByRole('button', { name: /^Line/ }));
    expect(editor).toHaveFocus();

    // The line stays with the rule: below a new rule, and gone when the rule changes.
    const stored = editor.value;
    type(stored.replace('"tools": [', '"tools": [\n{"match": "new"},'));
    await user.click(panel.getByRole('button', { name: /^Line/ }));
    expect(editor.value.slice(editor.selectionStart)).toMatch(/^{\s+"match": "refund"/);
    type(stored.replace('refund', 'pay'));
    expect(panel.queryByRole('button', { name: /^Line/ })).not.toBeInTheDocument();
    expect(panel.getByText(/Your unsaved text is not part of the test/)).toBeInTheDocument();
    await user.type(panel.getByLabelText('Tool'), 's');
    expect(panel.queryByText('Require approval')).not.toBeInTheDocument();
  });

  it('removes the result of a test when a new version is stored', async () => {
    const result = { verdict: 'allow', effect: 'write', policy_version: 3 };
    fakeServer({
      get: () => policyResponse(3, REFUND),
      put: () => policyResponse(4, '{"version":1}'),
      test: () => jsonResponse(result),
    });
    const { save, type, user } = await openPolicyPage();
    const panel = within(screen.getByRole('region', { name: 'Test a call' }));
    await user.type(panel.getByLabelText('Server'), 'payments');
    await user.type(panel.getByLabelText('Tool'), 'pay');
    await user.click(panel.getByRole('button', { name: 'Test' }));
    expect(await panel.findByText('No rule. A default decides.')).toBeInTheDocument();

    type('{"version": 1}');
    expect(panel.getByText('Allow')).toBeInTheDocument();
    await save();
    await screen.findByText(/Saved as version 4/);
    expect(panel.queryByText('Allow')).not.toBeInTheDocument();
  });

  it('says that a server on Postgres has no policy', async () => {
    fakeServer({
      get: () => jsonResponse({ code: 'engine_unavailable', message: 'SQLite only' }, 501),
    });
    renderTraceRoutes(['/engine/policy']);
    expect(await screen.findByRole('heading', { name: 'This server has no policy' })).toBeInTheDocument();
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
  });

  it('offers a retry when the policy does not load', async () => {
    const server = fakeServer({
      get: () => jsonResponse({ code: 'engine_owned_elsewhere', message: 'Another process' }, 409),
    });
    renderTraceRoutes(['/engine/policy']);
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the policy: Another process');
    server.get = () => policyResponse(1, '{}');
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByRole('textbox', { name: 'Policy document (JSON)' })).toHaveValue('{}');
  });
});
