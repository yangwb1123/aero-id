import assert from "node:assert/strict";
import { jobAPIResponse, jobRequestID } from "./job-results-data.mjs";

// Opaque synthetic references only; never live identities, tokens or source data.
export const auditExactActorA =
  "Actor:操作者/part?x=1&tenant_id=other+%#@EXAMPLE,e\u0301";
export const auditExactActorB = "actor:B/not-yet-submitted";
export const auditExactTypeA = "Sync_Job.+%";
export const auditExactTypeB = "operation";
export const auditExactCursor = "opaque:original/part?value=%+&next=1";
export const auditExactRequestID = jobRequestID;

export function auditExactFiltersAPI(url, scenario) {
  if (url.pathname !== "/v1/audit/events") {
    assert(
      ["/v1/account-datasets", "/v1/me/capabilities", "/v1/sync/jobs"].includes(
        url.pathname,
      ) || /^\/v1\/sync\/jobs\/[\da-f-]+$/.test(url.pathname),
      "exact audit fixture must not request a source, artifact or new resource path",
    );
    return jobAPIResponse(url, "job-export");
  }
  const params = url.searchParams;
  const allowed = new Set([
    "actor_uid",
    "resource_type",
    "request_id",
    "cursor",
    "limit",
  ]);
  for (const key of params.keys()) {
    assert(
      allowed.has(key),
      "no tenant selection, fuzzy query or resource path",
    );
    assert.equal(
      params.getAll(key).length,
      1,
      "opaque values must not split into parameters",
    );
  }
  assert.equal(params.get("limit"), "50");
  const actor = params.get("actor_uid");
  const type = params.get("resource_type");
  assert(
    (actor === null && type === null) ||
      (actor === auditExactActorA && type === auditExactTypeA) ||
      (actor === auditExactActorB && type === auditExactTypeB),
    "conditions must be one exact submitted tuple",
  );
  assert([null, auditExactRequestID].includes(params.get("request_id")));
  const cursor = params.get("cursor");
  assert(
    [null, auditExactCursor].includes(cursor),
    "only the original opaque cursor is accepted",
  );
  if (
    scenario === "auditexact-first-failure" ||
    (scenario === "auditexact-page-failure" && cursor)
  )
    return {
      status: 503,
      error: { code: "audit.list_failed", message: "受控精确审计读取故障" },
    };
  return {
    data: {
      events: [
        {
          id: cursor
            ? "01800000-0000-7000-8000-000000000081"
            : "01800000-0000-7000-8000-000000000080",
          action: cursor
            ? "auditexact.next"
            : actor === auditExactActorB
              ? "auditexact.updated"
              : actor === null
                ? "auditexact.direct"
                : "auditexact.first",
          source: "aero-id",
          actor_uid: actor ?? "fixture-authenticated-reader",
          resource_type: type ?? "sync_job",
          resource_id: "fixture-original-reference",
          occurred_at: "2026-10-22T01:00:00Z",
        },
      ],
      next_cursor: cursor ? "" : auditExactCursor,
    },
  };
}
