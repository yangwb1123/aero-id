import assert from "node:assert/strict";
import {
  capabilityFixture,
  datasets as inheritedDatasets,
  resourceFixture,
} from "./resources-data.mjs";

// Synthetic consumer of the independently compiled pinned public builder/types:
// aero-im f6857f2c96931b13293aa206456b039db47ab0d3, account_summary.rs
// sha256 7e153595aecccd3240bf9b9963fba899f525d8dff1e6f1188b34bdbb41e855af.
// No source calls, JWTs, body/ACL copy or source authority in this fixture.
export const imNotificationDataset = "aero-im.notifications";
export const imNotificationID = "01ARZ3NDEKTSV4RRFFQ69G5FAV";
export const imNotificationSentinel = "UNAPPROVED-NOTIFICATION-MUST-NOT-RENDER";
export const imNotificationCases = [
  "healthy",
  "absent",
  "empty",
  "not-found",
  "bad-not-found",
  "missing",
  "disabled",
  "denied",
  "qualification-unknown",
  "source-denied",
  "fault",
  "malformed",
  "duplicate",
  "wrong-source",
  "duplicate-snapshot",
  "unsupported",
  "bad-time",
  "missing-fields",
  "unavailable",
  "unknown",
  "partial",
  "read-failure",
  "late",
];
const datasets = [
  ...inheritedDatasets,
  { name: "aero-vault.tenants", source: "aero-vault", pii: false },
  { name: imNotificationDataset, source: "aero-im", pii: false },
];
const heldReads = [];
let heldObserver;
export function nextIMNotificationHeldRead() {
  assert.equal(heldObserver, undefined);
  return new Promise((resolve) => {
    heldObserver = resolve;
  });
}
export function releaseIMNotificationReads() {
  assert.equal(heldReads.length, 1, "one held original notification GET");
  heldReads.splice(0).forEach((release) => release());
}
function item(index = 0) {
  return {
    notification_id:
      index === 0
        ? imNotificationID
        : `01ARZ3NDEKTSV4RRFFQ69G5F${String(index).padStart(2, "0")}`,
    room_id: "01ARZ3NDEKTSV4RRFFQ69G5FAW",
    message_id: "01ARZ3NDEKTSV4RRFFQ69G5FAX",
    kind: "mention",
    actor_id: null,
    created_at: [2026, 303, 12, 34, 56, 123456789, 5, 30, 0],
    read_at: null,
    aggregate_count: null,
    importance_score: 0.75,
    participant_id: imNotificationSentinel,
    blocks: imNotificationSentinel,
    body: imNotificationSentinel,
    acl: imNotificationSentinel,
  };
}
function capabilities(name) {
  const report = capabilityFixture("healthy");
  report.capabilities = [
    {
      name: "account.self.read",
      registered: true,
      enabled: true,
      authorization: "allowed",
      authorization_scope: "self",
      available: true,
    },
  ];
  report.datasets = datasets.map((dataset) => ({
    ...dataset,
    registered: true,
    enabled:
      dataset.name !== imNotificationDataset ||
      !["disabled", "qualification-unknown"].includes(name),
    authorization:
      dataset.name !== imNotificationDataset
        ? "allowed"
        : name === "denied"
          ? "denied"
          : name === "qualification-unknown"
            ? "unknown"
            : "allowed",
    resource_authorization: "unknown",
    status: "unknown",
    fresh: false,
    version: 0,
  }));
  return report;
}
export function imNotificationProjection(name) {
  assert(
    imNotificationCases.includes(name),
    "registered notification fixture case",
  );
  const view = resourceFixture("healthy");
  const snapshot = {
    dataset: imNotificationDataset,
    source: "aero-im",
    source_region: "local",
    version: 7,
    status: "fresh",
    generated_at: "2026-10-30T07:05:00Z",
    last_synced_at: "2026-10-30T07:06:00Z",
    expires_at: "2099-01-01T00:00:00Z",
    data: {
      items: [item()],
      unread_count: 99,
      truncated: false,
      source_account_status: "active",
    },
  };
  if (name === "empty") snapshot.data.items = [];
  if (name === "not-found" || name === "bad-not-found") {
    snapshot.data = {
      items: [],
      unread_count: name === "not-found" ? 0 : 1,
      truncated: false,
      source_account_status: "not_found",
    };
  }
  if (name === "malformed")
    snapshot.data.items = [{ id: imNotificationID, data: item() }];
  if (name === "duplicate") snapshot.data.items.push(item());
  if (name === "wrong-source") snapshot.source = "aero-vault";
  if (name === "unsupported")
    snapshot.data.items[0].kind = imNotificationSentinel;
  if (name === "bad-time") {
    snapshot.data.items[0].created_at = "2026-10-30T12:34:56.123456789+05:30";
    snapshot.data.items[0].read_at = [2026, 303, 12, 34, 56, 1, 5, -30, 0];
  }
  if (name === "missing-fields") {
    delete snapshot.data.items[0].read_at;
    delete snapshot.data.items[0].created_at;
    delete snapshot.data.items[0].aggregate_count;
    delete snapshot.data.unread_count;
  }
  if (name === "unavailable" || name === "unknown") snapshot.status = name;
  if (name === "partial") {
    snapshot.status = "stale";
    snapshot.data.truncated = true;
    // Deliberate local projection overflow, not a claimed builder output (source
    // emits at most 50). Exercise the separate unvalidated/unshown suffix budget.
    snapshot.data.items = [
      ...Array.from({ length: 50 }, (_, index) => item(index)),
      { notification_id: imNotificationSentinel },
    ];
    view.partial = true;
    view.stale_datasets = [imNotificationDataset];
  }
  if (["missing", "source-denied", "fault", "absent"].includes(name)) {
    view.partial = true;
    view.source_errors = {
      "aero-im":
        name === "missing"
          ? "source.no_projection"
          : name === "source-denied"
            ? "source.http_403"
            : "source.unavailable",
    };
  } else {
    view.snapshots.push(snapshot);
    if (name === "duplicate-snapshot") view.snapshots.push(snapshot);
  }
  return view;
}
export async function imNotificationAPIResponse(url, scenario, request) {
  assert(scenario.startsWith("im-notification-"));
  const name = scenario.slice("im-notification-".length);
  assert(
    imNotificationCases.includes(name),
    "registered notification fixture case",
  );
  assert.equal(request.method(), "GET", "notification fixture is GET-only");
  if (url.pathname === "/v1/me/capabilities") {
    assert.equal(url.search, "");
    return { data: capabilities(name) };
  }
  if (url.pathname === "/v1/account-datasets") {
    assert.equal(url.search, "");
    return { data: { datasets } };
  }
  if (url.pathname === "/v1/me") {
    assert.equal(url.search, "");
    return {
      data: {
        account: imNotificationProjection(name).account,
        sources: [],
        memberships: [],
      },
    };
  }
  assert(
    ["/v1/me/resources", "/v1/me/overview", "/v1/me/data"].includes(
      url.pathname,
    ),
    "original local projection GET only",
  );
  assert.equal(url.searchParams.get("consistency"), "eventual");
  assert(
    [...url.searchParams.keys()].every((key) =>
      ["dataset", "consistency"].includes(key),
    ),
  );
  const selected = url.searchParams.getAll("dataset");
  assert(
    selected.every((name) => datasets.some((dataset) => dataset.name === name)),
  );
  if (url.pathname !== "/v1/me/data") assert.equal(selected.length, 0);
  if (name === "read-failure")
    return {
      status: 503,
      error: { code: "source.unavailable", message: "受控通知摘要读取故障" },
    };
  if (name === "late" && url.pathname === "/v1/me/data") {
    await new Promise((resolve) => {
      heldReads.push(resolve);
      assert(
        heldObserver,
        "late-read scenario must install its observer first",
      );
      const notify = heldObserver;
      heldObserver = undefined;
      notify();
    });
  }
  // Extra projections intentionally retained: UI must enforce submitted scope.
  return { data: imNotificationProjection(name) };
}
