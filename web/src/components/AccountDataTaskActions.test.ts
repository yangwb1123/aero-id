import { defineComponent, h, ref } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AeroIdClient } from "../api/aeroId";
import AccountDataTaskActions from "./AccountDataTaskActions.vue";
import {
  commandMetadataSignature,
  commandPlanSignature,
  loadCommandPreviews,
  saveCommandPreviews,
} from "./commandPreviewStorage";
import {
  commandButton,
  commandTestClient,
  commandTestIntent,
  commandTestReport,
  executedTestIntent,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testIntentID,
  testReceiptID,
  testScope,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);

beforeEach(() => {
  sessionStorage.clear();
  window.history.replaceState(null, "", "/");
});

afterEach(() => {
  unmountCommandTests();
  vi.restoreAllMocks();
});

function mount(datasets = ["aero-vault.usage"]) {
  const client = commandTestClient();
  const scope = ref<string[]>(datasets);
  const report = ref(commandTestReport());
  const host = defineComponent({
    setup: () => () =>
      h(AccountDataTaskActions, {
        client: client as unknown as AeroIdClient,
        source: "aero-vault",
        datasets: scope.value,
      }),
  });
  const mounted = mountCommandTest(host, {}, { report });
  return { ...mounted, client, datasets: scope };
}

function actionButton(root: HTMLElement, label: string): HTMLButtonElement {
  return commandButton(root, label);
}

