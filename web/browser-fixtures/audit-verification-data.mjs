import assert from "node:assert/strict";
import { jobAPIResponse } from "./job-results-data.mjs";

const source = "aero-id";
const tenant = "tenant-demo";
const partition = "account:fixture/原分区+%";
export const canonicalAuditPartition = `${tenant}:${partition}`;
export const auditVerificationCursor = `${Buffer.from("fixture-fixed-audit-head").toString("base64url")}.${Buffer.alloc(32, 3).toString("base64url")}`;

function endpoint(sequence, hexDigit, signatureVersion = 1) {
  return {
    id: `01800000-0000-7000-8000-00000000000${hexDigit}`,
    chain_sequence: sequence,
    record_hash: hexDigit.repeat(64),
    signature_version: signatureVersion,
  };
}

const emptyEndpoint = {
  id: "",
  chain_sequence: "0",
  record_hash: "",
  signature_version: 0,
};

function verificationError(status, code) {
  return { status, error: { code, message: "Synthetic upstream details" } };
}

function verificationPage(scenario, following) {
  const empty = scenario === "audit-verify-empty";
  const status = empty ? "empty" : following ? "verified" : "in_progress";
  const headSequence =
    scenario === "audit-verify-large-head" ? "9007199254740993" : "51";
  const head = empty
    ? emptyEndpoint
    : endpoint(
        headSequence,
        following && scenario === "audit-verify-changed-head" ? "c" : "b",
      );
  return {
    source,
    partition: canonicalAuditPartition,
    status,
    head,
    last: empty || following ? head : endpoint("50", "a"),
    page_start_sequence: empty ? "0" : following ? "51" : "1",
    page_count: empty ? "0" : following ? "1" : "50",
    verified_count: empty ? "0" : following ? "51" : "50",
    limit: 50,
    next_cursor: status === "in_progress" ? auditVerificationCursor : "",
    complete: status !== "in_progress",
    verified: status === "verified",
    empty,
  };
}

export function auditVerificationAPI(url, scenario) {
  if (url.pathname === "/v1/me/capabilities")
    return jobAPIResponse(url, "job-export");
  if (url.pathname === "/v1/audit/events")
    return {
      data: {
        events: [
          {
            id: "01800000-0000-7000-8000-000000000011",
            source,
            tenant_id:
              scenario === "audit-verify-other-tenant"
                ? "another-tenant"
                : tenant,
            partition_key: canonicalAuditPartition,
            action: "audit.chain.verification_fixture",
            resource_type: "audit_chain",
            occurred_at: "2026-10-22T01:00:00Z",
          },
        ],
        next_cursor: "",
      },
    };

  assert.equal(url.pathname, "/v1/audit/verify-page");
  const following = url.searchParams.has("cursor");
  if (following) {
    assert.deepEqual(
      [...url.searchParams],
      [["cursor", auditVerificationCursor]],
    );
  } else {
    const params = Object.fromEntries(url.searchParams);
    assert.equal(url.searchParams.size, Object.keys(params).length);
    assert.equal(params.source, source);
    assert.equal(params.partition, partition);
    if (params.limit !== undefined) assert.equal(params.limit, "50");
    assert.deepEqual(
      Object.keys(params).sort(),
      params.limit ? ["limit", "partition", "source"] : ["partition", "source"],
    );
  }

  if (scenario === "audit-verify-chain-invalid")
    return verificationError(409, "audit.chain_invalid");
  if (scenario === "audit-verify-denied")
    return verificationError(403, "auth.forbidden");
  if (scenario === "audit-verify-cursor-invalid" && following)
    return verificationError(400, "audit.verification_cursor_invalid");
  if (scenario === "audit-verify-unavailable" && following)
    return verificationError(503, "audit.verification_unavailable");
  return { data: verificationPage(scenario, following) };
}
