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
const dataset = "aero-vault.tenants";
const sentinel = "UNAPPROVED-FIELD-MUST-NOT-RENDER";
const datasets = [{ name: dataset, source: "aero-vault", pii: false }];
function view(status: unknown = "active"): AggregateView {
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
        source: "aero-vault",
        source_region: "local",
        version: 7,
        status: "fresh",
        generated_at: "2026-10-16T09:00:00Z",
        last_synced_at: "2026-10-16T09:01:00Z",
        expires_at: "2099-01-01T00:00:00Z",
        data: {
          items: [{ id: "opaque-source-tenant", status, acl: sentinel }],
          secret: sentinel,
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
function mount(
  kind: "resources" | "overview",
  intercept?: (url: URL) => Promise<Response> | undefined,
) {
  let current = view();
  let status = 200;
  const reads: { url: URL; init?: RequestInit }[] = [];
  const fetcher = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input));
    reads.push({ url, init });
    const pending = intercept?.(url);
    if (pending) return pending;
    if (url.pathname === "/v1/account-datasets")
      return Response.json({ data: { datasets } });
    if (url.pathname === "/v1/me")
      return Response.json({
        data: { account: current.account, sources: [], memberships: [] },
      });
    expect(["/v1/me/resources", "/v1/me/overview"]).toContain(url.pathname);
    expect([...url.searchParams]).toEqual([["consistency", "eventual"]]);
    return status === 200
      ? Response.json({ data: current })
      : Response.json(
          { error: { code: "source.unavailable", message: "受控读取故障" } },
          { status },
        );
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
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "fixture-only",
    fetcher,
  );
  const root = document.createElement("div");
  document.body.append(root);
  const app = createApp(kind === "resources" ? ResourcesPage : OverviewPage, {
    client,
  });
  app.provide(capabilityContextKey, () => report.value);
  app.mount(root);
  let mounted = true;
  const unmount = () => {
    if (mounted) {
      app.unmount();
      root.remove();
      mounted = false;
    }
  };
  cleanups.push(unmount);
  return {
    root,
    reads,
    report,
    unmount,
    replace: (value: AggregateView) => {
      current = value;
    },
    fail: (value: boolean) => {
      status = value ? 503 : 200;
    },
  };
}
function card(root: HTMLElement) {
  return root.querySelector<HTMLElement>(
    `[data-resource-dataset="${dataset}"]`,
  );
}
function onlyGets(reads: ReturnType<typeof mount>["reads"]) {
  for (const { init } of reads) {
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
    expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
  }
}

describe("Vault tenant summary through the original pages and real client", () => {
  it.each(["resources", "overview"] as const)(
    "renders source tenant id/status and metadata on %s without a command or data read",
    async (kind) => {
      const test = mount(kind);
      await vi.waitFor(() =>
        expect(card(test.root)?.textContent).toContain("opaque-source-tenant"),
      );
      const text = card(test.root)!.textContent!;
      expect(text).toContain("active（Vault 报告为活跃）");
      for (const metadata of [
        "aero-vault",
        "local",
        "7 （仅该来源）",
        "2026-10-16T09:00:00Z",
        "2026-10-16T09:01:00Z",
        "2099-01-01T00:00:00Z",
      ])
        expect(text).toContain(metadata);
      expect(text).toContain("不是 Snaplink 身份状态");
      expect(test.root.innerHTML).not.toContain(sentinel);
      expect(card(test.root)!.querySelectorAll("button,a,input")).toHaveLength(
        0,
      );
      expect(test.reads).toHaveLength(kind === "resources" ? 2 : 3);
      expect(test.reads.some(({ url }) => url.pathname.includes("/data"))).toBe(
        false,
      );
      onlyGets(test.reads);
    },
  );
  it.each(["resources", "overview"] as const)(
    "explicit %s refresh only repeats original GETs and adopts reported unknown",
    async (kind) => {
      const test = mount(kind);
      await vi.waitFor(() =>
        expect(card(test.root)?.textContent).toContain("active（"),
      );
      const count = test.reads.length;
      test.replace(view("unknown"));
      commandButton(
        test.root,
        kind === "resources" ? "刷新资源摘要" : "刷新账户概览",
      ).click();
      await vi.waitFor(() =>
        expect(card(test.root)?.textContent).toContain(
          "unknown（Vault 未查到租户行）",
        ),
      );
      expect(test.reads).toHaveLength(count * 2);
      expect(card(test.root)!.textContent).not.toContain("未关联");
      onlyGets(test.reads);
    },
  );
  it("keeps disabled connector and unknown qualification readable but hides content after explicit denial", async () => {
    const test = mount("resources");
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("active（"),
    );
    test.report.value.datasets[0]!.authorization = "unknown";
    test.report.value.datasets[0]!.enabled = false;
    await nextTick();
    expect(card(test.root)!.textContent).toContain("本地读取资格：未知");
    expect(card(test.root)!.textContent).toContain("摘要连接未启用");
    expect(card(test.root)!.textContent).toContain("opaque-source-tenant");
    test.report.value.datasets[0]!.authorization = "denied";
    await nextTick();
    expect(card(test.root)!.textContent).toContain("读取被拒绝");
    expect(card(test.root)!.textContent).not.toContain("opaque-source-tenant");
    expect(test.reads).toHaveLength(2);
  });
  it("preserves stale/partial/truncated warnings without inferring status or source totals", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    const next = view("unknown");
    next.partial = true;
    next.stale_datasets = [dataset];
    (next.snapshots![0]!.data as JsonRecord).truncated = true;
    test.replace(next);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("陈旧投影"),
    );
    expect(card(test.root)!.textContent).toContain("聚合结果不完整");
    expect(card(test.root)!.textContent).toContain("来源投影已截断");
    expect(card(test.root)!.textContent).toContain("unknown（");
    expect(card(test.root)!.textContent).toContain("不是来源总数");
  });
  it("shows a read failure rather than an empty tenant list and recovers by explicit original GET", async () => {
    const test = mount("resources");
    await vi.waitFor(() => expect(card(test.root)).not.toBeNull());
    test.fail(true);
    commandButton(test.root, "刷新资源摘要").click();
    await vi.waitFor(() =>
      expect(test.root.textContent).toContain("受控读取故障"),
    );
    expect(card(test.root)).toBeNull();
    expect(test.reads).toHaveLength(4);
    test.fail(false);
    commandButton(test.root, "重试").click();
    await vi.waitFor(() =>
      expect(card(test.root)?.textContent).toContain("opaque-source-tenant"),
    );
    expect(test.reads).toHaveLength(6);
    onlyGets(test.reads);
  });
  it.each(["resources", "overview"] as const)(
    "aborts every pending %s GET on unmount and ignores late tenant content",
    async (kind) => {
      const complete: Array<(value: Response) => void> = [];
      const test = mount(
        kind,
        () => new Promise<Response>((resolve) => complete.push(resolve)),
      );
      await vi.waitFor(() =>
        expect(test.reads).toHaveLength(kind === "resources" ? 2 : 3),
      );
      test.unmount();
      expect(test.reads.every(({ init }) => init?.signal?.aborted)).toBe(true);
      complete.forEach((resolve) => resolve(Response.json({ data: view() })));
      await nextTick();
      expect(test.root.textContent).not.toContain("opaque-source-tenant");
      onlyGets(test.reads);
    },
  );
});
