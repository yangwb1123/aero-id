import { createApp, defineComponent, h, nextTick, ref } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import { accountScopeKey } from "../hooks/accountContext";
import { capabilityContextKey } from "../hooks/capabilityContext";
import type { AggregateView } from "../types";
import AccountDataPanel from "./AccountDataPanel.vue";
import {
  commandButton,
  commandTestReport,
  testAccountID,
  testOtherAccountID,
  testScope,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { irisCommandTestStubs } = await import("./commandTestFixtures");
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
              onChange: (event: Event) => {
                const input = event.target as HTMLSelectElement;
                emit(
                  "update:modelValue",
                  input.multiple
                    ? [...input.selectedOptions].map((item) => item.value)
                    : input.value,
                );
              },
            },
            props.items.map((item: { value: string; label: string }) =>
              h("option", { value: item.value }, item.label),
            ),
          ),
    }),
  };
});
const dataset = "aero-vault.tenants";
const datasets = [
  { name: "aero-vault.usage", source: "aero-vault", pii: false },
  { name: dataset, source: "aero-vault", pii: false },
  { name: "aero-im.workspaces", source: "aero-im", pii: false },
];
function view(accountID = testAccountID): AggregateView {
  return {
    account: {
      account_id: accountID,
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
        status: "fresh",
        version: 7,
        data: { items: [{ id: "source-tenant-only", status: "active" }] },
      },
    ],
  };
}
const cleanups: Array<() => void> = [];
afterEach(() => {
  cleanups.splice(0).forEach((fn) => fn());
  vi.restoreAllMocks();
});
function mount(options: { admin?: string; source?: string } = {}) {
  const target = ref(options.admin);
  const scope = ref(testScope);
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
  const reads: { url: URL; init?: RequestInit }[] = [];
  let held = false;
  const releases: Array<() => void> = [];
  const fetcher = vi.fn<typeof fetch>(async (input, init) => {
    const url = new URL(String(input));
    reads.push({ url, init });
    expect([
      "/v1/me/data",
      `/v1/admin/accounts/${testOtherAccountID}/data`,
    ]).toContain(url.pathname);
    const reply = Response.json({ data: view(target.value) });
    return held
      ? new Promise<Response>((resolve) => releases.push(() => resolve(reply)))
      : reply;
  });
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "fixture-only",
    fetcher,
  );
  const root = document.createElement("div");
  document.body.append(root);
  const app = createApp(
    defineComponent({
      setup: () => () =>
        h(AccountDataPanel, {
          client,
          datasets,
          adminAccountId: target.value,
          source: options.source,
        }),
    }),
  );
  app.provide(capabilityContextKey, () => report.value);
  app.provide(accountScopeKey, () => scope.value);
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
    scope,
    target,
    unmount,
    hold: () => {
      held = true;
    },
    release: async () => {
      releases.splice(0).forEach((fn) => fn());
      await nextTick();
    },
  };
}
async function select(root: HTMLElement, names: string[]) {
  const input = root.querySelector<HTMLSelectElement>("select[multiple]")!;
  for (const option of input.options)
    option.selected = names.includes(option.value);
  input.dispatchEvent(new Event("change", { bubbles: true }));
  await nextTick();
}
function card(root: HTMLElement) {
  return root.querySelector(`[data-resource-dataset="${dataset}"]`);
}
async function read(root: HTMLElement) {
  commandButton(root, "读取账户数据").click();
  await vi.waitFor(() =>
    expect(root.querySelector('[aria-label="本次读取范围"]')).not.toBeNull(),
  );
}
function onlyGets(test: ReturnType<typeof mount>) {
  for (const { url, init } of test.reads) {
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
    expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
    expect(url.searchParams.get("consistency")).toBe("eventual");
    expect(url.href).not.toContain("source-tenant-only");
  }
}

