import assert from "node:assert/strict";
import {
  authorizationBlockedCursor,
  blockedOperationScenario,
  blockedScenarioUnknownID,
  exceptionFrom,
  exceptionNarrowerFrom,
  exceptionTo,
  fixtureJobID,
  fixtureOperationID,
  taskExceptionCursor,
  taskExceptionFirstID,
} from "./task-exceptions-data.mjs";

export async function runTaskExceptionsScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
}) {
  const worklist = () => page.locator("[data-task-exceptions]");
  const from = () => worklist().locator("[data-task-exceptions-from]");
  const to = () => worklist().locator("[data-task-exceptions-to]");
  const reads = () =>
    requests.filter(({ path }) => path === "/v1/task-exceptions");
  const submit = () =>
    worklist()
      .getByRole("button", { name: "查询待对账任务", exact: true })
      .click();
  const item = (id) => worklist().getByRole("row").filter({ hasText: id });
  let count = 0;

  async function load(scenario, keyboard = false) {
    const before = reads().length;
    setScenario(scenario);
    const operation = scenario.startsWith("task-exception-operation");
    const fixture = operation ? "operation-results" : "job-results";
    const route = operation ? "operations" : "jobs";
    await page.goto(
      `${origin}/browser-fixtures/${fixture}.html?exception-case=${scenario}#/${route}`,
      { waitUntil: "networkidle" },
    );
    const opener = worklist().getByText("待对账任务", { exact: true });
    if (keyboard) await opener.press("Enter");
    else await opener.click();
    await from().fill(exceptionFrom);
    await to().fill(exceptionTo);
    assert.equal(reads().length, before);
  }

  async function check(name) {
    assert(
      requests
        .filter(({ scenario }) => scenario.startsWith("task-exception-"))
        .every(({ method }) => method === "GET"),
    );
    await checkpoint(name);
    count++;
  }

  await load("task-exception-job");
  await submit();
  await item(taskExceptionFirstID).waitFor();
  await from().fill(exceptionNarrowerFrom);
  const beforePage = reads().length;
  await worklist()
    .getByRole("button", { name: "加载更多", exact: true })
    .click();
  await item(fixtureJobID).waitFor();
  assert.equal(reads().length, beforePage + 1);
  assert.deepEqual(
    Object.fromEntries(new URLSearchParams(reads().at(-1).query)),
    {
      kind: "sync_job",
      from: exceptionFrom,
      to: exceptionTo,
      limit: "50",
      cursor: taskExceptionCursor,
    },
  );
  await check(
    "task-exceptions-jobs-keeps-submitted-window-and-original-cursor",
  );
  await item(fixtureJobID)
    .getByRole("button", { name: "查看原任务", exact: true })
    .click();
  await page.locator("[data-job-summary]").waitFor();
  assert.equal(new URL(page.url()).hash, `#/jobs/${fixtureJobID}`);
  assert(requests.some(({ path }) => path === `/v1/sync/jobs/${fixtureJobID}`));
  await check("task-exceptions-jobs-opens-original-detail");

  await load("task-exception-dense");
  await submit();
  await worklist().locator("[data-task-exceptions-dense]").waitFor();
  assert.equal(
    await worklist()
      .getByRole("button", { name: "查看原任务", exact: true })
      .count(),
    0,
  );
  const beforeNarrow = reads().length;
  await from().fill(exceptionNarrowerFrom);
  assert.equal(reads().length, beforeNarrow);
  await submit();
  await item(fixtureJobID).waitFor();
  assert.equal(reads().length, beforeNarrow + 1);
  await check(
    "task-exceptions-dense-window-requires-explicit-narrower-submission",
  );

  await load("task-exception-wrong-kind");
  await submit();
  await worklist().getByRole("button", { name: "重试", exact: true }).waitFor();
  assert.equal(await item(fixtureOperationID).count(), 0);
  assert.equal(
    await worklist()
      .getByRole("button", { name: "查看原任务", exact: true })
      .count(),
    0,
  );
  await check("task-exceptions-rejects-wrong-family-before-navigation");

  await page.setViewportSize({ width: 390, height: 844 });
  await load("task-exception-operation", true);
  await worklist()
    .getByRole("button", { name: "查询待对账任务", exact: true })
    .press("Enter");
  await item(fixtureOperationID).waitFor();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  await item(fixtureOperationID)
    .getByRole("button", { name: "查看原操作", exact: true })
    .press("Enter");
  await page.locator("[data-operation-summary]").waitFor();
  assert.equal(new URL(page.url()).hash, `#/operations/${fixtureOperationID}`);
  assert(
    requests.some(
      ({ path }) => path === `/v1/operations/${fixtureOperationID}`,
    ),
  );
  await check("task-exceptions-operation-390px-keyboard-opens-original-detail");

  await load(blockedOperationScenario, true);
  await submit();
  await item(blockedScenarioUnknownID).waitFor();
  assert.equal(new URLSearchParams(reads().at(-1).query).has("class"), false);
  const beforeBlocked = reads().length;
  await worklist().locator("[data-task-exceptions-class]").press("Enter");
  await page.getByRole("option", { name: "授权阻断", exact: true }).click();
  await item(blockedScenarioUnknownID).waitFor({ state: "detached" });
  assert.equal(reads().length, beforeBlocked);
  await submit();
  const blockedFirst = item(taskExceptionFirstID);
  await blockedFirst
    .getByText("operation.authorization_unavailable", { exact: true })
    .waitFor();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  );
  assert.deepEqual(
    Object.fromEntries(new URLSearchParams(reads().at(-1).query)),
    {
      kind: "operation",
      class: "authorization_blocked",
      from: exceptionFrom,
      to: exceptionTo,
      limit: "50",
    },
  );
  await from().fill(exceptionNarrowerFrom);
  await worklist()
    .getByRole("button", { name: "加载更多", exact: true })
    .click();
  await item(fixtureOperationID)
    .getByText("operation.authorization_denied", { exact: true })
    .waitFor();
  assert.equal(reads().length, beforeBlocked + 2);
  assert.deepEqual(
    Object.fromEntries(new URLSearchParams(reads().at(-1).query)),
    {
      kind: "operation",
      class: "authorization_blocked",
      from: exceptionFrom,
      to: exceptionTo,
      limit: "50",
      cursor: authorizationBlockedCursor,
    },
  );
  await item(fixtureOperationID)
    .getByRole("button", { name: "查看原操作", exact: true })
    .press("Enter");
  await page.locator("[data-operation-summary]").waitFor();
  assert.equal(new URL(page.url()).hash, `#/operations/${fixtureOperationID}`);
  assert(
    requests.some(
      ({ scenario, method, path }) =>
        scenario === blockedOperationScenario &&
        method === "GET" &&
        path === `/v1/operations/${fixtureOperationID}`,
    ),
  );
  await check(
    "task-exceptions-authorization-blocked-exact-cursor-and-original-detail",
  );
  await page.setViewportSize({ width: 1440, height: 1100 });
  return count;
}
