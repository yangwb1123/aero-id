import assert from "node:assert/strict";

// Synthetic metadata only. Names mirror the published account dataset registry;
// labels rendered by the product come from jobSummaryFields, not this fixture.
export const datasetSelectionAccountID =
  "01800000-0000-7000-8000-000000000002";
export const datasetSelectionTenantID = "tenant-demo";
export const datasetSelectionClientID = "browser-fixture";
export const datasetSelectionIssuer = "https://fixture.invalid";
export const datasetSelectionDatasets = [
  { name: "snaplink.identity", source: "snaplink", pii: true },
  { name: "snaplink.tenants", source: "snaplink", pii: false },
  { name: "snaplink.permissions", source: "snaplink", pii: false },
  { name: "snaplink.security", source: "snaplink", pii: true },
  { name: "aero-im.profile", source: "aero-im", pii: false },
  { name: "aero-im.workspaces", source: "aero-im", pii: false },
  { name: "aero-im.activity_summary", source: "aero-im", pii: false },
  { name: "aero-im.notifications", source: "aero-im", pii: false },
  { name: "aero-vault.tenants", source: "aero-vault", pii: false },
  { name: "aero-vault.buckets", source: "aero-vault", pii: false },
  { name: "aero-vault.usage", source: "aero-vault", pii: false },
];

function capabilityReport() {
  const features = [
    "account.self.read",
    "account.self.sync",
    "account.self.export",
    "source.sync",
    "account.export",
  ];
  return {
    schema_version: 1,
    account_id: datasetSelectionAccountID,
    tenant_id: datasetSelectionTenantID,
    client_id: datasetSelectionClientID,
    issuer: datasetSelectionIssuer,
    home_region: "local",
    local_region: "local",
    generated_at: new Date().toISOString(),
    authorization_version: "unsupported",
    partial: false,
    capabilities: features.map((name) => ({
      name,
      registered: true,
      enabled: true,
      authorization: "allowed",
      authorization_scope: name.startsWith("account.self.") ? "self" : "global",
      available: true,
    })),
    datasets: datasetSelectionDatasets.map((dataset) => ({
      ...dataset,
      registered: true,
      enabled: true,
      authorization: "allowed",
      resource_authorization: "unknown",
      status: "fresh",
      fresh: true,
      version: 1,
    })),
  };
}

// The selection fixture never calls a source, connector or command endpoint.
export function datasetSelectionAPI(url, scenario, request) {
  assert(
    scenario.startsWith("dataset-selection-"),
    "dataset selection API only serves its explicit scenarios",
  );
  assert(!request || request.method() === "GET", "selection fixture is GET-only");
  if (url.pathname === "/v1/account-datasets")
    return { data: { datasets: datasetSelectionDatasets } };
  if (url.pathname === "/v1/me/capabilities")
    return { data: capabilityReport() };
  if (url.pathname === "/v1/sync/jobs") {
    assert.equal(url.searchParams.get("limit"), "50");
    return { data: { jobs: [], next_cursor: "" } };
  }
  throw new Error("unexpected dataset selection fixture API target");
}
