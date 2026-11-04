import { describe, expect, it } from "vitest";
import { resourceDescriptors, resourceSummaries } from "./resourceSummary";
import { commandTestReport } from "./commandTestFixtures";
import type { AggregateView, JsonRecord } from "../types";

const dataset = "aero-vault.tenants";
const sentinel = "UNAPPROVED-FIELD-MUST-NOT-RENDER";
export function tenantView(
  data: unknown = { items: [{ id: "opaque-vault-tenant", status: "active" }] },
): AggregateView {
  return {
    partial: false,
    source_errors: {},
    snapshots: [
      {
        dataset,
        source: "aero-vault",
        source_region: "local",
        version: 7,
        generated_at: "2026-10-16T09:00:00Z",
        last_synced_at: "2026-10-16T09:01:00Z",
        expires_at: "2099-01-01T00:00:00Z",
        status: "fresh",
        data,
      },
    ],
  };
}
function summary(data?: unknown, extra: JsonRecord = {}) {
  const view = tenantView(data);
  Object.assign(view.snapshots![0]!, extra);
  return resourceSummaries(view).find((item) => item.dataset === dataset)!;
}
function report(
  authorization: "allowed" | "denied" | "unknown",
  enabled = true,
) {
  const value = commandTestReport();
  value.datasets = [
    {
      name: dataset,
      source: "aero-vault",
      pii: false,
      registered: true,
      enabled,
      authorization,
      resource_authorization: "unknown",
      status: "unknown",
      fresh: false,
      version: 0,
    },
  ];
  return value;
}

