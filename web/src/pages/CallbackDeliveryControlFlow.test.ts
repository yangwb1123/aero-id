import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import { AeroIdClient } from "../api/aeroId";
import type { CapabilityReport, JsonRecord } from "../types";
import {
  callbackOtherSubscriptionID,
  callbackSubscriptionID,
  callbackTestReport,
} from "../components/callbackTestFixtures";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testOtherAccountID,
  testScope,
  unmountCommandTests,
} from "../components/commandTestFixtures";
import CallbacksPage from "./CallbacksPage.vue";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("../components/commandTestFixtures")).irisCommandTestStubs(),
);
beforeEach(() => sessionStorage.clear());
afterEach(unmountCommandTests);

const control = "[data-callback-delivery-control]";
const status = "[data-callback-delivery-control-status]";
const error = "[data-callback-delivery-control-error]";
const listPath = "/v1/admin/callback-subscriptions";
const feature = "callback.subscription_delivery_control";
const revision = "9007199254740993";
const sensitiveText = "private-response-field";

function reportWithControl(
  patch?: Partial<CapabilityReport["capabilities"][number]>,
) {
  const report = callbackTestReport();
  report.capabilities.push({
    name: feature,
    registered: true,
    enabled: true,
    available: true,
    authorization: "allowed",
    authorization_scope: "global",
    ...patch,
  });
  return report;
}

function stateResponse(
  subscription_id: string,
  paused = false,
  current = revision,
) {
  return Response.json({
    data: { subscription_id, paused, revision: current },
  });
}

function mountPage(row: JsonRecord = {}) {
  const requests: Array<{
    method?: string;
    path: string;
    body?: unknown;
    signal?: AbortSignal | null;
  }> = [];
  const read = vi.fn(async (id: string) => stateResponse(id));
  const write = vi.fn(
    async (id: string, body: { paused: boolean; expected_revision: string }) =>
      stateResponse(
        id,
        body.paused,
        String(BigInt(body.expected_revision) + 1n),
      ),
  );
  const fetcher: typeof fetch = async (input, init) => {
    const url = new URL(String(input));
    const { method, body: rawBody, signal } = init ?? {};
    const body = rawBody ? JSON.parse(String(rawBody)) : undefined;
    requests.push({ method, path: url.pathname, body, signal });
    if (url.pathname === listPath && method === "GET") {
      const subscriptions = [
        callbackSubscriptionID,
        callbackOtherSubscriptionID,
      ].map((id, index) => ({
        id,
        tenant_id: "tenant-a",
        owner_uid: "fixture-owner",
        endpoint: `https://callback.example/events-${index}`,
        ...(index === 0 ? row : {}),
      }));
      return Response.json({ data: { subscriptions } });
    }
    if (url.pathname.endsWith("/deliveries") && method === "GET") {
      const subscription_id = url.pathname.split("/").at(-2);
      return Response.json({
        data: { subscription_id, deliveries: [], next_cursor: "" },
      });
    }
    if (url.pathname.endsWith("/delivery-state")) {
      const id = url.pathname.split("/").at(-2)!;
      if (method === "GET") return read(id);
      if (method === "PATCH") return write(id, body);
    }
    throw new Error("unexpected Callback fixture request");
  };
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "callback-fixture-marker",
    fetcher,
  );
  const view = mountCommandTest(
    CallbacksPage,
    { client },
    {
      report: ref<CapabilityReport | undefined>(reportWithControl()),
    },
  );
  return { ...view, requests, read, write };
}

async function select(root: HTMLElement, row = 0): Promise<void> {
  const buttons = [...root.querySelectorAll("button")].filter(
    (item) => item.textContent?.trim() === "查看此订阅投递",
  );
  buttons[row].click();
  await flushCommandUI();
}

async function readSelected(root: HTMLElement): Promise<HTMLElement> {
  const panel = root.querySelector<HTMLElement>(control)!;
  commandButton(panel, "读取当前投递状态").click();
  await flushCommandUI();
  return panel;
}

