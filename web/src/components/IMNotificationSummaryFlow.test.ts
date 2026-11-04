import { createApp, nextTick, ref } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import { capabilityContextKey } from "../hooks/capabilityContext";
import type { AggregateView, JsonRecord } from "../types";
import {
  commandButton,
  commandTestReport,
  testAccountID,
} from "./commandTestFixtures";
import OverviewPage from "../pages/OverviewPage.vue";
import ResourcesPage from "../pages/ResourcesPage.vue";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);
const dataset = "aero-im.notifications";
const id = "01ARZ3NDEKTSV4RRFFQ69G5FAV";
const secret = "UNAPPROVED-NOTIFICATION-CONTENT";
const datasets = [{ name: dataset, source: "aero-im", pii: false }];
function view(): AggregateView {
  return {
    account: {
      account_id: testAccountID,
      tenant_id: "tenant-a",
      home_region: "local",
    },
    consistency: "eventual",
    partial: false,
    source_errors: {},
    snapshots: [
      {
        dataset,
        source: "aero-im",
        source_region: "local",
        version: 7,
        status: "fresh",
        generated_at: "2026-10-30T07:05:00Z",
        last_synced_at: "2026-10-30T07:06:00Z",
        expires_at: "2099-01-01T00:00:00Z",
        data: {
          source_account_status: "active",
          unread_count: 99,
          truncated: false,
          items: [
            {
              notification_id: id,
              room_id: id,
              message_id: id,
              actor_id: null,
              kind: "mention",
              created_at: [2026, 303, 12, 34, 56, 123456789, 5, 30, 0],
              read_at: null,
              aggregate_count: null,
              importance_score: 0.75,
              participant_id: secret,
              blocks: secret,
              acl: secret,
            },
          ],
          body: secret,
        },
      },
    ],
  };
}
const cleanups: Array<() => void> = [];
afterEach(() => {
  cleanups.splice(0).forEach((fn) => fn());
  vi.restoreAllMocks();
});
function mount(kind: "resources" | "overview", hold = false) {
  let current = view();
  let failed = false;
  const reads: { url: URL; init?: RequestInit }[] = [];
  const releases: Array<() => void> = [];
  const fetcher = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input));
    reads.push({ url, init });
    const response =
      url.pathname === "/v1/account-datasets"
        ? Response.json({ data: { datasets } })
        : url.pathname === "/v1/me"
          ? Response.json({
              data: { account: current.account, sources: [], memberships: [] },
            })
          : failed
            ? Response.json(
                {
                  error: {
                    code: "source.unavailable",
                    message: "受控通知摘要读取故障",
                  },
                },
                { status: 503 },
              )
            : Response.json({ data: current });
    expect([
      "/v1/account-datasets",
      "/v1/me",
      "/v1/me/resources",
      "/v1/me/overview",
    ]).toContain(url.pathname);
    if (
      url.pathname === "/v1/me/resources" ||
      url.pathname === "/v1/me/overview"
    )
      expect([...url.searchParams]).toEqual([["consistency", "eventual"]]);
    return hold
      ? new Promise<Response>((resolve) =>
          releases.push(() => resolve(response)),
        )
      : response;
  });
  const report = ref(commandTestReport());
  report.value.datasets = datasets.map((item) => ({
    ...item,
    registered: true,
    enabled: true,
    authorization: "allowed",
    resource_authorization: "unknown",
    status: "fresh",
    fresh: true,
    version: 7,
  }));
  const root = document.createElement("div");
  document.body.append(root);
  const app = createApp(kind === "resources" ? ResourcesPage : OverviewPage, {
    client: new AeroIdClient(
      "https://id.example/v1",
      () => "fixture-only",
      fetcher,
    ),
  });
  app.provide(capabilityContextKey, () => report.value);
  app.mount(root);
  let active = true;
  const unmount = () => {
    if (active) {
      app.unmount();
      root.remove();
      active = false;
    }
  };
  cleanups.push(() => {
    unmount();
    releases.splice(0).forEach((release) => release());
  });
  return {
    root,
    reads,
    report,
    unmount,
    replace: (value: AggregateView) => {
      current = value;
    },
    fail: (value: boolean) => {
      failed = value;
    },
    release: () => releases.splice(0).forEach((release) => release()),
  };
}
function card(root: HTMLElement) {
  return root.querySelector<HTMLElement>(
    `[data-resource-dataset="${dataset}"]`,
  );
}
function onlyGets(test: ReturnType<typeof mount>) {
  for (const { url, init } of test.reads) {
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
    expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
    expect(url.origin).toBe("https://id.example");
  }
}
describe("IM notification summary from real client through original Resources/Overview", () => {
  it.each(["resources", "overview"] as const)(
    "renders approved references, tuple time, independent counts and metadata on %s",
    async (kind) => {
      const test = mount(kind);
      await vi.waitFor(() =>
        expect(card(test.root)?.textContent).toContain(id),
      );
      const text = card(test.root)!.textContent!;
      for (const expected of [
        "IM 通知收件摘要",
        "提及",
        "99 条",
        "0.75",
        "2026-10-30T12:34:56.123456789+05:30",
        "未读（来源报告）",
        "7 （仅该来源）",
        "2026-10-30T07:05:00Z",
        "2026-10-30T07:06:00Z",
        "2099-01-01T00:00:00Z",
        "不是账户 UUID",
        "启发式",
        "通知处理仍由 IM",
      ])
        expect(text).toContain(expected);
      expect(test.root.innerHTML).not.toContain(secret);
      expect(card(test.root)!.querySelectorAll("button,a,input")).toHaveLength(
        0,
      );
      expect(test.reads).toHaveLength(kind === "resources" ? 2 : 3);
      onlyGets(test);
    },
  );
  it.each(["resources", "overview"] as const)(
    "does not add a default ghost notification card on %s even with catalog or source error",
    async (kind) => {
      const test = mount(kind);
      await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
      const value = view();
      value.snapshots = [];
      value.partial = true;
      value.source_errors = { "aero-im": "source.http_403" };
      test.replace(value);
      commandButton(
        test.root,
        kind === "resources" ? "刷新资源摘要" : "刷新账户概览",
      ).click();
      await vi.waitFor(() =>
        expect(test.reads).toHaveLength(kind === "resources" ? 4 : 6),
      );
      await vi.waitFor(() =>
        expect(
          test.root.querySelectorAll("[data-resource-dataset]"),
        ).toHaveLength(4),
      );
      expect(card(test.root)).toBeNull();
      onlyGets(test);
    },
  );
  it("refreshes via only original GETs and distinguishes not_found from normal unread zero", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    const value = view();
    value.snapshots![0]!.data = {
      items: [],
      unread_count: 0,
      truncated: false,
      source_account_status: "not_found",
    };
    test.replace(value);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("未关联 IM 账户"),
    );
    expect(card(test.root)!.textContent).not.toContain("来源报告的未读数");
    expect(card(test.root)!.textContent).toContain("不等于空通知");
    expect(test.reads).toHaveLength(4);
    onlyGets(test);
  });
  it("does not borrow metadata for missing row times or treat arbitrary read_at as read/unread", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    const value = view();
    const data = value.snapshots![0]!.data as JsonRecord;
    (data.items as JsonRecord[])[0]!.created_at = undefined;
    (data.items as JsonRecord[])[0]!.read_at = {};
    test.replace(value);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("读取状态未知"),
    );
    const list = card(test.root)!.querySelector(
      '[aria-label="IM 来源报告的通知引用"]',
    )!;
    expect(list.textContent).toContain("来源未提供时间");
    expect(list.textContent).not.toContain("已读（来源报告）");
    expect(list.textContent).not.toContain("未读（来源报告）");
    expect(list.textContent).not.toContain("2026-10-30T07:05:00Z");
  });
  it("retains historical/partial/truncated warnings and hides content on current dataset denial", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    const value = view();
    value.partial = true;
    value.stale_datasets = [dataset];
    (value.snapshots![0]!.data as JsonRecord).truncated = true;
    test.replace(value);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("历史通知摘要"),
    );
    expect(card(test.root)!.textContent).toContain("聚合结果不完整");
    expect(card(test.root)!.textContent).toContain("来源投影已截断");
    test.report.value.datasets[0]!.authorization = "unknown";
    test.report.value.datasets[0]!.enabled = false;
    await nextTick();
    expect(card(test.root)!.textContent).toContain(id);
    expect(card(test.root)!.textContent).toContain("本地读取资格：未知");
    test.report.value.datasets[0]!.authorization = "denied";
    await nextTick();
    expect(card(test.root)!.textContent).toContain("读取被拒绝");
    expect(card(test.root)!.textContent).not.toContain(id);
    expect(test.reads).toHaveLength(4);
  });
  it("read failure is not an empty inbox; recovery is an explicit original GET", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    test.fail(true);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(test.root.textContent).toContain("受控通知摘要读取故障"),
    );
    expect(card(test.root)).toBeNull();
    expect(test.reads).toHaveLength(4);
    test.fail(false);
    commandButton(test.root, "重试").click();
    await vi.waitFor(() => expect(card(test.root)?.textContent).toContain(id));
    expect(test.reads).toHaveLength(6);
    onlyGets(test);
  });
  it.each(["resources", "overview"] as const)(
    "aborts all original %s GETs on unmount and refuses late content",
    async (kind) => {
      const test = mount(kind, true);
      await vi.waitFor(() =>
        expect(test.reads).toHaveLength(kind === "resources" ? 2 : 3),
      );
      test.unmount();
      expect(test.reads.every(({ init }) => init?.signal?.aborted)).toBe(true);
      test.release();
      await nextTick();
      expect(test.root.textContent).not.toContain(id);
      onlyGets(test);
    },
  );
});
