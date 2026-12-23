import { SetupButton } from '../work/SetupButton';
import { serverName } from '../words';
import type { Server } from './serverWords';

/** Switches the server off at once, when Continua can. */
export function ServerOff({
  isNamed = false,
  main = false,
  server: { off, row },
}: {
  /** Says the name to a screen reader, for a list with several of these buttons. */
  isNamed?: boolean;
  main?: boolean;
  server: Server;
}) {
  if (!off) return null;
  const name = serverName(row.name);
  return (
    <SetupButton
      {...off.request}
      done={`${name} is switched off in ${off.where}. New sessions start without it.`}
      label="Switch it off"
      main={main}
      what={isNamed ? name : undefined}
    />
  );
}

/** For which projects the button is, before the click. */
export const OffFor = ({ off }: Pick<Server, 'off'>) =>
  off ? (
    <span className="mt-1 block text-xs text-fg-3">{`“Switch it off” is for ${off.where}.`}</span>
  ) : null;
