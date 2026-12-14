import assert from "node:assert/strict";
import {
  callbackControlID,
  callbackControlPath,
  initialCallbackControlRevision,
} from "./callback-delivery-control-data.mjs";

export async function runCallbackDeliveryControlScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
}) {
  const panel = page.locator("[data-callback-delivery-control]");
  const state = (value) =>
    panel.locator(`[data-callback-delivery-control-status="${value}"]`);
  const read = panel.getByRole("button", {
    name: "读取当前投递状态",
    exact: true,
  });
  const toggleButton = (verb) =>
    panel.getByRole("button", { name: `${verb}投递`, exact: true });
  const controls = () =>
    requests.filter(({ path }) => path === callbackControlPath);
  let count = 0;

  async function load(name, keyboard = false) {
    const before = controls().length;
    setScenario(name);
    await page.goto(
      `${origin}/browser-fixtures/job-results.html?delivery-control-case=${name}#/callbacks`,
      { waitUntil: "networkidle" },
    );
    const row = page.getByRole("row").filter({ hasText: callbackControlID });
    const open = row.getByRole("button", {
      name: "查看此订阅投递",
      exact: true,
    });
    await open.waitFor();
    if (keyboard) {
      await open.focus();
      await page.keyboard.press("Enter");
    } else {
      await open.click();
    }
    assert.equal(
      controls().length,
      before,
      "opening a row must not read or change its state",
    );
    return before;
  }

  async function assertVisibleKeyboardFocus(button, label) {
    const handle = await button.elementHandle();
    try {
      await page.waitForFunction(
        (node) => document.activeElement === node,
        handle,
      );
      assert(
        await handle.evaluate((node) => {
          const style = getComputedStyle(node);
          const rect = node.getBoundingClientRect();
          return (
            node.matches(":focus-visible") &&
            !node.disabled &&
            style.visibility === "visible" &&
            style.outlineStyle !== "none" &&
            Number.parseFloat(style.outlineWidth) > 0 &&
            rect.left >= 0 &&
            rect.right <= window.innerWidth &&
            rect.top >= 0 &&
            rect.bottom <= window.innerHeight
          );
        }),
        `${label} must show its keyboard focus indicator inside the viewport`,
      );
    } finally {
      await handle.dispose();
    }
  }

  async function toggle(verb, revision) {
    const before = controls().length;
    await assertVisibleKeyboardFocus(toggleButton(verb), `${verb} trigger`);
    await page.keyboard.press("Enter");
    const dialog = page.getByRole("dialog", {
      name: `${verb}此订阅的投递`,
      exact: true,
    });
    await dialog.waitFor();
    assert.equal(
      controls().length,
      before,
      "opening confirmation sent a request",
    );
    const text = await dialog.innerText();
    assert(text.includes(callbackControlID) && text.includes(revision));
    assert(text.includes("队列中的事件会保留"));
    assert(text.includes("已经获准发送的投递仍可能完成"));
    await assertVisibleKeyboardFocus(
      dialog.getByRole("button", { name: "取消", exact: true }),
      "dialog initial focus",
    );
    await page.keyboard.press("Tab");
    await assertVisibleKeyboardFocus(
      dialog.getByRole("button", { name: `确认${verb}投递`, exact: true }),
      `${verb} confirmation`,
    );
    await page.keyboard.press("Enter");
    await dialog.waitFor({ state: "detached" });
  }

  await page.setViewportSize({ width: 390, height: 844 });
  const first = await load("callback-delivery-control-pause-resume", true);
  await read.waitFor();
  await read.focus();
  await page.keyboard.press("Enter");
  await state("active").waitFor();
  assert(
    (await state("active").innerText()).includes(
      initialCallbackControlRevision,
    ),
  );
  await toggleButton("暂停").focus();
  await toggle("暂停", initialCallbackControlRevision);
  await state("paused").waitFor();
  const pausedRevision = String(BigInt(initialCallbackControlRevision) + 1n);
  assert((await state("paused").innerText()).includes(pausedRevision));
  await toggle("恢复", pausedRevision);
  await state("active").waitFor();
  await assertVisibleKeyboardFocus(toggleButton("暂停"), "resume return");
  assert.deepEqual(
    controls()
      .slice(first)
      .map(({ method, query }) => [method, query]),
    [
      ["GET", ""],
      ["PATCH", ""],
      ["PATCH", ""],
    ],
  );
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  await checkpoint("callback-delivery-control-390px-explicit-pause-and-resume");
  count++;
  await page.setViewportSize({ width: 1440, height: 1100 });

  const conflict = await load("callback-delivery-control-conflict", true);
  await read.focus();
  await page.keyboard.press("Enter");
  await state("active").waitFor();
  await toggleButton("暂停").focus();
  await toggle("暂停", initialCallbackControlRevision);
  const error = panel.locator("[data-callback-delivery-control-error]");
  await error.waitFor();
  assert((await error.innerText()).includes("请重新读取此订阅的投递状态"));
  assert(
    !(await error.innerText()).includes("RAW-PAUSE-CONFLICT-MUST-NOT-RENDER"),
  );
  assert.equal(await state("active").count(), 0);
  assert.equal(await state("paused").count(), 0);
  assert.deepEqual(
    controls()
      .slice(conflict)
      .map(({ method }) => method),
    ["GET", "PATCH"],
  );
  await assertVisibleKeyboardFocus(read, "conflict reread return");
  await page.keyboard.press("Enter");
  await state("paused").waitFor();
  assert.deepEqual(
    controls()
      .slice(conflict)
      .map(({ method }) => method),
    ["GET", "PATCH", "GET"],
  );
  await checkpoint("callback-delivery-control-conflict-rereads-original-id");
  count++;

  for (const name of [
    "callback-delivery-control-denied",
    "callback-delivery-control-wrong-tenant",
  ]) {
    const before = await load(name);
    assert.equal(await panel.count(), 0);
    assert.equal(controls().length, before);
    await checkpoint(name);
    count++;
  }
  return count;
}
