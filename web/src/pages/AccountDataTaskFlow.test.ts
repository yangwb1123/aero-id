import { computed, defineComponent, h, nextTick, ref } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import type { CommandIntent, CommandPlan } from "../api/commandIntent";
import { routeDetails, useHashRoute } from "../router";
import ConnectionsPage from "./ConnectionsPage.vue";
import JobsPage from "./JobsPage.vue";
import { loadCommandPreviews } from "../components/commandPreviewStorage";
import {
  commandButton,
  commandTestIntent,
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testDatasets,
  testIntentID,
  testReceiptID,
  testScope,
  unmountCommandTests,
} from "../components/commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { irisCommandTestStubs } =
    await import("../components/commandTestFixtures");
  const { defineComponent, h } = await import("vue");
  return {
    ...irisCommandTestStubs(),
    IrisSelect: defineComponent({
      props: ["modelValue", "items", "multiple"],
      emits: ["update:modelValue"],
      setup:
        (props, { emit }) =>
        () =>
          h(
            "select",
            {
              multiple: props.multiple !== undefined,
              value: props.modelValue,
              onChange: (event: Event) =>
                emit(
                  "update:modelValue",
                  [...(event.target as HTMLSelectElement).selectedOptions].map(
                    (item) => item.value,
                  ),
                ),
            },
            props.items.map((item: { value: string; label: string }) =>
              h("option", { value: item.value }, item.label),
            ),
          ),
    }),
  };
});

const sourceReference = {
  id: "01800000-0000-7000-8000-000000000011",
  source: "aero-vault",
  source_region: "local",
  source_account_id: "vault-native-account",
  scope_type: "tenant",
  scope_id: "same-opaque-reference",
  status: "active",
  version: 17,
  generated_at: "2026-10-16T00:00:00Z",
  last_synced_at: "2026-10-16T00:00:01Z",
};
async function digest(value: string): Promise<string> {
  const bytes = await crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(value),
  );
  return `v1:${Array.from(new Uint8Array(bytes), (item) =>
    item.toString(16).padStart(2, "0"),
  ).join("")}`;
}
const clients: AeroIdClient[] = [];
beforeEach(() => {
  sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});
afterEach(() => {
  unmountCommandTests();
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  window.history.replaceState(null, "", "/");
  vi.restoreAllMocks();
});

function jobOf(plan: CommandPlan) {
  return {
    job_id: testReceiptID,
    account_id: testAccountID,
    actor_uid: "fixture-original-initiator",
    tenant_id: "tenant-a",
    request_id: "scoped-task-request",
    job_type: plan.kind,
    status: "completed",
    request: { datasets: plan.datasets },
    result:
      plan.kind === "sync"
        ? {
            mode: "sync",
            sources: {
              "aero-vault": { status: "synced", count: 1, complete: true },
            },
          }
        : {
            selected_datasets: plan.datasets,
            complete: true,
            coverage_complete: true,
            traversal_complete: true,
            dataset_count: 1,
            source_count: 1,
            membership_count: 0,
          },
    attempt: 1,
    created_at: "2026-10-16T09:00:00Z",
    updated_at: "2026-10-16T09:02:00Z",
    completed_at: "2026-10-16T09:02:00Z",
  };
}

