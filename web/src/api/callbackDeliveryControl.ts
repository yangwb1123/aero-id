import { isCanonicalCallbackID } from "./callbackDelivery";
import {
  AeroIdError,
  requireDataEnvelope,
  type AeroIdTransport,
} from "./transport";

export interface CallbackSubscriptionDeliveryState {
  readonly subscription_id: string;
  readonly paused: boolean;
  readonly revision: string;
}

const maxRevision = "9223372036854775807";

function validRevision(value: unknown): value is string {
  return (
    typeof value === "string" &&
    /^[1-9][0-9]{0,18}$/u.exec(value)?.[0] === value &&
    (value.length < maxRevision.length || value <= maxRevision)
  );
}

export function callbackDeliveryRevisionCanAdvance(revision: string): boolean {
  return validRevision(revision) && revision !== maxRevision;
}

function statePath(id: string): string {
  if (!isCanonicalCallbackID(id))
    throw new AeroIdError(0, "request.invalid", "Callback 订阅 ID 无效。");
  return `/admin/callback-subscriptions/${id}/delivery-state`;
}

function invalidState(): never {
  throw new AeroIdError(0, "response.invalid", "Callback 投递控制响应无效。");
}

function readState(
  response: unknown,
  id: string,
): CallbackSubscriptionDeliveryState {
  const data = requireDataEnvelope(response);
  const { subscription_id, paused, revision } = data;
  if (
    Object.keys(data).length !== 3 ||
    subscription_id !== id ||
    typeof paused !== "boolean" ||
    !validRevision(revision)
  )
    invalidState();
  return { subscription_id, paused, revision };
}

export async function readCallbackSubscriptionDeliveryState(
  transport: AeroIdTransport,
  subscriptionID: string,
  signal?: AbortSignal,
): Promise<CallbackSubscriptionDeliveryState> {
  return readState(
    await transport.request("GET", statePath(subscriptionID), { signal }),
    subscriptionID,
  );
}

export async function updateCallbackSubscriptionDeliveryState(
  transport: AeroIdTransport,
  original: CallbackSubscriptionDeliveryState,
  paused: boolean,
  signal?: AbortSignal,
): Promise<CallbackSubscriptionDeliveryState> {
  const { subscription_id, revision, paused: wasPaused } = original;
  const path = statePath(subscription_id);
  if (
    typeof paused !== "boolean" ||
    typeof wasPaused !== "boolean" ||
    paused === wasPaused ||
    !callbackDeliveryRevisionCanAdvance(revision)
  )
    throw new AeroIdError(0, "request.invalid", "Callback 投递控制条件无效。");
  const response = await transport.request("PATCH", path, {
    body: { paused, expected_revision: revision },
    signal,
  });
  const updated = readState(response, subscription_id);
  if (
    updated.paused !== paused ||
    updated.revision !== String(BigInt(revision) + 1n)
  )
    invalidState();
  return updated;
}
