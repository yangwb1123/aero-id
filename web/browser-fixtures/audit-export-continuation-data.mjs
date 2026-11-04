// Synthetic audit-export metadata seam only; no OIDC/source/storage acceptance.
import assert from "node:assert/strict";
import { capabilityFixture } from "./resources-data.mjs";
export const auditContinuationParentID = "01800000-0000-7000-8000-0000000000aa";
export const auditContinuationChildID = "01800000-0000-7000-8000-0000000000ab";
export const auditContinuationBusinessKey = `audit-export-continuation:${auditContinuationParentID}`;
export const auditContinuationListCursor = "original/+?%&opaque=continuation";
const accountID = "01800000-0000-7000-8000-000000000002";
const otherAccountID = "01800000-0000-7000-8000-000000000099";
const parentPath = `/v1/sync/jobs/${auditContinuationParentID}`;
const childPath = `/v1/sync/jobs/${auditContinuationChildID}`;
function parentRecord(scenario) {
  const result = {
    type: "audit_export",
    job_id: auditContinuationParentID,
    account_id: accountID,
    tenant_id: "tenant-demo",
    event_count: 100000,
    truncated: true,
    continuation_job_id: auditContinuationParentID,
    generated_at: "2026-10-16T09:00:00.123456789Z",
    expires_at: "2026-10-16T09:30:00.123456Z",
    artifact_deleted_at: "2026-10-16T09:10:00.123456Z",
  };
  if (scenario === "audit-continuation-not-truncated") result.truncated = false;
  if (scenario === "audit-continuation-missing-ref")
    delete result.continuation_job_id;
  if (scenario === "audit-continuation-wrong-ref")
    result.continuation_job_id = auditContinuationChildID;
  return {
    job_id: auditContinuationParentID,
    account_id: accountID,
    tenant_id: "tenant-demo",
    actor_uid: "fixture-original-initiator",
    job_type: "audit_export",
    status:
      scenario === "audit-continuation-partial"
        ? "partially_completed"
        : scenario === "audit-continuation-running"
          ? "running"
          : "completed",
    request_id: "audit-continuation-fixture-request",
    request: {},
    result,
    created_at: "2026-10-16T08:59:00.123456Z",
    updated_at: "2026-10-16T09:00:00.123456Z",
  };
}
function childRecord(scenario) {
  return {
    job_id: auditContinuationChildID,
    account_id: accountID,
    tenant_id: "tenant-demo",
    actor_uid:
      scenario === "audit-continuation-bad-child"
        ? "another-actor"
        : "fixture-original-initiator",
    job_type: "audit_export",
    status: "completed",
    idempotency_key: auditContinuationBusinessKey,
    request_id: "audit-continuation-child-request",
    request: { audit_export_continuation_job_id: auditContinuationParentID },
    result: {
      type: "audit_export",
      event_count: 0,
      truncated: false,
      generated_at: "2026-10-16T09:01:00.123456789Z",
      expires_at: "2026-10-16T09:31:00.123456Z",
    },
  };
}
function capabilities(scenario) {
  const report = capabilityFixture("healthy");
  const names = [
    "account.self.read",
    "operation.read",
    "audit.export",
    "audit.read",
  ];
  report.capabilities = names.map((name) => {
    const authorization =
      name === "audit.export" && scenario === "audit-continuation-denied"
        ? "denied"
        : name === "audit.read" &&
            scenario === "audit-continuation-unknown-capability"
          ? "unknown"
          : "allowed";
    return {
      name,
      registered: true,
      enabled: true,
      available: authorization === "allowed",
      authorization,
      authorization_scope: name === "account.self.read" ? "self" : "global",
    };
  });
  if (scenario === "audit-continuation-wrong-scope")
    report.account_id = otherAccountID;
  return report;
}
export function createAuditExportContinuationAPI() {
  let activeScenario;
  let submitted = false;
  let posts = 0;
  const facts = [];
  async function response(url, scenario, request) {
    assert(scenario.startsWith("audit-continuation-"));
    if (activeScenario !== scenario) {
      activeScenario = scenario;
      submitted = false;
      posts = 0;
    }
    const method = request.method();
    if (method === "POST") {
      assert(
        [
          "audit-continuation-normal",
          "audit-continuation-partial",
          "audit-continuation-mobile",
          "audit-continuation-lost-reply",
          "audit-continuation-bad-child",
          "audit-continuation-scan-limit",
          "audit-continuation-server-denied",
          "audit-continuation-bad-receipt",
        ].includes(scenario),
      );
      assert.equal(
        url.pathname,
        "/v1/audit/export",
        "no prepare/execute, Run, arbitrary cursor or source command",
      );
      assert.equal(url.search, "");
      assert.equal(
        ++posts,
        1,
        "no automatic POST replay or second continuation window",
      );
      assert.equal(
        await request.headerValue("Idempotency-Key"),
        auditContinuationBusinessKey,
      );
      assert.deepEqual(request.postDataJSON(), {
        idempotency_key: auditContinuationBusinessKey,
        continuation_job_id: auditContinuationParentID,
      });
      facts.push({
        scenario,
        action: "post-original-parent",
        parent_id: auditContinuationParentID,
        key: auditContinuationBusinessKey,
      });
      if (scenario === "audit-continuation-server-denied")
        return {
          status: 403,
          error: { code: "audit.forbidden", message: "受控拒绝" },
        };
      submitted = true;
      if (
        [
          "audit-continuation-lost-reply",
          "audit-continuation-scan-limit",
        ].includes(scenario)
      )
        return { abort: true };
      if (scenario === "audit-continuation-bad-receipt")
        return {
          status: 201,
          data: {
            job_id: "00000000-0000-0000-0000-000000000000",
            status: "pending",
            id: auditContinuationChildID,
          },
        };
      return {
        status: 201,
        data: {
          job_id: auditContinuationChildID,
          status: "pending",
          download_url: "https://untrusted.invalid/must-not-follow",
        },
      };
    }
    assert.equal(method, "GET");
    if (url.pathname === "/v1/me/capabilities")
      return { data: capabilities(scenario) };
    if (url.pathname === "/v1/account-datasets")
      return { data: { datasets: [] } };
    if (url.pathname === parentPath) return { data: parentRecord(scenario) };
    if (url.pathname === childPath) {
      assert(
        submitted,
        "no guessed child before the original POST or explicit recovery",
      );
      facts.push({
        scenario,
        action: "get-original-child",
        child_id: auditContinuationChildID,
      });
      return { data: childRecord(scenario) };
    }
    if (url.pathname === "/v1/sync/jobs") {
      assert.equal(url.searchParams.get("limit"), "50");
      assert(
        [...url.searchParams.keys()].every((name) =>
          ["limit", "cursor"].includes(name),
        ),
      );
      const cursor = url.searchParams.get("cursor");
      facts.push({ scenario, action: "list-original-actor", cursor });
      if (scenario === "audit-continuation-scan-limit" && submitted) {
        const index =
          cursor === null ? 0 : cursor === auditContinuationListCursor ? 1 : 2;
        if (index === 2) assert.equal(cursor, "original-third-page");
        return {
          data: {
            jobs: [parentRecord(scenario)],
            next_cursor:
              index === 0
                ? auditContinuationListCursor
                : index === 1
                  ? "original-third-page"
                  : "uncovered-fourth-page",
          },
        };
      }
      if (scenario === "audit-continuation-lost-reply" && submitted) {
        assert(cursor === null || cursor === auditContinuationListCursor);
        return {
          data: {
            jobs:
              cursor === null
                ? [parentRecord(scenario)]
                : [childRecord(scenario)],
            next_cursor: cursor === null ? auditContinuationListCursor : "",
          },
        };
      }
      return { data: { jobs: [parentRecord(scenario)], next_cursor: "" } };
    }
    throw new Error(
      `unexpected audit continuation fixture path: ${url.pathname}`,
    );
  }
  return { response, facts };
}
