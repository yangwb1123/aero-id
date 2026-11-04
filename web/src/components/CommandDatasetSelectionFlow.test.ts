import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApp, h, ref } from "vue";
import type { AeroIdClient } from "../api/aeroId";
import AdminAccountActions from "./AdminAccountActions.vue";
import CommandDatasetSelection from "./CommandDatasetSelection.vue";
import JobsPage from "../pages/JobsPage.vue";
import {
  commandButton,
  commandTestClient,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testDatasets,
  testOtherAccountID,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);
vi.mock("../components/PagedRecordTable.vue", () => ({
  default: { template: "<div>任务列表</div>" },
}));
vi.mock("../components/JobDetails.vue", () => ({
  default: { props: ["jobId"], template: "<div>原任务 {{ jobId }}</div>" },
}));
beforeEach(() => sessionStorage.clear());
afterEach(unmountCommandTests);

function group(root: HTMLElement, source: string): HTMLElement {
  const element = root.querySelector<HTMLElement>(
    `[data-dataset-group="${source}"]`,
  );
  if (!element) throw new Error(`missing dataset group: ${source}`);
  return element;
}
function groupAction(
  root: HTMLElement,
  source: string,
  action: "select" | "clear",
): HTMLButtonElement {
  const button = group(root, source).querySelector<HTMLButtonElement>(
    `[data-dataset-group-action="${action}"]`,
  );
  if (!button) throw new Error(`missing ${action} action for ${source}`);
  return button;
}
function checkedNames(root: HTMLElement): string[] {
  return [...root.querySelectorAll<HTMLInputElement>("[data-dataset-name]")]
    .filter((element) => element.querySelector("input")?.checked)
    .map((element) => element.dataset.datasetName ?? "");
}

describe("explicit task scope selection through the original jobs flow", () => {
  it("starts empty, groups business names with registry IDs, and only previews after an explicit action", async () => {
    sessionStorage.clear();
    const client = commandTestClient();
    const item = mountCommandTest(JobsPage, {
      client: client as unknown as AeroIdClient,
    });
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual([]);
    expect(commandButton(item.root, "创建加密导出").disabled).toBe(true);
    expect(item.root.textContent).toContain("Aero Vault");
    expect(item.root.textContent).toContain("aero-vault");
    expect(item.root.textContent).toContain("Vault 用量");
    expect(item.root.textContent).toContain("aero-vault.usage");
    expect(item.root.textContent).toContain("IM 工作空间");
    expect(item.root.textContent).toContain("aero-im.workspaces");
    expect(client.commands.prepare).not.toHaveBeenCalled();

    groupAction(item.root, "aero-vault", "select").click();
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual(["aero-vault.usage"]);
    groupAction(item.root, "aero-im", "select").click();
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual([
      "aero-vault.usage",
      "aero-im.workspaces",
    ]);
    groupAction(item.root, "aero-vault", "clear").click();
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual(["aero-im.workspaces"]);
    expect(client.commands.prepare).not.toHaveBeenCalled();

    commandButton(item.root, "创建加密导出").click();
    await vi.waitFor(() =>
      expect(client.commands.prepare).toHaveBeenCalledWith(
        { kind: "export", datasets: ["aero-im.workspaces"] },
        expect.any(String),
        testAccountID,
      ),
    );
    expect(client.commands.execute).not.toHaveBeenCalled();
    expect(client.createExportJob).not.toHaveBeenCalled();
    expect(client.createSyncJob).not.toHaveBeenCalled();
  });

  it("keeps disabled selections readable and inert without emitting or dropping state", async () => {
    const selected = ref<string[]>(["aero-vault.usage"]);
    const disabled = ref(true);
    const changes: string[][] = [];
    const root = document.createElement("div");
    const app = createApp({
      setup: () => () =>
        h(CommandDatasetSelection, {
          datasets: testDatasets,
          selected: selected.value,
          disabled: disabled.value,
          onChange: (value: string[]) => {
            changes.push(value);
            selected.value = value;
          },
        }),
    });
    app.mount(root);
    try {
      await flushCommandUI();
      expect(checkedNames(root)).toEqual(["aero-vault.usage"]);
      expect(groupAction(root, "aero-vault", "clear").disabled).toBe(true);
      expect(
        root.querySelector<HTMLInputElement>(
          '[data-dataset-name="aero-vault.usage"] input',
        )!.disabled,
      ).toBe(true);
      groupAction(root, "aero-im", "select").click();
      root
        .querySelector<HTMLInputElement>(
          '[data-dataset-name="aero-vault.usage"] input',
        )!
        .click();
      await flushCommandUI();
      expect(changes).toEqual([]);
      expect(checkedNames(root)).toEqual(["aero-vault.usage"]);
      disabled.value = false;
      await flushCommandUI();
      groupAction(root, "aero-vault", "clear").click();
      await flushCommandUI();
      expect(changes).toEqual([[]]);
      expect(checkedNames(root)).toEqual([]);
    } finally {
      app.unmount();
    }
  });

  it("keeps the administrator's original target while selecting only a business group", async () => {
    sessionStorage.clear();
    const client = commandTestClient();
    const item = mountCommandTest(AdminAccountActions, {
      client: client as unknown as AeroIdClient,
      accountID: testOtherAccountID,
      datasets: testDatasets,
    });
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual([]);
    groupAction(item.root, "snaplink", "select").click();
    await flushCommandUI();
    expect(checkedNames(item.root)).toEqual(["snaplink.identity"]);
    expect(group(item.root, "snaplink").textContent).toContain("Snaplink 身份");
    expect(group(item.root, "snaplink").textContent).toContain(
      "snaplink.identity",
    );
    commandButton(item.root, "预览账户擦除").click();
    await vi.waitFor(() =>
      expect(client.commands.prepare).toHaveBeenCalledWith(
        { kind: "erase", datasets: ["snaplink.identity"] },
        expect.any(String),
        testOtherAccountID,
      ),
    );
    expect(client.commands.prepare).not.toHaveBeenCalledWith(
      expect.anything(),
      expect.any(String),
      testAccountID,
    );
  });
});