function flow(options: { lostPrepare?: boolean; lostExecute?: boolean } = {}) {
  const requests: {
    method: string;
    path: string;
    query: string;
    key?: string | null;
    body?: CommandPlan;
  }[] = [];
  let prepared: CommandIntent | undefined;
  let originalKey: string | undefined;
  let lostPrepare = options.lostPrepare === true;
  let lostExecute = options.lostExecute === true;
  let plan: CommandPlan | undefined;
  async function prepareResponse(
    url: URL,
    key: string | null,
    body: { plan?: CommandPlan; account_id?: string } | undefined,
  ) {
    expect(url.pathname).toBe("/v1/command-intents");
    expect(body?.account_id).toBe(testAccountID);
    expect(Object.keys(body ?? {}).sort()).toEqual(["account_id", "plan"]);
    const requested = body?.plan;
    expect(requested && Object.keys(requested).sort()).toEqual([
      "datasets",
      "kind",
    ]);
    expect(requested?.datasets).toEqual(["aero-vault.usage"]);
    expect(["sync", "export"]).toContain(requested?.kind);
    expect(requested?.datasets).not.toContain(sourceReference.scope_id);
    plan = requested;
    originalKey = key ?? undefined;
    prepared = commandTestIntent(requested, testAccountID);
    if (lostPrepare) {
      lostPrepare = false;
      throw new TypeError("lost prepare response");
    }
    return Response.json({ data: prepared }, { status: 201 });
  }
  async function executeResponse(url: URL, init?: RequestInit) {
    expect(url.pathname).toBe(`/v1/command-intents/${testIntentID}/execute`);
    expect(prepared?.status).toBe("prepared");
    expect(JSON.parse(String(init?.body))).toEqual({
      version: 1,
      confirmation_digest: prepared?.confirmation_digest,
    });
    prepared = {
      ...prepared!,
      status: "executed",
      version: 2,
      receipt_kind: "sync_job",
      receipt_id: testReceiptID,
    };
    if (lostExecute) {
      lostExecute = false;
      throw new TypeError("lost execute response");
    }
    return Response.json({ data: prepared });
  }
  async function readResponse(url: URL, key: string | null) {
    if (url.pathname === "/v1/me/sources")
      return Response.json({
        data: { sources: [sourceReference], next_cursor: "" },
      });
    if (url.pathname === "/v1/me/memberships")
      return Response.json({ data: { memberships: [], next_cursor: "" } });
    if (url.pathname === "/v1/account-datasets")
      return Response.json({ data: { datasets: testDatasets } });
    if (url.pathname === "/v1/me/data") {
      expect(url.searchParams.getAll("dataset")).toEqual(["aero-vault.usage"]);
      expect(url.searchParams.get("consistency")).toBe("eventual");
      expect(url.searchParams.has("scope_id")).toBe(false);
      expect(url.searchParams.has("role")).toBe(false);
      return Response.json({
        data: {
          account: { account_id: testAccountID, tenant_id: "tenant-a" },
          consistency: "eventual",
          snapshots: [
            {
              dataset: "aero-vault.usage",
              source: "aero-vault",
              status: "fresh",
              version: 42,
              data: { used_bytes: 1048576 },
            },
          ],
        },
      });
    }
    if (url.pathname === "/v1/sync/jobs")
      return Response.json({
        data: { jobs: plan ? [jobOf(plan)] : [], next_cursor: "" },
      });
    if (url.pathname === `/v1/sync/jobs/${testReceiptID}`)
      return Response.json({ data: jobOf(plan!) });
    if (url.pathname === `/v1/command-intents/${testIntentID}`) {
      expect(prepared?.status).toBe("executed");
      return Response.json({ data: prepared });
    }
    if (url.pathname === "/v1/command-intents/by-key") {
      expect(key).toBe(originalKey);
      return Response.json({
        data: {
          key_digest: await digest(originalKey!),
          intent: prepared,
        },
      });
    }
    throw new Error(`unexpected fixture request: GET ${url.pathname}`);
  }
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input));
      const method = (init?.method ?? "GET").toUpperCase();
      const key = new Headers(init?.headers).get("Idempotency-Key");
      const body =
        method === "POST"
          ? (JSON.parse(String(init?.body)) as {
              plan?: CommandPlan;
              account_id?: string;
            })
          : undefined;
      requests.push({
        method,
        path: url.pathname,
        query: url.search,
        key,
        body: body?.plan,
      });
      if (method === "POST")
        return url.pathname === "/v1/command-intents"
          ? prepareResponse(url, key, body)
          : executeResponse(url, init);
      expect(method).toBe("GET");
      return readResponse(url, key);
    },
  );
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "fixture-marker",
    fetcher as typeof fetch,
  );
  clients.push(client);
  const report = ref(commandTestReport());
  const scope = ref<string | undefined>(testScope);
  const host = defineComponent({
    setup() {
      const { route } = useHashRoute("connections");
      const target = computed(() => routeDetails(route.value));
      return () =>
        target.value.page === "jobs"
          ? h(JobsPage, {
              client,
              jobId: target.value.jobID,
            })
          : h(ConnectionsPage, { client });
    },
  });
  const mounted = mountCommandTest(host, {}, { report, scope });
  return {
    ...mounted,
    client,
    requests,
    report,
    posts: () => requests.filter((item) => item.method === "POST"),
  };
}

