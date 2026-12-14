import assert from "node:assert/strict";
import { jobAPIResponse } from "./job-results-data.mjs";

const subscriptionA = "01800000-0000-7000-8000-000000000041";
const subscriptionB = "01800000-0000-7000-8000-000000000042";
export const deadLetterA = "01800000-0000-7000-8000-000000000081";
export const deadLetterB = "01800000-0000-7000-8000-000000000080";
export const deadLetterBPath = `/v1/admin/callback-subscriptions/${subscriptionB}/deliveries/${deadLetterB}`;
const timestamp = "2026-11-04T01:10:00Z";

function delivery(id, subscriptionID, eventSuffix) {
  return {
    id,
    subscription_id: subscriptionID,
    event_id: `01800000-0000-7000-8000-0000000000${eventSuffix}`,
    tenant_id: "tenant-demo",
    action: "account.provisioned",
    status: "dead_letter",
    attempt: 8,
    revision: 7,
    lease_generation: 8,
    next_attempt_at: timestamp,
    status_code: 503,
    error_code: "callback.delivery_failed",
    created_at: timestamp,
    updated_at: timestamp,
  };
}

const ownedDeliveries = [
  delivery(deadLetterA, subscriptionA, "91"),
  delivery(deadLetterB, subscriptionB, "92"),
];

export function callbackDeadLettersAPI(url, scenario) {
  if (url.pathname === "/v1/me/capabilities") {
    const { data } = jobAPIResponse(url, "job-export");
    data.capabilities.push(
      ...["callback.read", "callback.manage"].map((name) => {
        const readOnly =
          name === "callback.manage" &&
          scenario === "callback-dead-letters-read-only";
        return {
          name,
          authorization_scope: "global",
          authorization: "allowed",
          registered: true,
          enabled: !readOnly,
          available: !readOnly,
        };
      }),
    );
    return { data };
  }

  if (url.pathname === "/v1/admin/callback-subscriptions") {
    assert.deepEqual([...url.searchParams], [["limit", "50"]]);
    if (scenario === "callback-dead-letters-subscriptions-unavailable")
      return {
        status: 503,
        error: { code: "callback.list_failed", message: "受控订阅读取故障" },
      };
    return { data: { subscriptions: [], next_cursor: "" } };
  }

  if (url.pathname === deadLetterBPath) {
    assert.equal(url.search, "");
    const item = { ...ownedDeliveries[1] };
    if (scenario === "callback-dead-letters-status-changed") {
      item.status = "delivering";
      item.lease_until = "2026-11-04T01:10:30Z";
      item.revision += 1;
    }
    return { data: { delivery: item } };
  }

  assert.equal(url.pathname, "/v1/admin/callback-deliveries/dead-letters");
  assert.deepEqual([...url.searchParams], [["limit", "50"]]);
  if (scenario === "callback-dead-letters-unavailable")
    return {
      status: 503,
      error: {
        code: "callback.delivery_read_failed",
        message: "Synthetic private details",
      },
    };
  const deliveries =
    scenario === "callback-dead-letters-empty" ? [] : ownedDeliveries;
  return { data: { deliveries, next_cursor: "" } };
}
