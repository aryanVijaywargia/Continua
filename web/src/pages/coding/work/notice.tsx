/** Says what Continua changed and offers to undo it, after the place of the button is gone. */

import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { useChangeCodingSetup, useChangeRepair, useCodingChangeTest } from '../queries';
import { testPath } from '../words';
import { NoticeContext, type Notice } from './useNotice';

export function NoticeProvider({ children }: { children: ReactNode }) {
  const [notice, setNotice] = useState<Notice>();
  // Another page can have its own way to undo it, and then this one would say something wrong.
  const { pathname } = useLocation();
  useEffect(() => setNotice(undefined), [pathname]);
  return (
    <NoticeContext.Provider value={setNotice}>
      {children}
      {notice ? (
        <Shown
          key={notice.repair ?? notice.changes?.join()}
          notice={notice}
          onClose={() => setNotice(undefined)}
        />
      ) : null}
    </NoticeContext.Provider>
  );
}

const LINK = 'underline underline-offset-[3px] max-md:min-h-[40px]';

function Shown({
  notice: { changes = [], repair = '', test, text },
  onClose,
}: {
  notice: Notice;
  onClose: () => void;
}) {
  const box = useRef<HTMLDivElement>(null);
  const setup = useChangeCodingSetup();
  const repairs = useChangeRepair(repair);
  const busy = setup.isPending || repairs.isPending;
  useEffect(() => box.current?.focus({ preventScroll: true }), []);
  const problem =
    setup.error?.message ??
    repairs.error?.message ??
    setup.data?.results.find(({ done }) => !done)?.problem;
  const isUndone = (setup.isSuccess || repairs.isSuccess) && !problem;
  return (
    <div
      ref={box}
      tabIndex={-1}
      role="status"
      className="fixed bottom-4 left-1/2 z-40 flex w-max max-w-[calc(100%-24px)] -translate-x-1/2 flex-wrap items-center gap-x-4 gap-y-1 rounded-[8px] border border-line-strong bg-tip px-3.5 py-2 font-medium text-tip-on shadow-lg focus-visible:!outline-none"
    >
      <span className="[overflow-wrap:anywhere]">
        {problem ?? (isUndone ? 'Undone. It is as it was before.' : text)}
      </span>
      {isUndone || (changes.length === 0 && !repair) ? null : (
        <button
          type="button"
          className={LINK}
          aria-disabled={busy || undefined}
          onClick={() => {
            if (busy) return;
            if (repair) repairs.mutate({ action: 'undo' });
            else setup.mutate({ action: 'bring_back', ids: [...changes] });
          }}
        >
          Undo
        </button>
      )}
      {test && !isUndone ? <TestLink change={test} /> : null}
      <button type="button" className={LINK} onClick={onClose}>
        Close
      </button>
    </div>
  );
}

/** Comes as soon as the look for earlier tasks is done, and only when a test can show if the line helps. */
function TestLink({ change }: { change: string }) {
  const { data } = useCodingChangeTest(change);
  return data?.command && data.shows_problem ? (
    <Link to={testPath(change)} className={`${LINK} inline-flex items-center`}>
      Test it
    </Link>
  ) : null;
}
