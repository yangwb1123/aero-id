import { describe, expect, it } from "vitest";
import type { AggregateView, JsonRecord } from "../types";
import { resourceDescriptors, resourceSummaries } from "./resourceSummary";
import { commandTestReport } from "./commandTestFixtures";

const dataset = "aero-im.notifications";
const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV";
const secret = "UNAPPROVED-NOTIFICATION-CONTENT";
const tuple = [2026, 303, 12, 34, 56, 123456789, 5, 30, 0];
function item(extra: JsonRecord = {}): JsonRecord {
  return {
    notification_id: id,
    room_id: id,
    message_id: id,
    kind: "mention",
    actor_id: null,
    created_at: tuple,
    read_at: null,
    aggregate_count: null,
    importance_score: 0.75,
    participant_id: secret,
    blocks: secret,
    body: secret,
    acl: secret,
    ...extra,
  };
}
function view(data: JsonRecord = {}, extra: JsonRecord = {}): AggregateView {
  return {
    partial: false,
    source_errors: {},
    snapshots: [
      {
        dataset,
        source: "aero-im",
        source_region: "local",
        status: "fresh",
        version: 7,
        generated_at: "2026-10-30T07:05:00Z",
        last_synced_at: "2026-10-30T07:06:00Z",
        expires_at: "2099-01-01T00:00:00Z",
        data: {
          items: [item()],
          unread_count: 99,
          truncated: false,
          source_account_status: "active",
          ...data,
        },
        ...extra,
      },
    ],
  };
}
function summary(value = view(), datasets?: string[]) {
  const result = resourceSummaries(
    value,
    undefined,
    Date.parse("2026-11-01T00:00:00Z"),
    datasets,
  ).find((entry) => entry.dataset === dataset);
  expect(
    result,
    "returned or explicitly selected notifications must have a business card",
  ).toBeDefined();
  return result!;
}
function text(value = view()) {
  return JSON.stringify(summary(value));
}

