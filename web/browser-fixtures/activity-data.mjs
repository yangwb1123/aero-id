import assert from "node:assert/strict";

// Synthetic metadata only. This is not a source or identity acceptance fixture.
export const activityCursor = "activity/+opaque?cursor=%&scope=original";
export const activityGeneratedAt = "2026-10-25T22:15:00Z";
export const activityOccurredAt = "2026-10-24T10:00:00Z";
export function activityCapabilityFixture() {
  return {
    schema_version: 1,
    account_id: "01800000-0000-7000-8000-000000000002",
    tenant_id: "tenant-activity-fixture",
    client_id: "activity-fixture",
    issuer: "https://fixture.invalid",
    home_region: "local",
    local_region: "local",
    generated_at: activityGeneratedAt,
    authorization_version: "unsupported",
    partial: false,
    capabilities: [
      {
        name: "account.self.read",
        registered: true,
        enabled: true,
        authorization: "allowed",
        authorization_scope: "self",
        available: true,
      },
    ],
    datasets: [],
  };
}
function event(id) {
  return {
    event_id: id,
    source: "aero-im",
    event_type: "activity.observed",
    occurred_at: activityOccurredAt,
    status: "recorded",
    operation_id: "opaque-operation",
    body: "UNAPPROVED-FIELD-MUST-NOT-RENDER",
    bytes: "UNAPPROVED-FIELD-MUST-NOT-RENDER",
    extra: { credential: "UNAPPROVED-FIELD-MUST-NOT-RENDER" },
  };
}
function page(id = "activity-first") {
  return {
    events: [event(id)],
    next_cursor: "",
    partial: false,
    generated_at: activityGeneratedAt,
    source_errors: {},
    stale_datasets: [],
    complete: true, // Deliberately uncontracted: must never become a UI claim.
  };
}
export function activityAPIResponse(url, scenario) {
  if (url.pathname === "/v1/me/capabilities")
    return { data: activityCapabilityFixture() };
  assert.equal(
    url.pathname,
    "/v1/me/activity",
    "no source fan-out or extra API",
  );
  assert.equal(url.searchParams.get("limit"), "50");
  assert(
    [...url.searchParams.keys()].every((name) =>
      ["cursor", "limit"].includes(name),
    ),
    "activity must not send a tenant, account, source path or sync request",
  );
  const cursor = url.searchParams.get("cursor");
  if (cursor) assert.equal(cursor, activityCursor);
  if (
    scenario === "activity-first-failure" ||
    (scenario === "activity-page-failure" && cursor)
  )
    return {
      status: 503,
      error: { code: "activity.unavailable", message: "受控本地活动读取故障" },
    };
  if (scenario === "activity-empty")
    return {
      data: {
        ...page(),
        events: null,
        source_errors: null,
        stale_datasets: null,
      },
    };
  if (scenario === "activity-unknown")
    return { data: { events: [event("activity-unknown")], next_cursor: "" } };
  if (scenario === "activity-malformed")
    return {
      data: {
        events: "bad-root-events",
        snapshots: [
          {
            dataset: "aero-im.activity_summary",
            data: { events: [event("HIDDEN-FALLBACK")] },
          },
        ],
      },
    };
  if (scenario === "activity-refreshed")
    return { data: page("activity-refreshed") };
  if (cursor) return { data: page("activity-next") };
  if (scenario === "activity-partial" || scenario === "activity-paged")
    return {
      data: {
        ...page(),
        partial: true,
        source_errors: { "aero-im": "source.unavailable" },
        stale_datasets: ["aero-im.activity_summary"],
        next_cursor: scenario === "activity-paged" ? activityCursor : "",
      },
    };
  return { data: page() };
}
