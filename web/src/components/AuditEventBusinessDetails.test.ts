import { afterEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import { AeroIdClient } from "../api/aeroId";
import type { AuditVerificationPage } from "../api/auditVerification";
import type { CapabilityReport, JsonRecord } from "../types";
import AuditEventDetails from "./AuditEventDetails.vue";
import {
  commandButton,
  commandTestReport,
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

const head = {
  id: "01900000-0000-7000-8000-000000000003",
  chain_sequence: "3",
  record_hash: "a".repeat(64),
  signature_version: 1,
} as const;
const verifiedPage: AuditVerificationPage = {
  source: "aero-id",
  partition: "tenant-id:account-id",
  head,
  last: head,
  page_start_sequence: "1",
  page_count: "3",
  verified_count: "3",
  limit: 50,
  next_cursor: "",
  complete: true,
  verified: true,
  empty: false,
  status: "verified",
};
const longHead = { ...head, chain_sequence: "51" };
const firstPage: AuditVerificationPage = {
  ...verifiedPage,
  head: longHead,
  last: {
    ...head,
    id: "01900000-0000-7000-8000-000000000002",
    chain_sequence: "50",
    record_hash: "b".repeat(64),
  },
  page_count: "50",
  verified_count: "50",
  next_cursor: "opaque-cursor",
  complete: false,
  verified: false,
  status: "in_progress",
};
const lastPage: AuditVerificationPage = {
  ...verifiedPage,
  head: longHead,
  last: longHead,
  page_start_sequence: "51",
  page_count: "1",
  verified_count: "51",
};
const asPage = (data: unknown) => Response.json({ data });
const auditError = (status: number, code: string) =>
  Response.json({ error: { code, message: "UNSAFE_DIAGNOSTIC" } }, { status });

function mountAuditEvent(
  event: JsonRecord = baseEvent,
  verify: () => Promise<Response> = async () => asPage(verifiedPage),
) {
  const fetcher = vi.fn<typeof fetch>(verify);
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "token",
    fetcher,
  );
  const report = ref<CapabilityReport | undefined>({
    ...commandTestReport(),
    tenant_id: "tenant-id",
  });
  const scope = ref(
    JSON.stringify([
      "https://id.example/v1",
      report.value?.issuer,
      report.value?.client_id,
      "tenant-id",
      report.value?.account_id,
    ]),
  );
  const mounted = mountCommandTest(
    AuditEventDetails,
    { client, event },
    { report, scope },
  );
  return { ...mounted, fetcher };
}

function requestURL(
  fetcher: ReturnType<typeof vi.fn<typeof fetch>>,
  index: number,
) {
  return new URL(String(fetcher.mock.calls[index][0]));
}

function verificationStatus(root: HTMLElement): string | null | undefined {
  return root
    .querySelector("[data-audit-verification-status]")
    ?.getAttribute("data-audit-verification-status");
}

function deferredResponse() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((done) => {
    resolve = done;
  });
  return { promise, resolve };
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
    const { root, fetcher } = mountAuditEvent();
    await flushCommandUI();
    expect(fetcher).not.toHaveBeenCalled();
    expect(root.textContent).not.toContain("审计链验证通过");

    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(fetcher).toHaveBeenCalledTimes(1);
    const url = requestURL(fetcher, 0);
    expect(url.pathname).toBe("/v1/audit/verify-page");
    expect(Object.fromEntries(url.searchParams)).toEqual({
      source: "aero-id",
      partition: "account-id",
    });
    expect(root.textContent).toContain("审计链验证通过");
    expect(root.textContent).toContain("aero-id / tenant-id:account-id");
  });

  it.each([
    ["not verified", async () => asPage({ ...verifiedPage, verified: false })],
    ["string true", async () => asPage({ ...verifiedPage, verified: "true" })],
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

  it("keeps accepted progress during a retryable failure and reuses the original cursor", async () => {
    const { root, fetcher } = mountAuditEvent();
    fetcher.mockResolvedValueOnce(asPage(firstPage));
    fetcher.mockResolvedValueOnce(auditError(503, "audit.ingest_failed"));
    fetcher.mockResolvedValueOnce(asPage(lastPage));
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("in_progress");
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(root.textContent).not.toContain(firstPage.next_cursor);

    commandButton(root, "核验下一页").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("error");
    expect(root.textContent).toContain("本次读取审计未获确认");
    expect(root.textContent).toContain("累计核验 50 条");
    expect(root.textContent).not.toContain("UNSAFE_DIAGNOSTIC");

    commandButton(root, "重试本页").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("verified");
    expect(root.textContent).toContain("累计核验 51 条");
    expect(fetcher).toHaveBeenCalledTimes(3);
    expect(requestURL(fetcher, 1).href).toBe(requestURL(fetcher, 2).href);
    expect(Object.fromEntries(requestURL(fetcher, 2).searchParams)).toEqual({
      cursor: firstPage.next_cursor,
    });
  });

  it("discards an expired cursor and restarts only on explicit action", async () => {
    const { root, fetcher } = mountAuditEvent();
    fetcher.mockResolvedValueOnce(asPage(firstPage));
    fetcher.mockResolvedValueOnce(
      auditError(400, "audit.verification_cursor_invalid"),
    );
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    commandButton(root, "核验下一页").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("error");
    expect(root.textContent).toContain("续页游标已过期或失效");
    expect(root.textContent).not.toContain("重试本页");
    expect(root.querySelector("[data-audit-verification-progress]")).toBeNull();
    expect(fetcher).toHaveBeenCalledTimes(2);

    commandButton(root, "从第一页重新核验").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("verified");
    expect(requestURL(fetcher, 2).href).toBe(requestURL(fetcher, 0).href);
  });

  it("reports an empty partition without reporting verification success", async () => {
    const empty = {
      id: "",
      chain_sequence: "0",
      record_hash: "",
      signature_version: 0,
    };
    const { root, fetcher } = mountAuditEvent();
    fetcher.mockResolvedValueOnce(
      asPage({
        ...verifiedPage,
        head: empty,
        last: empty,
        page_start_sequence: "0",
        page_count: "0",
        verified_count: "0",
        verified: false,
        empty: true,
        status: "empty",
      }),
    );
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("empty");
    expect(root.textContent).not.toContain("审计链验证通过");
    expect(root.querySelector("[data-audit-verification-progress]")).toBeNull();
  });

  it("hides proof pending capability refresh and clears it on a published denial", async () => {
    const { root, report, fetcher } = mountAuditEvent();
    const original = report.value!;
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("verified");
    report.value = undefined;
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("unavailable");
    expect(root.textContent).not.toContain("审计链验证通过");
    expect(root.querySelector("[data-audit-verification-progress]")).toBeNull();
    report.value = { ...original };
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("verified");
    report.value = { ...original, capabilities: [] };
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("unavailable");
    report.value = { ...original };
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("idle");
    report.value = { ...original, tenant_id: "another-tenant" };
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("unavailable");
    expect(root.textContent).not.toContain("验证所属分区链");
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("aborts stopped and revoked reads without adopting late results", async () => {
    const { root, report, fetcher } = mountAuditEvent();
    const late = deferredResponse();
    fetcher.mockReturnValueOnce(late.promise);
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("loading");
    commandButton(root, "停止等待").click();
    const stoppedSignal = fetcher.mock.calls[0][1]?.signal;
    expect(stoppedSignal?.aborted).toBe(true);
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("paused");
    late.resolve(asPage(verifiedPage));
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("paused");

    const original = report.value!;
    const revoked = deferredResponse();
    fetcher.mockReturnValueOnce(revoked.promise);
    commandButton(root, "从第一页重新核验").click();
    await flushCommandUI();
    report.value = undefined;
    expect(fetcher.mock.calls[1][1]?.signal?.aborted).toBe(true);
    revoked.resolve(asPage(verifiedPage));
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("unavailable");
    report.value = original;
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("paused");
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("blocks the same report after a forbidden response", async () => {
    const { root, report, fetcher } = mountAuditEvent();
    fetcher.mockResolvedValueOnce(auditError(403, "auth.forbidden"));
    commandButton(root, "验证所属分区链").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("error");
    expect(root.textContent).not.toContain("从第一页重新核验");
    report.value = { ...report.value! };
    await flushCommandUI();
    expect(fetcher).toHaveBeenCalledTimes(1);
    commandButton(root, "从第一页重新核验").click();
    await flushCommandUI();
    expect(verificationStatus(root)).toBe("verified");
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
