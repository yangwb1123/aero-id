// Synthetic CommandIntent HTTP seam only: no OIDC, source, storage or real grants.
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import {
  accountDatasets,
  accountSummaryFixture,
} from "./account-summary-data.mjs";
import { capabilityFixture } from "./resources-data.mjs";

export const scopedTaskAccountID = "01800000-0000-7000-8000-000000000002";
export const scopedTaskIntentID = "01800000-0000-7000-8000-000000000081";
export const scopedTaskJobID = "01800000-0000-7000-8000-000000000053";
export const scopedTaskSourceScope = "same-opaque-reference";
const digest = (value) =>
  `v1:${createHash("sha256").update(value).digest("hex")}`;
const sourceReference = {
  id: "01800000-0000-7000-8000-000000000031",
  source: "aero-vault",
  source_region: "local",
  source_account_id: "vault-native-account",
  scope_type: "tenant",
  scope_id: scopedTaskSourceScope,
  status: "active",
  version: 17,
  generated_at: "2026-10-16T00:00:00Z",
  last_synced_at: "2026-10-16T00:00:01Z",
};
const capabilityNames = [
  ["account.self.read", "self"],
  ["account.self.sync", "self"],
  ["account.self.export", "self"],
  ["source.sync", "global"],
  ["account.export", "global"],
  ["operation.read", "global"],
  ["audit.read", "global"],
];
function capabilityReport(scenario) {
  const report = capabilityFixture("healthy");
  const denied = scenario === "scoped-task-denied";
  report.capabilities = capabilityNames.map(([name, scope]) => {
    const actionDenied = [
      "account.self.sync",
      "account.self.export",
      "source.sync",
      "account.export",
    ].includes(name);
    return {
      name,
      registered: true,
      enabled: true,
      authorization: denied && actionDenied ? "denied" : "allowed",
      authorization_scope: scope,
      available: !(denied && actionDenied),
    };
  });
  if (scenario === "scoped-task-source-disabled") {
    report.datasets.find((item) => item.name === "aero-vault.usage").enabled =
      false;
  }
  return report;
}
function jobRecord(plan) {
  const kind = plan?.kind ?? "sync";
  return {
    job_id: scopedTaskJobID,
    account_id: scopedTaskAccountID,
    actor_uid: "fixture-original-initiator",
    tenant_id: "tenant-demo",
    request_id: "scoped-task-fixture-request",
    job_type: kind,
    status: "completed",
    request: { datasets: plan?.datasets ?? [] },
    result:
      kind === "sync"
        ? {
            mode: "sync",
            sources: {
              "aero-vault": { status: "synced", count: 1, complete: true },
            },
          }
        : {
            selected_datasets: plan?.datasets ?? [],
            complete: true,
            coverage_complete: true,
            traversal_complete: true,
            dataset_count: 1,
            source_count: 1,
            membership_count: 0,
          },
    attempt: 1,
    created_at: "2026-10-16T09:00:00Z",
    updated_at: "2026-10-16T09:02:00Z",
    completed_at: "2026-10-16T09:02:00Z",
  };
}
function validatePlan(body) {
  assert.deepEqual(Object.keys(body).sort(), ["account_id", "plan"]);
  assert.equal(body.account_id, scopedTaskAccountID);
  const plan = body.plan;
  assert.deepEqual(Object.keys(plan).sort(), ["datasets", "kind"]);
  assert(["sync", "export"].includes(plan.kind));
  assert(plan.datasets.length > 0 && plan.datasets.length <= 11);
  assert.equal(new Set(plan.datasets).size, plan.datasets.length);
  assert(
    plan.datasets.every(
      (name) =>
        name.startsWith("aero-vault.") &&
        accountDatasets.some(
          (item) => item.name === name && item.source === "aero-vault",
        ),
    ),
  );
  return structuredClone(plan);
}
export function createScopedAccountTaskAPI() {
  let intent;
  let originalKey;
  let activeScenario;
  let prepareCount = 0;
  let executeCount = 0;
  const facts = [];
  function reset(scenario) {
    if (activeScenario === scenario) return;
    activeScenario = scenario;
    intent = undefined;
    originalKey = undefined;
    prepareCount = 0;
    executeCount = 0;
  }
  async function response(url, scenario, request) {
    if (request.method() === "GET" && url.pathname === "/v1/me/capabilities") {
      reset(scenario);
      return { data: capabilityReport(scenario) };
    }
    if (request.method() === "POST") {
      assert(
        [
          "scoped-task-normal",
          "scoped-task-mobile",
          "scoped-task-source-disabled",
          "scoped-task-lost-prepare",
          "scoped-task-lost-execute",
        ].includes(scenario),
        "ineligible scenario cannot send a command",
      );
      if (url.pathname === "/v1/command-intents") {
        assert.equal(
          ++prepareCount,
          1,
          "one explicit preparation only, no changed-plan replacement or retry",
        );
        originalKey = await request.headerValue("Idempotency-Key");
        assert.match(originalKey, /^[0-9a-f-]{36}$/);
        const plan = validatePlan(request.postDataJSON());
        facts.push({
          scenario,
          action: "prepare",
          key_digest: digest(originalKey),
          plan,
        });
        intent = {
          intent_id: scopedTaskIntentID,
          schema_version: 1,
          account_id: scopedTaskAccountID,
          tenant_id: "tenant-demo",
          client_id: "browser-fixture",
          issuer: "https://fixture.invalid",
          version: 1,
          status: "prepared",
          plan,
          preconditions: {
            account_status: "active",
            home_region: "local",
            writer_epoch: 3,
            resolver_version: "fixture-v1",
            snapshots: [],
          },
          confirmation_digest: `v1:${"a".repeat(64)}`,
          destructive: false,
          authorization_version: "unsupported",
          resource_authorization: "unknown",
          created_at: new Date(Date.now() - 1000).toISOString(),
          expires_at: new Date(Date.now() + 300000).toISOString(),
        };
        if (scenario === "scoped-task-lost-prepare") return { abort: true };
        return { status: 201, data: structuredClone(intent) };
      }
      assert.equal(
        url.pathname,
        `/v1/command-intents/${scopedTaskIntentID}/execute`,
        "no direct creation, Run, Reconcile or source calls",
      );
      assert(intent && originalKey);
      assert.equal(++executeCount, 1, "no automatic execution or retry");
      assert.deepEqual(request.postDataJSON(), {
        version: 1,
        confirmation_digest: intent.confirmation_digest,
      });
      facts.push({
        scenario,
        action: "execute",
        intent_id: intent.intent_id,
        version: 1,
        expires_at: intent.expires_at,
        datasets: [...intent.plan.datasets],
        original_plan_retained: true,
      });
      intent = {
        ...intent,
        status: "executed",
        version: 2,
        receipt_kind: "sync_job",
        receipt_id: scopedTaskJobID,
      };
      if (scenario === "scoped-task-lost-execute") return { abort: true };
      return { data: structuredClone(intent) };
    }
    assert.equal(request.method(), "GET");
    if (url.pathname === "/v1/me/sources") {
      assert.equal(url.searchParams.get("limit"), "50");
      return {
        data: { sources: [structuredClone(sourceReference)], next_cursor: "" },
      };
    }
    if (url.pathname === "/v1/me/memberships") {
      assert.equal(url.searchParams.get("limit"), "50");
      return { data: { memberships: [], next_cursor: "" } };
    }
    if (url.pathname === "/v1/account-datasets")
      return { data: { datasets: accountDatasets } };
    if (url.pathname === "/v1/me/data") {
      const selected = url.searchParams.getAll("dataset");
      assert(selected.length > 0);
      assert(
        selected.every(
          (name) =>
            name.startsWith("aero-vault.") &&
            accountDatasets.some(
              (item) => item.name === name && item.source === "aero-vault",
            ),
        ),
      );
      assert.equal(url.searchParams.get("consistency"), "eventual");
      assert(
        [...url.searchParams.keys()].every((key) =>
          ["dataset", "consistency"].includes(key),
        ),
      );
      const result = accountSummaryFixture("healthy", selected);
      result.consistency = "eventual";
      return { data: result };
    }
    if (url.pathname === "/v1/sync/jobs")
      return {
        data: {
          jobs: intent?.status === "executed" ? [jobRecord(intent.plan)] : [],
          next_cursor: "",
        },
      };
    if (url.pathname === `/v1/sync/jobs/${scopedTaskJobID}`) {
      assert.equal(intent?.status, "executed");
      return { data: jobRecord(intent.plan) };
    }
    if (url.pathname === "/v1/command-intents/by-key") {
      assert(originalKey);
      assert.equal(await request.headerValue("Idempotency-Key"), originalKey);
      facts.push({
        scenario,
        action: "get-original-key",
        key_digest: digest(originalKey),
      });
      if (!intent)
        return {
          status: 404,
          error: {
            code: "command.not_found",
            message: "受控原键尚无回执；不证明在途请求不存在",
          },
        };
      return {
        data: {
          key_digest: digest(originalKey),
          intent: structuredClone(intent),
        },
      };
    }
    if (url.pathname === `/v1/command-intents/${scopedTaskIntentID}`) {
      assert(intent);
      facts.push({
        scenario,
        action: "get-original-intent",
        intent_id: intent.intent_id,
        status: intent.status,
        expires_at: intent.expires_at,
        datasets: [...intent.plan.datasets],
      });
      return { data: structuredClone(intent) };
    }
    throw new Error(`unexpected scoped account task path: ${url.pathname}`);
  }
  return { response, facts };
}
