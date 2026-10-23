import { afterEach, describe, expect, it, vi } from "vitest";
import type { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import AuditEventDetails from "./AuditEventDetails.vue";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { defineComponent, h } = await import("vue");
  return {
    ...(await import("./commandTestFixtures")).irisCommandTestStubs(),
    IrisAlert: defineComponent({
      props: { title: String, tone: String },
      setup:
        (props, { slots }) =>
        () =>
          h("div", { class: "test-alert", "data-tone": props.tone }, [
            props.title ?? "",
            slots.default?.(),
          ]),
    }),
  };
});

afterEach(() => {
  unmountCommandTests();
  vi.restoreAllMocks();
});

const baseEvent: JsonRecord = {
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
  signature_version: 1,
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

function auditClient(verify: () => Promise<JsonRecord>) {
  const verifyAuditChain = vi.fn(verify);
  return {
    client: { verifyAuditChain } as unknown as AeroIdClient,
    verifyAuditChain,
  };
}

function mountAuditEvent(
  event: JsonRecord = baseEvent,
  verify: () => Promise<JsonRecord> = async () => ({ verified: true }),
) {
  const { client, verifyAuditChain } = auditClient(verify);
  const mounted = mountCommandTest(AuditEventDetails, { client, event });
  return { ...mounted, verifyAuditChain };
}

describe("AuditEventDetails readable business facts", () => {
  it("shows actor, resource, action, account, tenant, both times and metadata without payload JSON", () => {
    const { root } = mountAuditEvent();
    const text = root.textContent ?? "";

    expect(text).toContain("操作者 (Actor UID)");
    expect(text).toContain("actor-uid");
    expect(text).toContain("资源类型");
    expect(text).toContain("operation");
    expect(text).toContain("资源 ID");
    expect(text).toContain("原 Action");
    expect(text).toContain("operation.step.finished");
    expect(text).toContain("账户 ID (Account ID)");
    expect(text).toContain("account-id");
    expect(text).toContain("租户 ID (Tenant ID)");
    expect(text).toContain("tenant-id");
    expect(text).toContain("事实时间 (occurred_at)");
    expect(text).toContain("2026-10-15 20:00:00 UTC");
    expect(text).toContain("记录时间 (created_at)");
    expect(text).toContain("2026-10-15 20:00:05 UTC");
    expect(text).toContain("source-op-1");
    expect(text).toContain("正向尝试：2");
    expect(text).toContain("payload-hash");
    expect(text).toContain("previous-hash");
    expect(text).toContain("record-hash");
    expect(text).toContain("signature");
    expect(text).toContain("不证明来源当前效果");
    expect(text).toContain("完整历史");
    expect(root.querySelector(".json-preview")).toBeNull();
    expect(text).not.toContain("SYNTHETIC_MARKER");
    expect(text).not.toContain("unknown_nested");
  });

  it("renders each correlation identifier from its own field and does not backfill missing values", () => {
    const { root } = mountAuditEvent({
      ...baseEvent,
      correlation_id: { marker: "SYNTHETIC_MARKER" },
      causation_id: undefined,
      trace_id: 42,
    });
    const text = root.textContent ?? "";

    expect(text).toContain("Event ID");
    expect(text).toContain("event-id");
    expect(text).toContain("Operation ID");
    expect(text).toContain("operation-id");
    expect(text).toContain("Correlation ID");
    expect(text).toContain("Causation ID");
    expect(text).toContain("Request ID");
    expect(text).toContain("request-id");
    expect(text).toContain("Trace ID");
    expect(text).toContain("未提供");
    expect(text).toContain("字段无效（未展示）");
    expect(text).not.toContain("SYNTHETIC_MARKER");
    expect(text).not.toContain("[object Object]");
  });

  it("shows the published original request scope without claiming current authorization", () => {
    const { root } = mountAuditEvent({
      ...baseEvent,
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
    const text = root.textContent ?? "";
    expect(text).toContain("原操作已创建");
    expect(text).toContain("summary");
    expect(text).toContain("Vault 用量");
    expect(text).toContain("不等于来源效果");
  });

  it("verifies only on explicit action with the original source and partition", async () => {
    const { root, verifyAuditChain } = mountAuditEvent();
    await flushCommandUI();
    expect(verifyAuditChain).not.toHaveBeenCalled();
    expect(root.textContent).not.toContain("审计链验证通过");

    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verifyAuditChain).toHaveBeenCalledTimes(1);
    expect(verifyAuditChain).toHaveBeenCalledWith(
      "aero-id",
      "tenant-id:account-id",
    );
    expect(root.textContent).toContain("审计链验证通过");
    expect(root.textContent).toContain("aero-id / tenant-id:account-id");
  });

  it.each([
    ["not verified", async () => ({ verified: false })],
    ["string true", async () => ({ verified: "true" })],
    [
      "rejected",
      async () => {
        throw new Error("controller verification unavailable");
      },
    ],
  ])("does not show success when verification is %s", async (_name, verify) => {
    const { root } = mountAuditEvent(baseEvent, verify);
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(root.textContent).toContain("审计链验证失败");
    expect(root.textContent).not.toContain("审计链验证通过");
  });

  it("keeps forward and compensation counters apart and does not borrow a source operation ID", () => {
    const compensation = mountAuditEvent({
      ...baseEvent,
      action: "operation.compensation.finished",
      payload: {
        step_key: "summary",
        status: "succeeded",
        compensation_attempt: 3,
      },
    });
    const compensationText = compensation.root.textContent ?? "";
    expect(compensationText).toContain("补偿结果已记录");
    expect(compensationText).toContain("补偿尝试：3");
    expect(compensationText).not.toContain("正向尝试");
    expect(compensationText).not.toContain("来源操作 ID");

    const unknown = mountAuditEvent({
      ...baseEvent,
      action: "operation.step.finished",
      payload: { step_key: "summary", status: "unknown", attempt: 1 },
    });
    const unknownText = unknown.root.textContent ?? "";
    expect(unknownText).toContain("步骤结果未知");
    expect(unknownText).not.toContain("步骤成功");
    expect(unknownText).not.toContain("步骤失败");
    expect(unknownText).not.toContain("审计链验证通过");
  });

  it("shows an unmapped hint and suppresses unknown actions, bad types and nested payloads", () => {
    const error = vi
      .spyOn(console, "error")
      .mockImplementation(() => undefined);
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    const { root } = mountAuditEvent({
      ...baseEvent,
      action: "custom.unmapped",
      source: "external-source",
      actor_uid: { marker: "SYNTHETIC_MARKER" },
      resource_type: 7,
      resource_id: { marker: "SYNTHETIC_MARKER" },
      payload: {
        nested: { marker: "SYNTHETIC_MARKER" },
        status: "succeeded",
      },
    });
    const text = root.textContent ?? "";
    const diagnostics = [...error.mock.calls, ...warn.mock.calls]
      .map((args) => args.map(String).join(" "))
      .join("\n");
    expect(text).toContain("custom.unmapped");
    expect(text).toContain("未映射");
    expect(text).toContain("字段无效（未展示）");
    expect(text).not.toContain("SYNTHETIC_MARKER");
    expect(text).not.toContain("[object Object]");
    expect(text).not.toContain("succeeded");
    expect(diagnostics).not.toContain("SYNTHETIC_MARKER");
    expect(root.querySelector(".json-preview")).toBeNull();
    expect(root.querySelector('[title="审计链验证失败"]')).toBeNull();
  });
});