describe("source-scoped account task preparation", () => {
  it("only prepares the exact successful same-source scope after an explicit click", async () => {
    const item = mount();
    await flushCommandUI();

    expect(item.client.commands.prepare).not.toHaveBeenCalled();
    expect(item.root.querySelector("[data-account-task-scope]")).not.toBeNull();
    expect(
      item.root.querySelector("[data-account-task-scope]")?.textContent,
    ).toContain("aero-vault.usage");
    expect(actionButton(item.root, "准备同步").disabled).toBe(false);
    expect(item.client.commands.execute).not.toHaveBeenCalled();
    expect(item.client.runOperation).not.toHaveBeenCalled();

    actionButton(item.root, "准备同步").click();
    await vi.waitFor(() =>
      expect(item.client.commands.prepare).toHaveBeenCalledOnce(),
    );
    expect(item.client.commands.prepare.mock.calls[0]?.[0]).toEqual({
      kind: "sync",
      datasets: ["aero-vault.usage"],
    });
    expect(item.client.commands.prepare.mock.calls[0]?.[1]).toMatch(
      /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/,
    );
    expect(item.client.commands.execute).not.toHaveBeenCalled();
    await flushCommandUI();
    expect(item.root.textContent).toContain("服务端命令预览");
  });

  it("rejects empty or cross-source scope without sending a preview", async () => {
    for (const datasets of [
      [],
      ["aero-im.workspaces"],
      ["aero-vault.usage", "aero-vault.usage"],
    ]) {
      const item = mount(datasets);
      await flushCommandUI();
      expect(
        actionButton(item.root, "准备同步").disabled,
        datasets.join(",") || "empty",
      ).toBe(true);
      expect(
        actionButton(item.root, "准备加密导出").disabled,
        datasets.join(",") || "empty",
      ).toBe(true);
      actionButton(item.root, "准备同步").click();
      actionButton(item.root, "准备加密导出").click();
      await flushCommandUI();
      expect(item.client.commands.prepare).not.toHaveBeenCalled();
      expect(item.root.textContent).toMatch(/范围|读取/);
      unmountCommandTests();
    }
  });

  it("blocks new sync after the source is disabled but keeps projection export available", async () => {
    const item = mount();
    item.report.value!.datasets[0]!.enabled = false;
    await flushCommandUI();

    expect(actionButton(item.root, "准备同步").disabled).toBe(true);
    expect(actionButton(item.root, "准备加密导出").disabled).toBe(false);
    expect(item.root.textContent).toContain("未启用");
    expect(item.client.commands.prepare).not.toHaveBeenCalled();

    actionButton(item.root, "准备加密导出").click();
    await vi.waitFor(() =>
      expect(item.client.commands.prepare).toHaveBeenCalledOnce(),
    );
    expect(item.client.commands.prepare.mock.calls[0]?.[0]).toEqual({
      kind: "export",
      datasets: ["aero-vault.usage"],
    });
  });

  it("keeps the original pending recovery entry when the read scope is cleared, then only GETs the original key", async () => {
    const item = mount();
    item.client.commands.prepare.mockRejectedValueOnce(
      new Error("lost prepare response"),
    );
    await flushCommandUI();
    actionButton(item.root, "准备加密导出").click();
    await vi.waitFor(() =>
      expect(item.client.commands.prepare).toHaveBeenCalledOnce(),
    );
    await flushCommandUI();

    const stored = loadCommandPreviews(sessionStorage, testScope);
    expect(stored).toHaveLength(1);
    const originalKey = stored[0]!.idempotencyKey;
    expect(
      item.root.querySelector("[data-account-task-pending]"),
    ).not.toBeNull();
    expect(item.root.textContent).toContain("查询原意图 / 回执");

    item.datasets.value = [];
    await flushCommandUI();
    expect(
      item.root.querySelector("[data-account-task-pending]"),
    ).not.toBeNull();
    expect(actionButton(item.root, "准备同步").disabled).toBe(true);
    expect(actionButton(item.root, "准备加密导出").disabled).toBe(true);

    const original = commandTestIntent({
      kind: "export",
      datasets: ["aero-vault.usage"],
    });
    item.client.commands.findByKey.mockResolvedValue(original);
    actionButton(item.root, "查询原意图 / 回执").click();
    await vi.waitFor(() =>
      expect(item.client.commands.findByKey).toHaveBeenCalledWith(
        originalKey,
        expect.any(AbortSignal),
      ),
    );
    await vi.waitFor(() =>
      expect(item.root.textContent).toContain("服务端命令预览"),
    );
    expect(item.client.commands.prepare).toHaveBeenCalledOnce();
    expect(item.root.textContent).toContain("aero-vault.usage");
  });

  it("recovers an execute-ambiguous original intent by ID only and adopts its receipt", async () => {
    const intent = commandTestIntent({
      kind: "sync",
      datasets: ["aero-vault.usage"],
    });
    saveCommandPreviews(sessionStorage, testScope, [
      {
        channel: "account-jobs",
        accountID: testAccountID,
        kind: "sync",
        signature: await commandPlanSignature(testAccountID, intent.plan),
        idempotencyKey: crypto.randomUUID(),
        intentID: testIntentID,
        metadataSignature: await commandMetadataSignature(intent),
      },
    ]);
    const item = mount();
    item.client.commands.get.mockResolvedValue(executedTestIntent(intent));
    await flushCommandUI();
    expect(
      item.root.querySelector("[data-account-task-pending]"),
    ).not.toBeNull();
    expect(item.root.textContent).toContain("aero-vault.usage");

    actionButton(item.root, "查询原意图 / 回执").click();
    await vi.waitFor(() =>
      expect(item.client.commands.get).toHaveBeenCalledWith(
        testIntentID,
        expect.any(AbortSignal),
      ),
    );
    await vi.waitFor(() =>
      expect(window.location.hash).toBe(`#/jobs/${testReceiptID}`),
    );
    expect(item.client.commands.findByKey).not.toHaveBeenCalled();
    expect(item.client.commands.prepare).not.toHaveBeenCalled();
    expect(item.client.commands.execute).not.toHaveBeenCalled();
    expect(loadCommandPreviews(sessionStorage, testScope)).toHaveLength(0);
  });

  it("pauses new preparation when the current account/capability context is unavailable", async () => {
    const item = mount();
    await flushCommandUI();
    item.report.value = undefined;
    await flushCommandUI();
    actionButton(item.root, "准备同步").click();
    actionButton(item.root, "准备加密导出").click();
    await flushCommandUI();
    expect(item.client.commands.prepare).not.toHaveBeenCalled();
    expect(actionButton(item.root, "准备同步").disabled).toBe(true);
    expect(actionButton(item.root, "准备加密导出").disabled).toBe(true);
  });
});
