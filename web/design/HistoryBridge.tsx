import { useEffect, useRef } from 'react';
import { useLocation, useNavigate, useNavigationType } from 'react-router-dom';

/** Lets the Back and Forward buttons of the browser move through the pages of the design. */
export function HistoryBridge() {
  const location = useLocation();
  const navigate = useNavigate();
  const type = useNavigationType();
  const index = useRef(0);
  const shown = useRef(location.key);

  useEffect(() => {
    if (shown.current === location.key) return;
    shown.current = location.key;
    if (type !== 'PUSH') return;
    index.current += 1;
    window.history.pushState({ design: index.current }, '');
  }, [location.key, type]);

  useEffect(() => {
    const move = (event: PopStateEvent) => {
      const state = event.state as { design?: number } | null;
      const next = state?.design ?? 0;
      const by = next - index.current;
      index.current = next;
      if (by !== 0) navigate(by);
    };
    window.addEventListener('popstate', move);
    return () => window.removeEventListener('popstate', move);
  }, [navigate]);

  return null;
}
