import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../types";
import { auditEventView, type AuditDisplayField } from "./auditFactSummary";
import { operationAuditItem } from "./operationAuditSummary";

const base: JsonRecord = {
  id: "fact-id",
  event_id: "event-id",
  operation_id: "operation-id",
  correlation_id: "correlation-id",
  causation_id: "causation-id",
  request_id: "request-id",
  trace_id: "trace-id",
  actor_uid: "actor-uid",
  account_id: "account-id",
  tenant_id: "tenant-id",
  source: "aero-id",
  source_region: "local",
  partition_key: "tenant-id:account-id",
  chain_sequence: 7,
  action: "operation.step.finished",
  resource_type: "operation",
  resource_id: "operation-id",
  occurred_at: "2026-10-15T20:00:00Z",
  created_at: "2026-10-15T20:00:05Z",
  hash_version: 1,
  payload_hash: "payload-hash",
  previous_hash: "previous-hash",
  record_hash: "record-hash",
  signature_version: 2,
  signature: "signature",
  payload: {
    step_key: "summary",
    source: "aero-vault",
    action: "summary",
    status: "succeeded",
    attempt: 2,
    source_operation_id: "source-op-1",
    datasets: ["aero-vault.usage"],
    unknown_nested: { marker: "SYNTHETIC_MARKER" },
  },
};

function valueOf(fields: AuditDisplayField[], key: string): string | undefined {
  return fields.find((field) => field.key === key)?.value;
}