describe("approved Vault tenant projection fields", () => {
  it("appends the descriptor without moving inherited indexes and maps only id/status", () => {
    expect(resourceDescriptors.slice(0, 3).map((item) => item.dataset)).toEqual(
      ["aero-vault.usage", "aero-vault.buckets", "aero-im.workspaces"],
    );
    expect(resourceDescriptors[3]?.dataset).toBe(dataset);
    const value = summary({
      items: [
        {
          id: "opaque-vault-tenant",
          status: "active",
          name: sentinel,
          acl: sentinel,
        },
      ],
      token: sentinel,
    });
    expect(value.tenants).toEqual([
      { id: "opaque-vault-tenant", status: "active（Vault 报告为活跃）" },
    ]);
    expect(JSON.stringify(value)).not.toContain(sentinel);
    expect(value.metadata.map((item) => item.value)).toEqual([
      "local",
      "7 （仅该来源）",
      "2026-10-16T09:00:00Z",
      "2026-10-16T09:01:00Z",
      "2099-01-01T00:00:00Z",
    ]);
  });
  it("keeps source unknown separate from identity linkage, freshness and grant", () => {
    const value = summary({
      items: [{ id: "opaque-vault-tenant", status: "unknown" }],
    });
    expect(value.tenants[0]?.status).toBe("unknown（Vault 未查到租户行）");
    expect(value.state).toBe("本地投影可读");
    expect(JSON.stringify(value)).not.toContain("未关联");
  });
  it.each(["suspended", "disabled", "ban", sentinel, "ACTIVE", " active "])(
    "does not echo or invent unsupported status %s",
    (status) => {
      const value = summary({ items: [{ id: "native-id", status }] });
      expect(value.tenants[0]?.status).toBe("不支持的租户状态（未展示原值）");
      expect(value.warnings.join()).toContain("租户状态");
      expect(JSON.stringify(value)).not.toContain(status);
    },
  );
  it.each([undefined, null])(
    "distinguishes missing status %s from unknown",
    (status) => {
      expect(
        summary({ items: [{ id: "native-id", status }] }).tenants[0]?.status,
      ).toBe("来源未提供");
    },
  );
  it.each([1, false, {}, [], "", "bad\nstatus"])(
    "rejects invalid status %j without coercion",
    (status) => {
      const value = summary({ items: [{ id: "native-id", status }] });
      expect(value.tenants[0]?.status).toBe("字段无效（未展示）");
      expect(value.tone).not.toBe("success");
    },
  );
  it.each([{}, { items: null }, { data: { items: [] } }])(
    "distinguishes missing items from valid empty %j",
    (data) => {
      const value = summary(data);
      expect(value.tenants).toEqual([]);
      expect(value.listMessage).toBe("租户列表：来源未提供");
      expect(value.tone).not.toBe("success");
    },
  );
  it("separates empty and truncated empty without asserting a source total", () => {
    expect(summary({ items: [] }).listMessage).toBe(
      "本次投影未列出租户；不证明远端没有租户。",
    );
    expect(summary({ items: [], truncated: true }).listMessage).toBe(
      "投影已截断，不能确定租户列表是否为空",
    );
    expect(summary({ truncated: true }).listMessage).toBe(
      "租户列表：来源未提供",
    );
  });
  it.each([
    { items: {} },
    { items: "[]" },
    { items: [null] },
    { items: ["native-id"] },
    { items: [{ tenant_id: "alias", status: "active" }] },
    { items: [{ id: "", status: "active" }] },
    { items: [{ id: 1, status: "active" }] },
    { items: [{ id: "bad\nid", status: "active" }] },
    { items: [{ id: "a".repeat(513), status: "active" }] },
    {
      items: [
        { id: "same", status: "active" },
        { id: "same", status: "unknown" },
      ],
    },
  ])(
    "does not turn malformed/duplicate visible rows into a successful empty list %j",
    (data) => {
      const value = summary(data);
      expect(value.tenants).toEqual([]);
      expect(value.listMessage).toContain("未展示");
      expect(value.state).toBe("租户列表无效");
    },
  );
  it("rejects malformed truncation and foreign source without falling back to aliases", () => {
    expect(summary({ items: [], truncated: "true" }).state).toBe(
      "摘要字段无效",
    );
    expect(summary(undefined, { source: "aero-im" }).state).toBe(
      "摘要字段无效",
    );
    const view = tenantView();
    view.snapshots![0]!.dataset = "aero-vault.tenant";
    expect(
      resourceSummaries(view).find((item) => item.dataset === dataset)!.tenants,
    ).toEqual([]);
  });
  it("rejects duplicate snapshots and more than 64 snapshots", () => {
    const view = tenantView();
    view.snapshots!.push({ ...view.snapshots![0]! });
    expect(resourceSummaries(view)[3]!.state).toBe("摘要字段无效");
    view.snapshots = Array.from({ length: 65 }, () => ({
      ...view.snapshots![0]!,
    }));
    expect(resourceSummaries(view)[3]!.tenants).toEqual([]);
    expect(resourceSummaries(view)[3]!.state).toBe("摘要字段无效");
  });
  it("validates only the first 50 rows and never treats length or supplied total as a source total", () => {
    const items: unknown[] = Array.from({ length: 50 }, (_, index) => ({
      id: `native-${index}`,
      status: "active",
    }));
    Object.defineProperty(items, 50, {
      get: () => {
        throw new Error("unshown row expanded");
      },
    });
    const value = summary({ items, total: 9999, truncated: true });
    expect(value.tenants).toHaveLength(50);
    expect(value.warnings.join()).toContain("其余未验证或展示");
    expect(value.listMessage).toContain("不是来源总数");
    expect(JSON.stringify(value)).not.toContain("9999");
  });
  it.each(["unavailable", "unknown"])(
    "hides retained tenant values for projection %s",
    (status) => {
      expect(summary(undefined, { status }).tenants).toEqual([]);
    },
  );
  it("keeps stale, partial and expiry independent of the reported tenant status", () => {
    const view = tenantView();
    view.partial = true;
    view.stale_datasets = [dataset];
    const value = resourceSummaries(view)[3]!;
    expect(value.state).toBe("陈旧投影");
    expect(value.tenants[0]?.status).toContain("active");
    expect(value.warnings.join()).toContain("聚合结果不完整");
    expect(
      summary(undefined, { expires_at: "2020-01-01T00:00:00Z" }).state,
    ).toBe("陈旧投影");
  });
  it.each([
    ["source.not_configured", "未接通"],
    ["source.no_projection", "待同步"],
    ["source.http_403", "读取被拒绝"],
    ["source.unavailable", "来源故障"],
    ["source.summary_incomplete", "来源结果不完整"],
    ["", "可用性未知"],
  ])(
    "separates missing reason %s without deriving tenant lifecycle",
    (code, state) => {
      const view = tenantView();
      view.snapshots = [];
      view.source_errors = { "aero-vault": code };
      const value = resourceSummaries(view)[3]!;
      expect(value.state).toBe(state);
      expect(value.tenants).toEqual([]);
      expect(JSON.stringify(value)).not.toMatch(/suspended|disabled|ban/);
    },
  );
  it("separates capability denial, unknown and disabled connector from historical content", () => {
    expect(
      resourceSummaries(tenantView(), report("denied"))[3]!.tenants,
    ).toEqual([]);
    const value = resourceSummaries(tenantView(), report("unknown", false))[3]!;
    expect(value.tenants).toHaveLength(1);
    expect(value.guidance).toContain("资格：未知");
    expect(value.guidance).toContain("连接未启用");
    const view = tenantView();
    view.source_errors = { "aero-vault": "source.http_403" };
    expect(resourceSummaries(view)[3]!.warnings.join()).toContain("读取被拒绝");
    expect(JSON.stringify(resourceSummaries(view)[3])).not.toContain("停用");
  });
  it("does not show an unselected tenant dataset as read or missing", () => {
    expect(
      resourceSummaries(tenantView(), undefined, Date.now(), [
        "aero-vault.usage",
      ]).map((item) => item.dataset),
    ).toEqual(["aero-vault.usage"]);
    expect(resourceSummaries(tenantView(), undefined, Date.now(), [])).toEqual(
      [],
    );
  });
});
