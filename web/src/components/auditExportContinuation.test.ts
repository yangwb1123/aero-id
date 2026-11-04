import { describe, expect, it } from "vitest";
import {
  auditContinuationAvailable,
  auditContinuationChild,
  auditContinuationGuidance,
  auditContinuationParent,
} from "./auditExportContinuation";
import {
  commandTestReport,
  testAccountID,
  testOtherAccountID,
  testReceiptID,
  testScope,
} from "./commandTestFixtures";
import type { JsonRecord } from "../types";
const childID = "01800000-0000-7000-8000-0000000000ab";
const parent = (): JsonRecord => ({
  job_id: testReceiptID,
  job_type: "audit_export",
  account_id: testAccountID,
  tenant_id: "tenant-a",
  actor_uid: "opaque-original-actor",
  status: "completed",
  result: { truncated: true, continuation_job_id: testReceiptID },
});
const child = (): JsonRecord => ({
  ...parent(),
  job_id: childID,
  status: "pending",
  idempotency_key: `audit-export-continuation:${testReceiptID}`,
  request: { audit_export_continuation_job_id: testReceiptID },
});
describe("audit continuation eligibility is strict metadata guidance, not a grant", () => {
  it.each(["completed", "partially_completed"])(
    "accepts %s only with exact original scope",
    (status) => {
      expect(
        auditContinuationAvailable(
          { ...parent(), status },
          testReceiptID,
          commandTestReport(),
          testScope,
        ),
      ).toBe(true);
    },
  );
  it.each([
    undefined,
    null,
    {},
    [],
    { truncated: false },
    { truncated: "true", continuation_job_id: testReceiptID },
    { truncated: true },
    { truncated: true, continuation_job_id: testOtherAccountID },
    { truncated: true, continuation_job_id: [testReceiptID] },
    { truncated: true, continuation_job_id: ` ${testReceiptID}` },
    { truncated: true, continuation_job_id: testReceiptID, job_id: childID },
    { truncated: true, continuation_job_id: testReceiptID, type: "export" },
  ])(
    "does not infer truncation or a parent from missing/bad result %#",
    (result) => {
      expect(
        auditContinuationParent({ ...parent(), result }, testReceiptID),
      ).toBe(false);
    },
  );
  it.each([
    "unknown",
    "running",
    "pending",
    "failed",
    ["completed"],
    undefined,
    " completed",
  ])("rejects parent state %#", (status) => {
    expect(
      auditContinuationAvailable(
        { ...parent(), status },
        testReceiptID,
        commandTestReport(),
        testScope,
      ),
    ).toBe(false);
  });
  it.each([
    { job_type: "export" },
    { job_type: "sync" },
    { job_type: undefined, type: "audit_export" },
    { job_id: undefined, id: testReceiptID },
    { account_id: testOtherAccountID },
    { tenant_id: "tenant-b" },
    { actor_uid: "" },
  ])("rejects parent type/scope/aliases %#", (patch) => {
    expect(
      auditContinuationAvailable(
        { ...parent(), ...patch },
        testReceiptID,
        commandTestReport(),
        testScope,
      ),
    ).toBe(false);
  });
  it.each(["audit.export", "audit.read"])(
    "requires current %s independently",
    (permission) => {
      for (const access of ["denied", "unknown"] as const) {
        const report = commandTestReport();
        Object.assign(
          report.capabilities.find((item) => item.name === permission)!,
          { authorization: access, available: false },
        );
        expect(
          auditContinuationAvailable(
            parent(),
            testReceiptID,
            report,
            testScope,
          ),
        ).toBe(false);
      }
    },
  );
  it("fails closed without verified context, matching report or local home; expiry/consumption do not exhaust continuation", () => {
    const report = commandTestReport();
    expect(
      auditContinuationAvailable(parent(), testReceiptID, undefined, testScope),
    ).toBe(false);
    expect(
      auditContinuationAvailable(parent(), testReceiptID, report, undefined),
    ).toBe(false);
    for (const patch of [
      { issuer: "other" },
      { client_id: "other" },
      { tenant_id: "other" },
      { account_id: testOtherAccountID },
      { home_region: "remote" },
    ])
      expect(
        auditContinuationAvailable(
          parent(),
          testReceiptID,
          { ...report, ...patch },
          testScope,
        ),
      ).toBe(false);
    const consumed = {
      ...parent(),
      result: {
        truncated: true,
        continuation_job_id: testReceiptID,
        expires_at: "2020-01-01T00:00:00.123456789Z",
        artifact_deleted_at: "2020-01-02T00:00:00Z",
      },
    };
    expect(
      auditContinuationAvailable(consumed, testReceiptID, report, testScope),
    ).toBe(true);
  });
});
describe("fixed current eligibility guidance", () => {
  it("distinguishes current denial, unknown capability, unread parent and mismatched home without raw diagnostics", () => {
    const report = commandTestReport();
    const reason = () =>
      auditContinuationGuidance(
        parent(),
        testReceiptID,
        report,
        testScope,
        true,
      );
    expect(reason()).toContain("精确确认");
    Object.assign(
      report.capabilities.find((feature) => feature.name === "audit.read")!,
      { available: false, authorization: "denied" },
    );
    expect(reason()).toContain("明确拒绝");
    report.capabilities.find(
      (feature) => feature.name === "audit.read",
    )!.authorization = "unknown";
    expect(reason()).toContain("提示未知");
    expect(
      auditContinuationGuidance(
        parent(),
        testReceiptID,
        report,
        testScope,
        false,
      ),
    ).toContain("读取尚未成功");
    const remote = { ...commandTestReport(), home_region: "remote" };
    expect(
      auditContinuationGuidance(
        parent(),
        testReceiptID,
        remote,
        testScope,
        true,
      ),
    ).toContain("主区域条件未确认");
  });
});
describe("child's exact root and public request binding", () => {
  it("requires all original family/account/tenant/key/parent fields", () => {
    expect(
      auditContinuationChild(child(), testReceiptID, testScope, childID),
    ).toBe(true);
    for (const patch of [
      { job_id: undefined, id: childID },
      { job_id: testReceiptID },
      { job_id: childID.toUpperCase() },
      { job_type: "export" },
      { account_id: testOtherAccountID },
      { tenant_id: "other" },
      { actor_uid: "" },
      { status: "requested" },
      { idempotency_key: "other-key" },
      { request: { continuation_job_id: testReceiptID } },
      { request: { audit_export_continuation_job_id: testOtherAccountID } },
    ])
      expect(
        auditContinuationChild(
          { ...child(), ...patch },
          testReceiptID,
          testScope,
          childID,
        ),
      ).toBe(false);
  });
});