async function browse(item: ReturnType<typeof flow>) {
  await flushCommandUI();
  const sources = item.root.querySelector<HTMLElement>(
    '[data-reference-list="sources"]',
  )!;
  commandButton(sources, "查看来源范围").click();
  await flushCommandUI();
  commandButton(sources, "选择此来源的数据集").click();
  await flushCommandUI();
  const panel = sources.querySelector<HTMLElement>(
    "[data-source-data-browser]",
  )!;
  expect(panel).not.toBeNull();
  return { panel, sources };
}

async function choose(panel: HTMLElement) {
  const select = panel.querySelector<HTMLSelectElement>("select[multiple]")!;
  select.options[0]!.selected = true;
  select.dispatchEvent(new Event("change", { bubbles: true }));
  await flushCommandUI();
}

async function read(panel: HTMLElement) {
  commandButton(panel, "读取账户数据").click();
  await flushCommandUI();
}

async function confirm(root: HTMLElement) {
  const input = [...root.querySelectorAll<HTMLInputElement>("input")].find(
    (item) => item.type !== "checkbox",
  );
  expect(input).not.toBeUndefined();
  input!.value = "确认";
  input!.dispatchEvent(new Event("input"));
  await nextTick();
  commandButton(root, "确认创建任务 / Operation 回执").click();
}

