/** What the design needs from a browser that runs it in a closed frame, without a server. */

const PROJECT_ID = '00000000-0000-4000-8000-000000000001';

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

/** Answers the few requests of the console frame. The coding agents pages send none. */
export function answerWithoutServer() {
  window.fetch = async (input) => {
    const { pathname } = new URL(input instanceof Request ? input.url : String(input), 'http://design');
    if (pathname === '/api/projects') {
      return json({ projects: [{ id: PROJECT_ID, name: 'default' }], total: 1 });
    }
    if (pathname === '/api/health') return json({ status: 'ok', version: 'design', ai: false });
    return json({ code: 'engine_unavailable', message: 'The design has no server.' }, 501);
  };
}

/** The theme is kept in localStorage, which can throw in a closed frame. */
export function keepStorageInMemory() {
  try {
    window.localStorage.setItem('continua_design', '1');
    window.localStorage.removeItem('continua_design');
  } catch {
    const values = new Map<string, string>();
    const storage: Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> = {
      getItem: (key) => values.get(key) ?? null,
      setItem: (key, value) => void values.set(key, value),
      removeItem: (key) => void values.delete(key),
    };
    Object.defineProperty(window, 'localStorage', { value: storage, configurable: true });
  }
}
