import assert from "node:assert/strict";
import {
  deadLetterA,
  deadLetterB,
  deadLetterBPath,
} from "./callback-dead-letters-data.mjs";

export async function runCallbackDeadLettersScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
}) {
  const fixture = `${origin}/browser-fixtures/job-results.html`;
  const queue = () => page.locator("[data-callback-dead-letters]");
  const openQueue = () =>
    page.getByRole("button", { name: "查看跨订阅失败投递", exact: true });
  const replay = () =>
    page.getByRole("button", {
      name: "确认此失败投递的重放意图（服务端 CAS 预览）",
      exact: true,
    });
  const readPath = "/v1/admin/callback-deliveries/dead-letters";
  let count = 0;

  async function check(name) {
    assert(
      requests
        .filter(({ scenario }) => scenario.startsWith("callback-dead-letters-"))
        .every(({ method }) => method === "GET"),
    );
    await checkpoint(name);
    count++;
  }

  async function load(scenario, keyboard = false) {
    const before = requests.length;
    setScenario(scenario);
    await page.goto(`${fixture}?callback-case=${scenario}#/callbacks`, {
      waitUntil: "networkidle",
    });
    await openQueue().waitFor();
    assert.deepEqual(
      requests.slice(before).map(({ path }) => path),
      ["/v1/me/capabilities", "/v1/admin/callback-subscriptions"],
    );
    if (keyboard) {
      await openQueue().focus();
      await openQueue().press("Enter");
    } else {
      await openQueue().click();
    }
    await queue().waitFor();
  }

  async function selectSecond() {
    await queue().getByText(deadLetterA, { exact: true }).waitFor();
    const row = queue().getByRole("row").filter({ hasText: deadLetterB });
    const before = requests.length;
    await row
      .getByRole("button", { name: "查看死信投递详情", exact: true })
      .click();
    await replay().waitFor();
    await page
      .getByRole("columnheader", {
        name: "本地 CAS 版本（非因果水位）",
        exact: true,
      })
      .waitFor();
    assert.deepEqual(
      requests.slice(before).map(({ path }) => path),
      [deadLetterBPath],
    );
  }

  await load("callback-dead-letters-subscriptions-unavailable");
  await selectSecond();
  assert(await replay().isEnabled());
  assert(await page.getByText("受控订阅读取故障", { exact: true }).isVisible());
  await check(
    "callback-dead-letters-has-independent-read-and-exact-original-detail",
  );

  await load("callback-dead-letters-unavailable");
  await queue()
    .getByText("无法读取死信投递。请显式重试。", { exact: true })
    .waitFor();
  assert.equal(
    await queue().getByText("当前没有可见的死信投递", { exact: true }).count(),
    0,
  );
  const beforeRetry = requests.length;
  setScenario("callback-dead-letters-recovered");
  await queue().getByRole("button", { name: "重试", exact: true }).click();
  await queue().getByText(deadLetterB, { exact: true }).waitFor();
  assert.deepEqual(
    requests.slice(beforeRetry).map(({ path }) => path),
    [readPath],
  );
  await check(
    "callback-dead-letters-recovers-with-explicit-original-list-retry",
  );

  await load("callback-dead-letters-status-changed");
  await selectSecond();
  assert(await replay().isDisabled());
  await check("callback-dead-letters-reopened-record-may-have-changed-state");

  await load("callback-dead-letters-empty");
  await queue().getByText("当前没有可见的死信投递", { exact: true }).waitFor();
  assert.equal(
    await queue().getByText(deadLetterB, { exact: true }).count(),
    0,
  );
  await check("callback-dead-letters-valid-empty");

  await page.setViewportSize({ width: 390, height: 844 });
  await load("callback-dead-letters-read-only", true);
  await selectSecond();
  assert(await replay().isDisabled());
  const detail = page.getByRole("region", {
    name: "死信投递详情",
    exact: true,
  });
  assert(await detail.evaluate((node) => document.activeElement === node));
  const beforeReturn = requests.length;
  await detail
    .getByRole("button", { name: "返回死信列表", exact: true })
    .press("Enter");
  await detail.waitFor({ state: "detached" });
  assert.equal(requests.length, beforeReturn);
  assert(
    await queue()
      .getByRole("row")
      .filter({ hasText: deadLetterB })
      .getByRole("button", { name: "查看死信投递详情", exact: true })
      .evaluate((node) => document.activeElement === node),
  );
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  await check("callback-dead-letters-390px-keyboard-with-read-only-capability");
  await page.setViewportSize({ width: 1440, height: 1100 });
  return count;
}
