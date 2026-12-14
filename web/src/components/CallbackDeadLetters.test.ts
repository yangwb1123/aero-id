import { afterEach, describe, expect, it, vi } from "vitest";
import { defineComponent, h, ref } from "vue";
import type { AeroIdClient } from "../api/aeroId";
import type { CallbackDelivery } from "../api/callbackDelivery";
import type { CapabilityReport, PageData } from "../types";
import CallbackDeadLetters from "./CallbackDeadLetters.vue";
import {
  commandButton,
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);

afterEach(unmountCommandTests);

const now = "2026-12-09T14:00:00Z";
const delivery: CallbackDelivery = {
  id: "01900000-0000-7000-8000-000000000005",
  subscription_id: "01900000-0000-7000-8000-000000000004",
  event_id: "01900000-0000-7000-8000-000000000003",
  tenant_id: "tenant-a",
  status: "dead_letter",
  attempt: 3,
  revision: 5,
  lease_generation: 2,
  next_attempt_at: now,
  created_at: now,
  updated_at: now,
  action: "operation.completed",
  status_code: 503,
  error_code: "callback.delivery_failed",
};

function fixture(initialPage?: Promise<PageData<CallbackDelivery>>) {
  const base = commandTestReport();
  const report = ref<CapabilityReport | undefined>({
    ...base,
    capabilities: [
      ...base.capabilities,
      ...["callback.read", "callback.manage"].map((name) => ({
        name,
        registered: true,
        enabled: true,
        available: true,
        authorization: "allowed" as const,
        authorization_scope: "global" as const,
      })),
    ],
  });
  const detailRevision = ref(0);
  const list = vi.fn(
    async (
      _tenantID: string,
      _options?: { cursor?: string; signal?: AbortSignal },
    ): Promise<PageData<CallbackDelivery>> => ({ items: [delivery] }),
  );
  if (initialPage) list.mockReturnValueOnce(initialPage);
  const get = vi.fn(
    async (
      _subscriptionID: string,
      _deliveryID: string,
      _signal?: AbortSignal,
    ) => delivery,
  );
  const replay = vi.fn();
  const client = {
    callbacks: { listDeadLetters: list, getDelivery: get },
  } as unknown as AeroIdClient;
  const Harness = defineComponent({
    setup: () => () =>
      h(CallbackDeadLetters, {
        client,
        busy: false,
        detailRevision: detailRevision.value,
        onReplay: replay,
      }),
  });
  const mounted = mountCommandTest(Harness, {}, { report });
  return { ...mounted, detailRevision, list, get, replay };
}

describe("Callback dead letter reads", () => {
  it("opens the exact original delivery, then awaits an explicit list refresh after replay", async () => {
    const { root, detailRevision, list, get, replay } = fixture();
    const current = { ...delivery, revision: 7 };
    get.mockResolvedValueOnce(current);
    await flushCommandUI();
    expect(list).toHaveBeenCalledExactlyOnceWith(
      delivery.tenant_id,
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    );
    expect(get).not.toHaveBeenCalled();

    commandButton(root, "查看死信投递详情").click();
    await flushCommandUI();
    expect(get).toHaveBeenCalledExactlyOnceWith(
      delivery.subscription_id,
      delivery.id,
      expect.any(AbortSignal),
    );
    expect(replay).not.toHaveBeenCalled();
    commandButton(root, "确认此失败投递的重放意图").click();
    expect(replay).toHaveBeenCalledExactlyOnceWith(current);
    detailRevision.value += 1;
    await flushCommandUI();
    expect(root.textContent).not.toContain("确认此失败投递的重放意图");
    expect(list).toHaveBeenCalledTimes(1);

    commandButton(root, "刷新死信投递列表").click();
    await flushCommandUI();
    expect(list).toHaveBeenCalledTimes(2);
    expect(get).toHaveBeenCalledTimes(1);
  });

  it("blocks replay when the latest read carries a different original event", async () => {
    const { root, get, replay } = fixture();
    get.mockResolvedValueOnce({
      ...delivery,
      event_id: "01900000-0000-7000-8000-000000000002",
    });
    await flushCommandUI();
    commandButton(root, "查看死信投递详情").click();
    await flushCommandUI();
    commandButton(root, "确认此失败投递的重放意图").click();
    expect(replay).not.toHaveBeenCalled();
  });

  it("aborts a page on lost capability and discards its late records", async () => {
    let resolve!: (page: PageData<CallbackDelivery>) => void;
    const pending = new Promise<PageData<CallbackDelivery>>((done) => {
      resolve = done;
    });
    const { root, report, list } = fixture(pending);
    await flushCommandUI();
    report.value = undefined;
    expect(list.mock.calls[0][1]?.signal?.aborted).toBe(true);
    resolve({ items: [delivery] });
    await flushCommandUI();
    expect(root.textContent).not.toContain(delivery.id);
    expect(list).toHaveBeenCalledTimes(1);
  });
});
