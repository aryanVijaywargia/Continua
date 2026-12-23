import { useState } from 'react';
import { Action, SECOND_ACTION } from '../kit';
import { useSetHelperKey } from '../queries';
import { Problem, Row } from '../Row';
import { ConnectHelper } from '../work/ConnectHelper';
import { priceOf, useHelper } from '../work/helper';

/** Which agent does the repairs, and what they use. */
export function HelperRow() {
  const { helper, isReady, name } = useHelper();
  const [isOpen, setIsOpen] = useState(false);
  const save = useSetHelperKey();
  if (!helper) return null;
  const isOwnKey = helper.key_source === 'continua';
  /** The key that the person gave, also when the agent does not need it. */
  const last4 = helper.key_last4;
  return (
    <Row
      title={`Repairs with ${name}`}
      help={
        !isReady
          ? helper.state === 'missing'
            ? `${name} is not on this computer. The pages give you prompts to copy.`
            : `${name} is not signed in. The pages give you prompts to copy.`
          : isOwnKey
            ? `It uses the API key that you gave Continua${last4 ? `, which ends with ${last4}` : ''}. Each run costs money.`
            : helper.pays === 'api_key'
              ? `${name} has an API key of its own. Each run costs money.`
              : `It is signed in. ${priceOf(helper)}${last4 ? ` It does not use the API key that you gave Continua, which ends with ${last4}.` : ''}`
      }
      more={save.isError ? <Problem>{save.error.message}</Problem> : null}
    >
      {isOwnKey || last4 ? (
        <Action busy={save.isPending} onClick={() => save.mutate({ agent: helper.agent, key: '' })}>
          Delete the key
        </Action>
      ) : isReady ? null : (
        <button type="button" className={SECOND_ACTION} onClick={() => setIsOpen(true)}>
          Set it up
        </button>
      )}
      {isOpen ? <ConnectHelper helper={helper} onClose={() => setIsOpen(false)} /> : null}
    </Row>
  );
}
