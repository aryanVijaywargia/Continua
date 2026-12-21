import { LoaderCircle } from 'lucide-react';
import { Btn } from '../../components/DebuggerKit';

/** What the user can do while the server waits for a sign-in. url is '' after a reload of the page. */
export function SignInWaiting({
  url,
  onCancel,
}: {
  url: string;
  /** Not set where another button cancels. */
  onCancel?: () => void;
}) {
  return (
    <div className="flex flex-col gap-2 text-xs text-fg-2">
      <p role="status" className="m-0 flex items-center gap-1.5 text-fg">
        <LoaderCircle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 motion-safe:animate-spin" />
        Finish the sign-in in the other tab.
      </p>
      <p className="m-0">
        The provider sends that tab back to 127.0.0.1, which is this machine. When Continua runs on
        another machine or in a container, the tab cannot reach it: cancel, and use an API key.
      </p>
      <div className="flex flex-wrap items-center gap-3">
        {onCancel ? (
          <Btn autoFocus kind="secondary" size="sm" type="button" onClick={onCancel}>
            Cancel
          </Btn>
        ) : null}
        {url ? (
          <a className="font-medium text-accent hover:underline" href={url} rel="noreferrer" target="_blank">
            Open the sign-in page again
          </a>
        ) : null}
      </div>
    </div>
  );
}