describe("bounded, approved IM notification summary", () => {
  it("appends descriptor without reordering 0–3, and has no default ghost card", () => {
    expect(
      resourceDescriptors.slice(0, 4).map((entry) => entry.dataset),
    ).toEqual([
      "aero-vault.usage",
      "aero-vault.buckets",
      "aero-im.workspaces",
      "aero-vault.tenants",
    ]);
    expect(resourceDescriptors[4]?.dataset).toBe(dataset);
    const report = commandTestReport();
    report.datasets.push({
      name: dataset,
      source: "aero-im",
      pii: false,
      registered: true,
      enabled: true,
      authorization: "allowed",
      resource_authorization: "unknown",
      status: "fresh",
      fresh: true,
      version: 7,
    });
    const errors: Array<Record<string, string>> = [
      {},
      { "aero-im": "source.http_403" },
      { "aero-im": secret },
    ];
    for (const source_errors of errors) {
      const value: AggregateView = {
        partial: true,
        source_errors,
        snapshots: [],
      };
      expect(resourceSummaries(value, report)).toHaveLength(4);
      expect(summary(value, [dataset]).state).not.toBe("本地投影可读");
    }
    expect(resourceSummaries(view(), report, undefined, [])).toEqual([]);
    expect(
      resourceSummaries(view(), report, undefined, ["aero-im.workspaces"]).map(
        (entry) => entry.dataset,
      ),
    ).toEqual(["aero-im.workspaces"]);
  });
  it("shows exact references, fixed kind, independent unread count, nanos and explicit nulls only", () => {
    const value = summary();
    expect(value.notifications).toHaveLength(1);
    const encoded = JSON.stringify(value);
    for (const approved of [
      id,
      "提及",
      "99 条",
      "0.75",
      "2026-10-30T12:34:56.123456789+05:30",
      "未读（来源报告）",
      "来源未提供聚合数",
      "来源未提供发起者",
    ])
      expect(encoded).toContain(approved);
    expect(encoded).not.toContain(secret);
    expect(encoded).toContain("不是来源总数");
    expect(encoded).toContain("独立查询");
  });
  it.each([
    ["mention", "提及"],
    ["reply", "回复"],
    ["reaction", "表情回应"],
    ["saved_search", "保存的搜索"],
    ["aggregate_reply", "聚合回复"],
  ])("maps only pinned kind %s", (kind, label) => {
    expect(
      text(
        view({
          items: [
            item({
              kind,
              read_at: tuple,
              aggregate_count: 4294967295,
              actor_id: id,
            }),
          ],
        }),
      ),
    ).toContain(label);
    expect(text(view({ items: [item({ kind, read_at: tuple })] }))).toContain(
      "已读（来源报告）",
    );
  });
  it("separates valid empty, missing list, not_found and inconsistent not_found", () => {
    expect(text(view({ items: [], unread_count: 17 }))).toContain(
      "本次投影未列出通知引用",
    );
    expect(text(view({ items: [], unread_count: 17 }))).toContain("17 条");
    for (const items of [undefined, null]) {
      const result = text(view({ items }));
      expect(result).toContain("通知列表：来源未提供");
      expect(result).not.toContain("本次投影未列出通知引用");
    }
    const notFound = summary(
      view({
        items: [],
        unread_count: 0,
        truncated: false,
        source_account_status: "not_found",
      }),
    );
    expect(notFound.state).toBe("未关联 IM 账户");
    expect(notFound.fields).toEqual([]);
    expect(notFound.listMessage).toBe("");
    expect(notFound.detail).toContain("不会创建");
    for (const data of [
      { items: [item()] },
      { unread_count: 1 },
      { truncated: true },
    ])
      expect(
        summary(
          view({
            items: [],
            unread_count: 0,
            truncated: false,
            source_account_status: "not_found",
            ...data,
          }),
        ).state,
      ).toBe("通知摘要字段无效");
  });
  it.each([
    -1,
    1.5,
    "99",
    true,
    null,
    undefined,
    Infinity,
    Number.MAX_SAFE_INTEGER + 1,
  ])("never coerces/defaults unsafe unread_count %j", (unread_count) => {
    const value = summary(view({ unread_count }));
    expect(
      value.fields.find((field) => field.label === "来源报告的未读数")?.value,
    ).toBe(unread_count === undefined ? "来源未提供" : "字段无效（未展示）");
    expect(value.tone).not.toBe("success");
  });
  it.each(["truncated", "source_account_status"])(
    "does not infer root %s from missing/bad values",
    (field) => {
      for (const value of [undefined, null, true, [], secret]) {
        const result = summary(view({ [field]: value }));
        expect(result.tone).not.toBe("success");
        expect(JSON.stringify(result)).not.toContain(secret);
      }
    },
  );
  it.each([
    { items: {} },
    { items: [null] },
    { items: [{ id, data: item() }] },
    { items: [item({ notification_id: undefined })] },
    { items: [item({ room_id: true })] },
    { items: [item({ message_id: "01800000-0000-7000-8000-000000000002" })] },
    { items: [item(), item()] },
  ])(
    "rejects malformed visible rows/IDs/duplicates without successful empty %j",
    (data) => {
      const result = summary(view(data));
      expect(result.notifications).toEqual([]);
      expect(result.state).toBe("通知列表无效");
      expect(result.listMessage).not.toContain("本次投影未列出通知引用");
    },
  );
  it("rejects sparse visible arrays rather than treating holes as valid rows", () => {
    const result = summary(view({ items: Array(1) }));
    expect(result.state).toBe("通知列表无效");
    expect(result.notifications).toEqual([]);
  });
  it("has fixed diagnostics for unsupported/missing/bad fields, never false read state", () => {
    const result = summary(
      view({
        items: [
          item({
            kind: secret,
            created_at: "2026-10-30T00:00:00Z",
            read_at: {},
            aggregate_count: -1,
            importance_score: 2,
          }),
        ],
      }),
    );
    const encoded = JSON.stringify(result.notifications);
    expect(encoded).toContain("不支持的通知类型");
    expect(encoded).toContain("不支持的时间格式");
    expect(encoded).toContain("读取状态未知");
    expect(encoded).not.toContain("已读（来源报告）");
    expect(encoded).not.toContain("未读（来源报告）");
    expect(encoded).not.toContain(secret);
    expect(result.tone).not.toBe("success");
    const missingRead = text(
      view({ items: [item({ read_at: undefined, created_at: undefined })] }),
    );
    expect(missingRead).toContain("来源未提供时间");
    expect(missingRead).toContain("读取状态未知");
    expect(missingRead).not.toContain("未读（来源报告）");
  });
  it.each(["aggregate_count", "importance_score", "actor_id"])(
    "does not default missing/null/invalid %s",
    (field) => {
      for (const value of [undefined, {}, true, secret, -1, Infinity]) {
        const result = summary(view({ items: [item({ [field]: value })] }));
        expect(result.tone).not.toBe("success");
        expect(JSON.stringify(result)).not.toContain(secret);
      }
    },
  );
  it("retains stale/partial/source truncation and independently bounds the local visible suffix", () => {
    const items = Array.from({ length: 50 }, (_, index) =>
      item({
        notification_id: `01ARZ3NDEKTSV4RRFFQ69G5F${String(index).padStart(2, "0")}`,
      }),
    );
    // Suffix is deliberately not validated or expanded; it is not a census.
    items.push({ notification_id: secret });
    const value = view({ items, truncated: true }, { status: "stale" });
    value.partial = true;
    const result = summary(value);
    expect(result.notifications).toHaveLength(50);
    const encoded = JSON.stringify(result);
    for (const expected of [
      "陈旧投影",
      "历史通知摘要",
      "聚合结果不完整",
      "来源投影已截断",
      "其余未验证或展示",
    ])
      expect(encoded).toContain(expected);
    expect(encoded).not.toContain(secret);
    expect(summary(view({ items: [], truncated: true })).listMessage).toContain(
      "不能确定通知是否为空",
    );
  });
  it("preserves metadata without borrowing it to fill row time or claiming freshness", () => {
    const result = summary(
      view(
        { items: [item({ created_at: undefined })] },
        { generated_at: "", last_synced_at: null, expires_at: {}, version: 0 },
      ),
    );
    expect(result.metadata.map((entry) => entry.label)).toEqual([
      "来源区域",
      "来源版本",
      "来源生成时间",
      "最后同步时间",
      "投影到期时间",
    ]);
    expect(JSON.stringify(result.notifications)).not.toContain(
      "2026-10-30T07:05:00Z",
    );
    expect(JSON.stringify(result)).toContain("来源元数据");
    expect(result.tone).not.toBe("success");
  });
  it.each(["unknown", "unavailable"])(
    "does not show retained notifications when projection %s",
    (status) => {
      const result = summary(view({}, { status }));
      expect(result.notifications).toEqual([]);
      expect(result.fields).toEqual([]);
    },
  );
  it("rejects duplicate/wrong-source snapshots and the 64-snapshot overflow", () => {
    const duplicate = view();
    duplicate.snapshots!.push(duplicate.snapshots![0]!);
    expect(summary(duplicate).state).toBe("摘要字段无效");
    expect(summary(view({}, { source: "aero-vault" })).state).toBe(
      "摘要字段无效",
    );
    const oversized = view();
    oversized.snapshots = Array.from(
      { length: 65 },
      () => oversized.snapshots![0]!,
    );
    expect(summary(oversized).state).toBe("摘要字段无效");
  });
  it.each([
    ["source.no_projection", "待同步"],
    ["source.not_configured", "未接通"],
    ["source.http_403", "读取被拒绝"],
    ["source.unavailable", "来源故障"],
    [secret, "来源故障"],
  ])(
    "only an explicit notification scope gets fixed missing reason %s",
    (code, state) => {
      const value: AggregateView = {
        snapshots: [],
        partial: true,
        source_errors: { "aero-im": code },
      };
      const result = summary(value, [dataset]);
      expect(result.state).toBe(state);
      expect(JSON.stringify(result)).not.toContain(secret);
      expect(result.fields).toEqual([]);
    },
  );
});
