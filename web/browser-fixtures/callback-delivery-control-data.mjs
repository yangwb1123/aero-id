import assert from "node:assert/strict";
import { jobAPIResponse } from "./job-results-data.mjs";

export const callbackControlID = "01800000-0000-7000-8000-000000000048";
const subscriptionsPath = "/v1/admin/callback-subscriptions";
const subscriptionPath = `${subscriptionsPath}/${callbackControlID}`;
export const callbackControlPath = subscriptionPath + "/delivery-state";
export const initialCallbackControlRevision = "9007199254740995";

export function createCallbackDeliveryControlAPI() {
  const stateByScenario = new Map();
  return function respond(url, scenario, request) {
    const disabled = scenario === "callback-delivery-control-denied";
    const wrongTenant = scenario === "callback-delivery-control-wrong-tenant";
    const method = request.method();
    if (url.pathname === "/v1/me/capabilities") {
      assert.equal(method, "GET");
      const { data } = jobAPIResponse(url, "job-export");
      for (const name of [
        "callback.read",
        "callback.manage",
        "callback.subscription_delivery_control",
      ]) {
        const allowed =
          !disabled || name !== "callback.subscription_delivery_control";
        data.capabilities.push({
          name,
          registered: true,
          enabled: true,
          available: allowed,
          authorization: allowed ? "allowed" : "denied",
          authorization_scope: "global",
        });
      }
      return { data };
    }
    if (url.pathname === subscriptionsPath) {
      assert.equal(method, "GET");
      assert.deepEqual([...url.searchParams], [["limit", "50"]]);
      return {
        data: {
          subscriptions: [
            {
              id: callbackControlID,
              owner_uid: "owned-fixture-actor",
              tenant_id: wrongTenant ? "fixture-other-tenant" : "tenant-demo",
              endpoint: "https://receiver.invalid/callback",
              enabled: true,
              verified: true,
              event_types: ["account.provisioned"],
              created_at: "2026-12-09T00:00:00Z",
            },
          ],
          next_cursor: "",
        },
      };
    }
    if (url.pathname === subscriptionPath + "/deliveries") {
      assert.equal(method, "GET");
      assert.deepEqual([...url.searchParams], [["limit", "50"]]);
      return { data: { deliveries: [], next_cursor: "" } };
    }
    assert.equal(url.pathname, callbackControlPath);
    assert.equal(url.search, "");
    assert(!disabled && !wrongTenant, "ineligible pause state request");
    const state = stateByScenario.get(scenario) ?? {
      subscription_id: callbackControlID,
      paused: false,
      revision: initialCallbackControlRevision,
      read: false,
    };
    stateByScenario.set(scenario, state);
    if (method === "GET") {
      assert(!request.postData(), "pause-state GET included a body");
      state.read = true;
    } else {
      assert.equal(method, "PATCH");
      assert.equal(state.read, true, "PATCH without a prior explicit GET");
      assert.deepEqual(request.postDataJSON(), {
        paused: !state.paused,
        expected_revision: state.revision,
      });
      state.paused = !state.paused;
      state.revision = String(BigInt(state.revision) + 1n);
      if (scenario === "callback-delivery-control-conflict") {
        state.read = false;
        return {
          status: 409,
          error: {
            code: "callback.delivery_control_conflict",
            message: "RAW-PAUSE-CONFLICT-MUST-NOT-RENDER",
          },
        };
      }
    }
    const { subscription_id, paused, revision } = state;
    return { data: { subscription_id, paused, revision } };
  };
}