describe("auditEventView bounded fact projection", () => {
  it("maps published operation request, forward result and compensation facts separately", () => {
    const requested = auditEventView({
      ...base,
      action: "operation.requested",
      payload: {
        type: "sync",
        steps: [
          {
            step_key: "summary",
            source: "aero-vault",
            action: "summary",
            datasets: ["aero-vault.usage"],
          },
        ],
      },
    });
    expect(requested.business.mapped).toBe(true);
    expect(requested.business.description).toContain("原操作已创建");
    expect(requested.business.description).toContain("summary");
    expect(requested.business.description).toContain("Vault 用量");

    const forward = auditEventView(base);
    expect(forward.business.description).toContain("步骤结果已记录");
    expect(forward.business.description).toContain("步骤成功");
    expect(forward.business.description).toContain("正向尝试：2");
    expect(forward.business.description).toContain("来源操作 ID：source-op-1");
    expect(forward.business.description).not.toContain("补偿尝试");

    const compensation = auditEventView({
      ...base,
      action: "operation.compensation.finished",
      payload: {
        step_key: "summary",
        status: "succeeded",
        compensation_attempt: 3,
      },
    });
    expect(compensation.business.description).toContain("补偿结果已记录");
    expect(compensation.business.description).toContain("补偿尝试：3");
    expect(compensation.business.description).not.toContain("正向尝试");
    expect(compensation.business.description).not.toContain("来源操作 ID");

    const missingSource = auditEventView({
      ...base,
      payload: { step_key: "summary", status: "succeeded", attempt: 1 },
    });
    expect(missingSource.business.description).not.toContain("来源操作 ID");
    expect(missingSource.business.description).not.toContain(
      "来源操作 ID：operation-id",
    );
  });

  it("does not turn unknown results into success or failure", () => {
    const unknown = auditEventView({
      ...base,
      payload: { step_key: "summary", status: "unknown", attempt: 1 },
    });
    expect(unknown.business.description).toContain("步骤结果未知");
    expect(unknown.business.description).not.toContain("步骤成功");
    expect(unknown.business.description).not.toContain("步骤失败");
    expect(unknown.business.description).not.toContain("完整历史");
  });

  it("keeps the existing operationAuditSummary mapping for compensation expiry", () => {
    const event: JsonRecord = {
      ...base,
      action: "operation.compensation.expired",
      payload: { step_id: "step-1", status: "unknown", attempt: 3 },
    };
    expect(auditEventView(event).business.description).toBe(
      operationAuditItem(event, 0).description,
    );
  });

  it("shows every correlation identifier from its own field without backfilling", () => {
    const view = auditEventView(base);
    const expected: Record<string, string> = {
      id: "fact-id",
      event_id: "event-id",
      operation_id: "operation-id",
      correlation_id: "correlation-id",
      causation_id: "causation-id",
      request_id: "request-id",
      trace_id: "trace-id",
      account_id: "account-id",
      tenant_id: "tenant-id",
    };
    for (const [key, value] of Object.entries(expected))
      expect(valueOf(view.identifiers, key)).toBe(value);
    expect(valueOf(view.facts, "account_id")).toBe("account-id");
    expect(valueOf(view.facts, "tenant_id")).toBe("tenant-id");

    const malformed = auditEventView({
      ...base,
      event_id: 42,
      correlation_id: { marker: "SYNTHETIC_MARKER" },
      causation_id: null,
      request_id: undefined,
      trace_id: "",
    });
    expect(valueOf(malformed.identifiers, "event_id")).toBe(
      "字段无效（未展示）",
    );
    expect(valueOf(malformed.identifiers, "correlation_id")).toBe(
      "字段无效（未展示）",
    );
    expect(valueOf(malformed.identifiers, "causation_id")).toBe("未提供");
    expect(valueOf(malformed.identifiers, "request_id")).toBe("未提供");
    expect(valueOf(malformed.identifiers, "trace_id")).toBe("未提供");
    expect(valueOf(malformed.identifiers, "operation_id")).toBe("operation-id");
    expect(JSON.stringify(malformed)).not.toContain("SYNTHETIC_MARKER");
  });

  it("formats fact and record times without coercion or zero filling", () => {
    const view = auditEventView({
      ...base,
      occurred_at: "2026-10-15T20:00:00.123Z",
      created_at: "2026-10-15T20:05:00Z",
    });
    expect(valueOf(view.facts, "occurred_at")).toBe("2026-10-15 20:00:00 UTC");
    expect(valueOf(view.facts, "created_at")).toBe("2026-10-15 20:05:00 UTC");

    const malformed = auditEventView({
      ...base,
      occurred_at: 123,
      created_at: { marker: "SYNTHETIC_MARKER" },
      chain_sequence: undefined,
      hash_version: undefined,
      signature_version: undefined,
    });
    expect(valueOf(malformed.facts, "occurred_at")).toBe("字段无效（未展示）");
    expect(valueOf(malformed.facts, "created_at")).toBe("字段无效（未展示）");
    expect(valueOf(malformed.facts, "chain_sequence")).toBe("未提供");
    expect(valueOf(malformed.tamper, "hash_version")).toBe("未提供");
    expect(valueOf(malformed.tamper, "signature_version")).toBe("未提供");
    expect(JSON.stringify(malformed)).not.toContain("SYNTHETIC_MARKER");
  });

  it("does not stringify bad types, backfill counts or expose unknown nested payload fields", () => {
    const event: JsonRecord = {
      ...base,
      actor_uid: { marker: "SYNTHETIC_MARKER" },
      resource_type: 7,
      resource_id: ["SYNTHETIC_MARKER"],
      payload: {
        step_key: { marker: "SYNTHETIC_MARKER" },
        status: { marker: "SYNTHETIC_MARKER" },
        attempt: "not-a-number",
        compensation_attempt: { marker: "SYNTHETIC_MARKER" },
        source_operation_id: { marker: "SYNTHETIC_MARKER" },
        datasets: ["aero-vault.usage", { marker: "SYNTHETIC_MARKER" }],
        unknown_nested: { marker: "SYNTHETIC_MARKER" },
      },
    };
    const view = auditEventView(event);
    expect(valueOf(view.facts, "actor_uid")).toBe("字段无效（未展示）");
    expect(valueOf(view.facts, "resource_type")).toBe("字段无效（未展示）");
    expect(valueOf(view.facts, "resource_id")).toBe("字段无效（未展示）");
    expect(view.business.description).not.toContain("SYNTHETIC_MARKER");
    expect(view.business.description).not.toContain("[object Object]");
    expect(view.business.description).not.toContain("not-a-number");
    expect(view.business.description).toContain("正向尝试：字段无效（未展示）");
    expect(view.business.description).toContain("补偿尝试：字段无效（未展示）");
    expect(JSON.stringify(view)).not.toContain("SYNTHETIC_MARKER");
  });

  it("shows the original action code and an unmapped hint for unknown actions", () => {
    const event: JsonRecord = {
      ...base,
      action: "custom.unmapped",
      payload: {
        nested: { marker: "SYNTHETIC_MARKER" },
        status: "succeeded",
      },
    };
    const view = auditEventView(event);
    expect(view.business.mapped).toBe(false);
    expect(view.business.action).toBe("custom.unmapped");
    expect(view.business.description).toBe("");
    expect(view.business.note).toContain("未映射");
    expect(view.payloadNotice).toContain("不展开");
    expect(JSON.stringify(view)).not.toContain("SYNTHETIC_MARKER");
    expect(JSON.stringify(view)).not.toContain("succeeded");

    const foreignSource = auditEventView({
      ...base,
      source: "external-source",
      action: "operation.finished",
      payload: { status: "succeeded" },
    });
    expect(foreignSource.business.mapped).toBe(false);
    expect(JSON.stringify(foreignSource)).not.toContain("succeeded");
  });

  it("keeps tamper metadata as exact display fields", () => {
    const view = auditEventView(base);
    expect(valueOf(view.facts, "actor_uid")).toBe("actor-uid");
    expect(valueOf(view.facts, "resource_type")).toBe("operation");
    expect(valueOf(view.facts, "action")).toBe("operation.step.finished");
    expect(valueOf(view.tamper, "hash_version")).toBe("1");
    expect(valueOf(view.tamper, "payload_hash")).toBe("payload-hash");
    expect(valueOf(view.tamper, "previous_hash")).toBe("previous-hash");
    expect(valueOf(view.tamper, "record_hash")).toBe("record-hash");
    expect(valueOf(view.tamper, "signature_version")).toBe("2");
    expect(valueOf(view.tamper, "signature")).toBe("signature");
  });
});
