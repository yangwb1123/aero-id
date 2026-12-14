import { afterEach, describe, expect, it, vi } from "vitest";
import { ref } from "vue";
import type { AeroIdClient } from "../api/aeroId";
import type { CallbackSubscriptionDeliveryState } from "../api/callbackDeliveryControl";
import { AeroIdError } from "../api/transport";
import CallbackSubscriptionDeliveryControl from "./CallbackSubscriptionDeliveryControl.vue";
import {
  callbackSubscriptionID,
  callbackTestReport,
} from "./callbackTestFixtures";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  unmountCommandTests,
} from "./commandTestFixtures";

const roots: HTMLElement[] = [];
const current: CallbackSubscriptionDeliveryState = {
  subscription_id: callbackSubscriptionID,
  paused: false,
  revision: "1",
};

afterEach(() => {
  unmountCommandTests();
  roots.splice(0).forEach((root) => root.remove());
});

function mountControl() {
  const report = callbackTestReport();
  report.capabilities.push({
    name: "callback.subscription_delivery_control",
    registered: true,
    enabled: true,
    available: true,
    authorization: "allowed",
    authorization_scope: "global",
  });
  const getSubscriptionDeliveryState = vi.fn(async () => current);
  let resolve!: (state: CallbackSubscriptionDeliveryState) => void;
  let reject!: (error: Error) => void;
  const receipt = new Promise<CallbackSubscriptionDeliveryState>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  const updateSubscriptionDeliveryState = vi.fn(() => receipt);
  const client = {
    callbacks: {
      getSubscriptionDeliveryState,
      updateSubscriptionDeliveryState,
    },
  } as unknown as AeroIdClient;
  const { root } = mountCommandTest(
    CallbackSubscriptionDeliveryControl,
    { client, subscriptionId: callbackSubscriptionID, busy: false },
    { report: ref(report) },
  );
  document.body.append(root);
  roots.push(root);
  return {
    root,
    getSubscriptionDeliveryState,
    updateSubscriptionDeliveryState,
    resolve,
    reject,
  };
}

async function openDialog(root: HTMLElement): Promise<HTMLElement> {
  commandButton(root, "读取当前投递状态").click();
  await flushCommandUI();
  const toggle = commandButton(root, "暂停投递");
  toggle.focus();
  toggle.click();
  await flushCommandUI();
  const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
  await vi.waitFor(() =>
    expect(dialog.contains(document.activeElement)).toBe(true),
  );
  return dialog;
}

describe("focus after a Callback delivery control confirmation", () => {
  it.each([
    ["applied", "恢复投递"],
    ["conflict", "读取当前投递状态"],
  ] as const)(
    "restores keyboard focus after a %s outcome",
    async (outcome, nextAction) => {
      const control = mountControl();
      const dialog = await openDialog(control.root);
      const confirm = commandButton(dialog, "确认暂停投递");
      confirm.focus();
      confirm.click();
      await flushCommandUI();
      expect(control.updateSubscriptionDeliveryState).toHaveBeenCalledOnce();
      if (outcome === "applied") {
        control.resolve({ ...current, paused: true, revision: "2" });
      } else {
        control.reject(
          new AeroIdError(
            409,
            "callback.delivery_control_conflict",
            "fixture conflict",
          ),
        );
      }
      await vi.waitFor(() => {
        expect(dialog.isConnected).toBe(false);
        expect(document.activeElement).toBe(
          commandButton(control.root, nextAction),
        );
      });
      expect(control.getSubscriptionDeliveryState).toHaveBeenCalledOnce();
      expect(control.updateSubscriptionDeliveryState).toHaveBeenCalledOnce();
    },
  );

  it("restores the original toggle after Escape without sending a PATCH", async () => {
    const control = mountControl();
    const dialog = await openDialog(control.root);
    dialog.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
    );
    await vi.waitFor(() => {
      expect(dialog.isConnected).toBe(false);
      expect(document.activeElement).toBe(
        commandButton(control.root, "暂停投递"),
      );
    });
    expect(control.getSubscriptionDeliveryState).toHaveBeenCalledOnce();
    expect(control.updateSubscriptionDeliveryState).not.toHaveBeenCalled();
  });

  it("does not steal focus if another part of the page acquired it", async () => {
    const control = mountControl();
    const dialog = await openDialog(control.root);
    const confirm = commandButton(dialog, "确认暂停投递");
    confirm.focus();
    confirm.click();
    await flushCommandUI();
    const external = document.createElement("button");
    document.body.append(external);
    roots.push(external);
    external.focus();
    control.resolve({ ...current, paused: true, revision: "2" });
    await flushCommandUI();
    expect(dialog.isConnected).toBe(false);
    expect(document.activeElement).toBe(external);
  });
});