describe("per-subscription delivery control from an owned list row", () => {
  it("keeps history and requires a fresh observation and explicit confirmation for pause and resume", async () => {
    const view = mountPage();
    await flushCommandUI();
    expect(view.root.querySelector(control)).toBeNull();
    await select(view.root);
    expect(view.read).not.toHaveBeenCalled();
    expect(view.write).not.toHaveBeenCalled();
    expect(view.root.textContent).toContain("仅刷新投递列表");
    const panel = await readSelected(view.root);
    expect(panel.textContent).toContain("已经获准发送的投递仍可能完成");
    expect(
      panel.querySelector('[data-callback-delivery-control-status="active"]')
        ?.textContent,
    ).toContain(revision);
    commandButton(panel, "暂停投递").click();
    await flushCommandUI();
    expect(view.write).not.toHaveBeenCalled();
    commandButton(panel, "取消").click();
    await flushCommandUI();
    expect(view.write).not.toHaveBeenCalled();

    commandButton(panel, "暂停投递").click();
    await flushCommandUI();
    const confirm = commandButton(panel, "确认暂停投递");
    confirm.click();
    confirm.click();
    await flushCommandUI();
    expect(view.write).toHaveBeenCalledExactlyOnceWith(callbackSubscriptionID, {
      paused: true,
      expected_revision: revision,
    });
    expect(
      panel.querySelector('[data-callback-delivery-control-status="paused"]')
        ?.textContent,
    ).toContain("9007199254740994");
    commandButton(panel, "恢复投递").click();
    await flushCommandUI();
    commandButton(panel, "确认恢复投递").click();
    await flushCommandUI();
    expect(view.write).toHaveBeenLastCalledWith(callbackSubscriptionID, {
      paused: false,
      expected_revision: "9007199254740994",
    });
    expect(
      panel.querySelector('[data-callback-delivery-control-status="active"]')
        ?.textContent,
    ).toContain("9007199254740995");
    expect(view.read).toHaveBeenCalledExactlyOnceWith(callbackSubscriptionID);
    expect(
      view.requests
        .filter(({ method }) => method !== "GET")
        .map(({ method, path }) => ({ method, path })),
    ).toEqual([
      {
        method: "PATCH",
        path: `${listPath}/${callbackSubscriptionID}/delivery-state`,
      },
      {
        method: "PATCH",
        path: `${listPath}/${callbackSubscriptionID}/delivery-state`,
      },
    ]);
    expect(view.root.textContent).toContain("仅刷新投递列表");
  });

  it.each([
    [409, "callback.delivery_control_conflict", "投递状态版本已变化"],
    [503, "callback.delivery_control_failed", "更新结果尚未确认"],
    [200, "response.invalid", "更新结果尚未确认"],
  ] as const)(
    "requires a same-ID read after PATCH %s and never retries automatically",
    async (code, errorCode, message) => {
      const view = mountPage();
      view.write.mockResolvedValueOnce(
        Response.json(
          { error: { code: errorCode, message: sensitiveText } },
          { status: code },
        ),
      );
      await flushCommandUI();
      await select(view.root);
      const panel = await readSelected(view.root);
      commandButton(panel, "暂停投递").click();
      await flushCommandUI();
      commandButton(panel, "确认暂停投递").click();
      await flushCommandUI();
      expect(panel.querySelector(error)?.textContent).toContain(message);
      expect(panel.textContent).not.toContain(sensitiveText);
      expect(panel.querySelector(status)).toBeNull();
      expect(panel.textContent).not.toContain("暂停投递");
      expect(view.read).toHaveBeenCalledTimes(1);
      expect(view.write).toHaveBeenCalledTimes(1);
      view.read.mockResolvedValueOnce(
        stateResponse(callbackSubscriptionID, true, "9007199254740997"),
      );
      await readSelected(view.root);
      expect(view.read.mock.calls).toEqual([
        [callbackSubscriptionID],
        [callbackSubscriptionID],
      ]);
      expect(commandButton(panel, "恢复投递").disabled).toBe(false);
      expect(view.write).toHaveBeenCalledTimes(1);
    },
  );

  it("keeps a failed or substituted read from enabling a write", async () => {
    const view = mountPage();
    view.read.mockResolvedValueOnce(stateResponse(callbackOtherSubscriptionID));
    await flushCommandUI();
    await select(view.root);
    const panel = await readSelected(view.root);
    expect(panel.querySelector(error)?.textContent).toContain("无法读取此订阅");
    expect(panel.querySelector(status)).toBeNull();
    expect(view.read).toHaveBeenCalledOnce();
    expect(view.write).not.toHaveBeenCalled();
    await readSelected(view.root);
    expect(commandButton(panel, "暂停投递").disabled).toBe(false);
  });

  it.each([
    { tenant_id: "wrong-tenant" },
    { owner_uid: "" },
    { subscription_id: callbackOtherSubscriptionID },
    { id: callbackSubscriptionID.toUpperCase() },
  ])(
    "offers control only for a canonical subscription row from the current scope %j",
    async (row) => {
      const view = mountPage(row);
      await flushCommandUI();
      await select(view.root);
      expect(view.root.querySelector(control)).toBeNull();
      expect(view.read).not.toHaveBeenCalled();
    },
  );

  it("disregards a late read after choosing a different subscription", async () => {
    const view = mountPage();
    let finish!: (response: Response) => void;
    view.read.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    await flushCommandUI();
    await select(view.root);
    await readSelected(view.root);
    const signal = view.requests.find(({ path }) =>
      path.endsWith("/delivery-state"),
    )?.signal;
    expect(signal?.aborted).toBe(false);
    await select(view.root, 1);
    expect(signal?.aborted).toBe(true);
    finish(stateResponse(callbackSubscriptionID, true));
    await flushCommandUI();
    expect(view.root.querySelector(control)?.textContent).toContain(
      callbackOtherSubscriptionID,
    );
    expect(view.root.querySelector(status)).toBeNull();
    expect(view.read).toHaveBeenCalledOnce();
    await readSelected(view.root);
    expect(view.read).toHaveBeenLastCalledWith(callbackOtherSubscriptionID);
  });

  it("clears confirmation and aborts a late PATCH on loss of the matching global capability", async () => {
    const view = mountPage();
    await flushCommandUI();
    await select(view.root);
    const panel = await readSelected(view.root);
    commandButton(panel, "暂停投递").click();
    await flushCommandUI();
    view.report.value = reportWithControl({ authorization_scope: "self" });
    await flushCommandUI();
    expect(view.root.querySelector(control)).toBeNull();
    expect(view.write).not.toHaveBeenCalled();
    view.report.value = reportWithControl();
    await flushCommandUI();
    expect(view.root.querySelector(status)).toBeNull();
    const current = await readSelected(view.root);
    let finish!: (response: Response) => void;
    view.write.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    );
    commandButton(current, "暂停投递").click();
    await flushCommandUI();
    commandButton(current, "确认暂停投递").click();
    await flushCommandUI();
    const signal = view.requests.find(
      ({ method }) => method === "PATCH",
    )?.signal;
    expect(signal?.aborted).toBe(false);
    view.report.value = undefined;
    expect(signal?.aborted).toBe(true);
    finish(stateResponse(callbackSubscriptionID, true, "9007199254740994"));
    view.report.value = reportWithControl();
    await flushCommandUI();
    expect(view.root.querySelector(status)).toBeNull();
    expect(view.root.textContent).not.toContain("确认恢复投递");
    expect(view.write).toHaveBeenCalledOnce();
    expect(view.read).toHaveBeenCalledTimes(2);
  });

  it("never adopts rows from a previous account's selection in the same tenant", async () => {
    const view = mountPage();
    await flushCommandUI();
    await select(view.root);
    await readSelected(view.root);
    view.scope.value = testScope.replace(testAccountID, testOtherAccountID);
    view.report.value = {
      ...reportWithControl(),
      account_id: testOtherAccountID,
    };
    await flushCommandUI();
    expect(view.root.querySelector(control)).toBeNull();
    await select(view.root);
    expect(view.root.querySelector(control)).toBeNull();
    expect(view.read).toHaveBeenCalledOnce();
    expect(view.write).not.toHaveBeenCalled();
  });
});
