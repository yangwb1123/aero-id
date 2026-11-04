import assert from "node:assert/strict";
import {
  capabilityFixture,
  datasets as inheritedDatasets,
  resourceFixture,
} from "./resources-data.mjs";

// Synthetic examples of the pinned public items[{id,status}] seam, not its authority.
// aero-vault aa60f7601ab48293dfec7b9d826b28dcb1da3ef2; see source-account-summary.md.
export const vaultTenantDataset = "aero-vault.tenants";
export const vaultTenantCases = [
  "healthy",
  "unknown",
  "qualification-unknown",
  "denied",
  "source-denied",
  "malformed",
  "unsupported",
  "missing",
  "empty",
  "unavailable",
  "partial",
  "read-failure",
];
const datasets = [
  ...inheritedDatasets,
  { name: vaultTenantDataset, source: "aero-vault", pii: false },
];
function caseOf(scenario) {
  assert(scenario.startsWith("vault-tenant-"));
  const name = scenario.slice("vault-tenant-".length);
  assert(
    vaultTenantCases.includes(name),
    "unregistered Vault tenant fixture case",
  );
  return name;
}
function capabilities(name) {
  const report = capabilityFixture("healthy");
  report.datasets.push({
    ...datasets.at(-1),
    registered: true,
    enabled: name !== "qualification-unknown",
    authorization:
      name === "denied"
        ? "denied"
        : name === "qualification-unknown"
          ? "unknown"
          : "allowed",
    resource_authorization: "unknown",
    status: "unknown",
    fresh: false,
    version: 0,
  });
  return report;
}
export function vaultTenantProjection(name) {
  const view = resourceFixture("healthy");
  const snapshot = {
    dataset: vaultTenantDataset,
    source: "aero-vault",
    source_region: "local",
    version: 7,
    generated_at: "2026-10-16T09:00:00Z",
    last_synced_at: "2026-10-16T09:01:00Z",
    expires_at: "2099-01-01T00:00:00Z",
    status: "fresh",
    data: {
      items: [
        {
          id: "opaque-vault-tenant",
          status: name === "unknown" ? "unknown" : "active",
        },
      ],
    },
  };
  if (name === "malformed")
    snapshot.data.items = [
      { tenant_id: "UNAPPROVED-FIELD-MUST-NOT-RENDER", status: "active" },
    ];
  if (name === "unsupported")
    snapshot.data.items = [
      { id: "opaque-vault-tenant", status: "UNAPPROVED-FIELD-MUST-NOT-RENDER" },
    ];
  if (name === "empty") snapshot.data.items = [];
  if (name === "unavailable") snapshot.status = "unavailable";
  if (name === "partial") {
    snapshot.status = "stale";
    snapshot.data = {
      truncated: true,
      items: [
        ...Array.from({ length: 50 }, (_, index) => ({
          id: `visible-tenant-${index}`,
          status: index ? "active" : "unknown",
        })),
        {
          id: "UNAPPROVED-FIELD-MUST-NOT-RENDER",
          status: "unsupported-beyond-prefix",
        },
      ],
    };
    view.partial = true;
    view.stale_datasets = [vaultTenantDataset];
  }
  if (name === "missing" || name === "source-denied") {
    view.partial = true;
    view.source_errors = {
      "aero-vault":
        name === "missing" ? "source.no_projection" : "source.http_403",
    };
  } else view.snapshots.push(snapshot);
  return view;
}
export function vaultTenantAPIResponse(url, scenario, request) {
  const name = caseOf(scenario);
  assert.equal(request.method(), "GET", "Vault tenant fixture is GET-only");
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
        account: vaultTenantProjection(name).account,
        sources: [],
        memberships: [],
      },
    };
  }
  assert(
    ["/v1/me/resources", "/v1/me/overview", "/v1/me/data"].includes(
      url.pathname,
    ),
    "unexpected Vault tenant fixture GET",
  );
  assert.equal(url.searchParams.get("consistency"), "eventual");
  assert(
    [...url.searchParams.keys()].every((key) =>
      ["dataset", "consistency"].includes(key),
    ),
  );
  const selected = url.searchParams.getAll("dataset");
  assert(
    selected.every((item) => datasets.some((entry) => entry.name === item)),
  );
  if (url.pathname !== "/v1/me/data") assert.equal(selected.length, 0);
  if (name === "read-failure")
    return {
      status: 503,
      error: { code: "source.unavailable", message: "受控租户摘要读取故障" },
    };
  // Deliberately includes extra registered projections so the original submitted-scope
  // UI fence, not a fixture-side filter, must prevent unselected tenant disclosure.
  return { data: vaultTenantProjection(name) };
}