describe("source summary to an explicit account task", () => {
  it("does not prepare while reading, carries only the successful same-source scope, and adopts the original job receipt", async () => {
    const item = flow();
    const { panel } = await browse(item);
    await read(panel);
    expect(panel.textContent).toContain("请显式选择至少一个同源数据集");
    expect(item.posts()).toHaveLength(0);
    await choose(panel);
    expect(item.posts()).toHaveLength(0);
    await read(panel);
    expect(panel.textContent).toContain("1,048,576 B");
    expect(item.posts()).toHaveLength(0);

    const actions = panel.querySelector<HTMLElement>(
      "[data-account-task-actions]",
    )!;
    expect(actions).not.toBeNull();
    expect(actions.textContent).toContain("aero-vault.usage");
    expect(actions.textContent).not.toContain(sourceReference.scope_id);
    expect(actions.textContent).not.toContain("owner");

    commandButton(actions, "准备同步").click();
    await vi.waitFor(() => expect(item.posts()).toHaveLength(1));
    expect(item.posts()[0]).toMatchObject({
      method: "POST",
      path: "/v1/command-intents",
    });
    await flushCommandUI();
    expect(item.root.textContent).toContain("服务端命令预览");

    await confirm(item.root);
    await vi.waitFor(() =>
      expect(window.location.hash).toBe(`#/jobs/${testReceiptID}`),
    );
    await flushCommandUI();
    expect(item.root.querySelector("[data-job-summary]")).not.toBeNull();
    expect(item.root.textContent).toContain("aero-vault.usage");
    expect(item.posts()).toHaveLength(2);
    expect(item.posts()[1]?.path).toBe(
      `/v1/command-intents/${testIntentID}/execute`,
    );
    expect(
      item.requests.some((request) => /run|reconcile/.test(request.path)),
    ).toBe(false);
    expect(
      item.requests.some((request) => request.path === "/v1/me/sync"),
    ).toBe(false);
    expect(
      item.requests.some((request) => request.path === "/v1/me/export"),
    ).toBe(false);
  });

  it("keeps the pending recovery entry after the read scope is cleared and only GETs the original key", async () => {
    const item = flow({ lostPrepare: true });
    const { panel } = await browse(item);
    await choose(panel);
    await read(panel);
    const actions = panel.querySelector<HTMLElement>(
      "[data-account-task-actions]",
    )!;
    commandButton(actions, "准备加密导出").click();
    await vi.waitFor(() =>
      expect(
        actions.querySelector("[data-account-task-pending]"),
      ).not.toBeNull(),
    );
    expect(item.posts()).toHaveLength(1);
    expect(item.posts()[0]?.body).toEqual({
      kind: "export",
      datasets: ["aero-vault.usage"],
    });
    const pointer = loadCommandPreviews(sessionStorage, testScope)[0]!;
    expect(pointer.idempotencyKey).toBe(item.posts()[0]?.key);

    commandButton(panel, "清除选择").click();
    await flushCommandUI();
    expect(actions.querySelector("[data-account-task-pending]")).not.toBeNull();
    expect(actions.textContent).toContain("查询原意图 / 回执");
    expect(commandButton(actions, "准备同步").disabled).toBe(true);
    expect(commandButton(actions, "准备加密导出").disabled).toBe(true);

    commandButton(actions, "查询原意图 / 回执").click();
    await vi.waitFor(() =>
      expect(
        item.requests.some(
          (request) => request.path === "/v1/command-intents/by-key",
        ),
      ).toBe(true),
    );
    await vi.waitFor(() =>
      expect(item.root.textContent).toContain("服务端命令预览"),
    );
    expect(item.posts()).toHaveLength(1);
    expect(item.root.textContent).toContain("aero-vault.usage");
    expect(
      item.requests.find(
        (request) => request.path === "/v1/command-intents/by-key",
      )?.key,
    ).toBe(pointer.idempotencyKey);
  });

  it("recovers an execute lost response by the original intent ID without preparing or executing again", async () => {
    const item = flow({ lostExecute: true });
    const { panel } = await browse(item);
    await choose(panel);
    await read(panel);
    const actions = panel.querySelector<HTMLElement>(
      "[data-account-task-actions]",
    )!;
    commandButton(actions, "准备同步").click();
    await vi.waitFor(() => expect(item.posts()).toHaveLength(1));
    await flushCommandUI();
    const pointer = loadCommandPreviews(sessionStorage, testScope)[0]!;
    expect(pointer.idempotencyKey).toBe(item.posts()[0]?.key);
    expect(pointer.intentID).toBe(testIntentID);
    expect(pointer.receiptID).toBeUndefined();

    await confirm(item.root);
    await vi.waitFor(() =>
      expect(item.root.textContent).toContain("无法连接 aero-id"),
    );
    expect(item.posts()).toHaveLength(2);
    expect(item.posts()[1]?.path).toBe(
      `/v1/command-intents/${testIntentID}/execute`,
    );

    commandButton(item.root, "仅查询原意图 / 回执").click();
    await vi.waitFor(() =>
      expect(window.location.hash).toBe(`#/jobs/${testReceiptID}`),
    );
    await flushCommandUI();
    expect(item.posts()).toHaveLength(2);
    expect(
      item.requests.filter(
        (request) =>
          request.method === "GET" &&
          request.path === `/v1/command-intents/${testIntentID}`,
      ),
    ).toHaveLength(1);
    expect(
      item.requests.some(
        (request) => request.path === "/v1/command-intents/by-key",
      ),
    ).toBe(false);
    expect(item.root.querySelector("[data-job-summary]")).not.toBeNull();
    expect(loadCommandPreviews(sessionStorage, testScope)).toHaveLength(0);
  });

  it("rechecks current actions after the source is disabled: no sync, while explicit local export stays available", async () => {
    const item = flow();
    const { panel } = await browse(item);
    await choose(panel);
    await read(panel);
    const actions = panel.querySelector<HTMLElement>(
      "[data-account-task-actions]",
    )!;
    item.report.value!.datasets[0]!.enabled = false;
    await flushCommandUI();
    expect(commandButton(actions, "准备同步").disabled).toBe(true);
    expect(commandButton(actions, "准备加密导出").disabled).toBe(false);
    expect(item.posts()).toHaveLength(0);

    commandButton(actions, "准备加密导出").click();
    await vi.waitFor(() => expect(item.posts()).toHaveLength(1));
    expect(item.posts()[0]?.body).toEqual({
      kind: "export",
      datasets: ["aero-vault.usage"],
    });
    await flushCommandUI();
    await confirm(item.root);
    await vi.waitFor(() =>
      expect(window.location.hash).toBe(`#/jobs/${testReceiptID}`),
    );
    await flushCommandUI();
    expect(item.root.querySelector("[data-job-summary]")).not.toBeNull();
    expect(item.posts()).toHaveLength(2);
    expect(item.posts()[0]?.body).toEqual({
      kind: "export",
      datasets: ["aero-vault.usage"],
    });
    expect(item.posts()[1]?.path).toBe(
      `/v1/command-intents/${testIntentID}/execute`,
    );
  });
});