describe("Vault tenant submitted dataset scope and existing lifetime fences", () => {
  it("does not read on selection or show unselected tenants even if the response contains them", async () => {
    const test = mount();
    expect(test.reads).toHaveLength(0);
    await select(test.root, ["aero-vault.usage"]);
    expect(test.reads).toHaveLength(0);
    await read(test.root);
    expect(card(test.root)).toBeNull();
    expect(test.root.textContent).not.toContain("source-tenant-only");
    await select(test.root, [dataset]);
    expect(test.root.querySelector("[data-resource-dataset]")).toBeNull();
    expect(test.reads).toHaveLength(1);
    await read(test.root);
    expect(card(test.root)?.textContent).toContain("source-tenant-only");
    expect(test.root.querySelectorAll("[data-resource-dataset]")).toHaveLength(
      1,
    );
    expect(test.reads[1]!.url.searchParams.getAll("dataset")).toEqual([
      dataset,
    ]);
    onlyGets(test);
  });
  it.each([undefined, testOtherAccountID])(
    "preserves ordinary/admin blank-as-registry selection %s and does not borrow self denial",
    async (admin) => {
      const test = mount({ admin });
      if (admin) test.report.value.datasets[1]!.authorization = "denied";
      await read(test.root);
      expect(test.reads[0]!.url.searchParams.getAll("dataset")).toEqual([]);
      expect(card(test.root)?.textContent).toContain("source-tenant-only");
      expect(
        test.root.querySelector('[aria-label="本次读取范围"]')?.textContent,
      ).toContain("全部已注册数据集");
      if (admin) {
        expect(test.reads[0]!.url.pathname).toBe(
          `/v1/admin/accounts/${admin}/data`,
        );
        expect(card(test.root)?.textContent).toContain("本地读取资格：未知");
        expect(card(test.root)?.textContent).not.toContain(
          "本地读取资格：允许",
        );
      }
      onlyGets(test);
    },
  );
  it("requires nonempty explicit same-source selection and only GETs the submitted tenant dataset", async () => {
    const test = mount({ source: "aero-vault" });
    commandButton(test.root, "读取账户数据").click();
    await nextTick();
    expect(test.root.textContent).toContain("请显式选择至少一个同源数据集");
    expect(test.reads).toHaveLength(0);
    expect(
      [...test.root.querySelectorAll("option")].map((item) => item.value),
    ).toEqual(["aero-vault.usage", dataset]);
    test.report.value.datasets[1]!.enabled = false;
    await select(test.root, [dataset]);
    await read(test.root);
    expect(card(test.root)?.textContent).toContain("摘要连接未启用");
    expect(test.reads[0]!.url.searchParams.getAll("dataset")).toEqual([
      dataset,
    ]);
    onlyGets(test);
  });
  it.each(["unknown", "denied"] as const)(
    "does not offer tenant dataset with %s same-source qualification",
    async (authorization) => {
      const test = mount({ source: "aero-vault" });
      test.report.value.datasets[1]!.authorization = authorization;
      await nextTick();
      expect(
        [...test.root.querySelectorAll("option")].map((item) => item.value),
      ).toEqual(["aero-vault.usage"]);
      await select(test.root, [dataset]);
      commandButton(test.root, "读取账户数据").click();
      await nextTick();
      expect(test.reads).toHaveLength(0);
      expect(card(test.root)).toBeNull();
    },
  );
  it.each([
    "selection",
    "target",
    "unmount",
    "scope",
    "qualification",
  ] as const)(
    "cancels pending tenant GET and refuses late content after %s change",
    async (change) => {
      const test = mount(
        change === "scope" || change === "qualification"
          ? { source: "aero-vault" }
          : {},
      );
      test.hold();
      await select(test.root, [dataset]);
      commandButton(test.root, "读取账户数据").click();
      await vi.waitFor(() => expect(test.reads).toHaveLength(1));
      if (change === "selection") await select(test.root, ["aero-vault.usage"]);
      if (change === "target") test.target.value = testOtherAccountID;
      if (change === "unmount") test.unmount();
      if (change === "scope") test.scope.value = "changed-account-context";
      if (change === "qualification")
        test.report.value.datasets[1]!.authorization = "denied";
      await nextTick();
      expect(test.reads[0]!.init?.signal?.aborted).toBe(true);
      await test.release();
      await nextTick();
      expect(card(test.root)).toBeNull();
      expect(test.root.textContent).not.toContain("source-tenant-only");
      expect(test.reads).toHaveLength(1);
      onlyGets(test);
    },
  );
});
