import assert from "node:assert/strict";
import {
  scopedTaskIntentID,
  scopedTaskJobID,
  scopedTaskSourceScope,
} from "./scoped-account-task-data.mjs";

// Published Iris + original ConnectionsPage/AccountDataPanel/JobsPage, isolated API.
export async function runScopedAccountTaskScenarios({
  page,
  origin,
  requests,
  checkpoint,
  save,
  setScenario,
  facts,
}) {
  let serial = 0;
  let passed = 0;
  let active = "";
  const observations = [];
  const scenarioRequests = () =>
    requests.filter((item) => item.scenario.startsWith("scoped-task-"));
  const currentRequests = () =>
    scenarioRequests().filter((item) => item.scenario === active);
  const posts = () =>
    currentRequests().filter((item) => item.method === "POST");
  const dataReads = () =>
    currentRequests().filter((item) => item.path === "/v1/me/data");
  const dialog = page.locator(
    '[data-iris-dialog-backdrop] > [aria-modal="true"]',
  );
  const actions = page.locator("[data-account-task-actions]");
  async function settleDialog() {
    await dialog
      .getByText("服务端命令预览", { exact: true })
      .waitFor({ timeout: 10000 });
    await dialog.evaluate((element) =>
      Promise.all(
        element.getAnimations().map((animation) => animation.finished),
      ),
    );
  }
  async function observed(name, details = {}) {
    await checkpoint(name);
    observations.push({
      scenario: name,
      result: "passed",
      method: "controlled browser fixture",
      ...details,
    });
    passed += 1;
  }
  async function load(name, { clear = true } = {}) {
    active = name;
    setScenario(name);
    if (clear) await page.evaluate(() => sessionStorage.clear());
    await page.goto(
      `${origin}/browser-fixtures/scoped-account-task.html?case=${encodeURIComponent(name)}&visit=${++serial}#/connections`,
      { waitUntil: "networkidle", timeout: 30000 },
    );
    await page
      .getByRole("heading", { name: "来源与成员关系", exact: true })
      .waitFor();
  }
  async function browse() {
    const sources = page.locator('[data-reference-list="sources"]');
    await sources
      .getByRole("button", { name: "查看来源范围", exact: true })
      .click();
    await sources
      .getByRole("button", { name: "选择此来源的数据集", exact: true })
      .click();
    const browser = sources.locator("[data-source-data-browser]");
    await browser.waitFor();
    return browser;
  }
  async function choose(browser, name) {
    const selection = browser.getByLabel("数据集", { exact: true });
    await selection.click();
    await page
      .getByRole("option", {
        name: new RegExp(`^${name.replaceAll(".", "\\.")} ·`),
      })
      .click();
    await page.keyboard.press("Escape");
    assert((await selection.innerText()).includes(name));
  }
  async function read(browser) {
    await browser
      .getByRole("button", { name: "读取账户数据", exact: true })
      .click();
  }
  async function prepareAction(label) {
    await actions.getByRole("button", { name: label, exact: true }).click();
  }
  async function prepare(label) {
    await prepareAction(label);
    await settleDialog();
  }
  async function storedPointers() {
    return page.evaluate(() =>
      Object.entries(sessionStorage)
        .filter(([key]) => key.startsWith("aero-id:command-previews:"))
        .map(([key, value]) => ({ key, value: JSON.parse(value) })),
    );
  }
  async function confirm() {
    await dialog
      .getByRole("textbox", { name: "输入“确认”继续", exact: true })
      .fill("确认");
    await dialog
      .getByRole("button", {
        name: "确认创建任务 / Operation 回执",
        exact: true,
      })
      .click();
    await page.locator("[data-job-summary]").waitFor({ timeout: 10000 });
  }
  function assertJobRoute() {
    assert.equal(
      new URL(page.url()).hash,
      `#/jobs/${scopedTaskJobID}`,
      "legal receipt must adopt the original job route",
    );
  }
  function assertNoSideCommands() {
    const own = scenarioRequests();
    assert(
      own.every(
        (request) =>
          !/\/me\/(sync|export)$|\/run$|reconcile|download/.test(request.path),
      ),
      "no direct sync/export, Run, Reconcile or download call",
    );
  }

  await page.setViewportSize({ width: 1440, height: 1100 });
  const beforeOpen = dataReads().length;
  await load("scoped-task-normal");
  const browser = await browse();
  assert.equal(
    dataReads().length,
    beforeOpen,
    "opening the source browser only reads the registry",
  );
  assert(!(await actions.innerText()).includes(scopedTaskSourceScope));
  await read(browser);
  await browser
    .getByText("请显式选择至少一个同源数据集；不会默认读取全部范围", {
      exact: true,
    })
    .waitFor();
  assert.equal(dataReads().length, beforeOpen);
  assert.equal(
    posts().length,
    0,
    "empty selection or read never prepares a task",
  );
  await choose(browser, "aero-vault.usage");
  const beforeRead = dataReads().length;
  await read(browser);
  await browser.getByText("1,048,576 B", { exact: true }).waitFor();
  assert.equal(dataReads().length, beforeRead + 1);
  assert.deepEqual(
    [...new URLSearchParams(dataReads().at(-1).query)],
    [
      ["dataset", "aero-vault.usage"],
      ["consistency", "eventual"],
    ],
  );
  assert((await actions.innerText()).includes("aero-vault.usage"));
  assert(!(await actions.innerText()).includes(scopedTaskSourceScope));
  assert(!(await actions.innerText()).includes("owner"));
  assert.equal(posts().length, 0, "reading a summary never prepares a command");
  await observed("scoped-task-explicit-read-carries-only-same-source-scope");

  await prepare("准备同步本次范围");
  assert.equal(posts().length, 1);
  assert.equal(posts()[0].path, "/v1/command-intents");
  assert.deepEqual(facts.at(-1).plan, {
    kind: "sync",
    datasets: ["aero-vault.usage"],
  });
  await observed("scoped-task-prepared-server-preview-no-execute");
  await confirm();
  assertJobRoute();
  assert.equal(posts().length, 2);
  assert.equal(
    posts()[1].path,
    `/v1/command-intents/${scopedTaskIntentID}/execute`,
  );
  assert(
    (await page.locator("[data-job-summary]").innerText()).includes(
      "aero-vault.usage",
    ),
  );
  assertNoSideCommands();
  assert.equal(
    requests.filter(
      (item) =>
        item.scenario === "scoped-task-normal" &&
        item.path === `/v1/sync/jobs/${scopedTaskJobID}`,
    ).length,
    1,
    "the adopted route reads the original job receipt once",
  );
  await observed("scoped-task-confirmed-original-job-no-auto-run", {
    posts: posts().map((item) => ({ method: item.method, path: item.path })),
  });
  const confirmedPosts = posts().length;
  await page.reload({ waitUntil: "networkidle" });
  await page.locator("[data-job-summary]").waitFor();
  assertJobRoute();
  assert.equal(
    posts().length,
    confirmedPosts,
    "refresh never prepares or executes again",
  );
  await observed("scoped-task-original-job-route-survives-refresh");

  await load("scoped-task-denied");
  const deniedBrowser = await browse();
  await choose(deniedBrowser, "aero-vault.usage");
  await read(deniedBrowser);
  await deniedBrowser.getByText("1,048,576 B", { exact: true }).waitFor();
  assert.equal(
    await actions
      .getByRole("button", { name: "准备同步本次范围", exact: true })
      .isDisabled(),
    true,
  );
  assert.equal(
    await actions
      .getByRole("button", { name: "准备加密导出本次范围", exact: true })
      .isDisabled(),
    true,
  );
  assert.equal(posts().length, 0);
  await observed("scoped-task-action-denial-sends-nothing");

  await load("scoped-task-source-disabled");
  const disabledBrowser = await browse();
  await choose(disabledBrowser, "aero-vault.usage");
  await read(disabledBrowser);
  await disabledBrowser.getByText("1,048,576 B", { exact: true }).waitFor();
  assert.equal(
    await actions
      .getByRole("button", { name: "准备同步本次范围", exact: true })
      .isDisabled(),
    true,
  );
  assert.equal(
    await actions
      .getByRole("button", { name: "准备加密导出本次范围", exact: true })
      .isDisabled(),
    false,
  );
  assert((await actions.innerText()).includes("未启用"));
  assert.equal(posts().length, 0);
  await prepare("准备加密导出本次范围");
  assert.deepEqual(facts.at(-1).plan, {
    kind: "export",
    datasets: ["aero-vault.usage"],
  });
  await confirm();
  assertJobRoute();
  assert(
    (await page.locator("[data-job-summary]").innerText()).includes("导出"),
  );
  assert.equal(posts().length, 2);
  assertNoSideCommands();
  await observed(
    "scoped-task-source-disabled-sync-blocked-export-local-projection",
  );

  await load("scoped-task-lost-prepare");
  const lostBrowser = await browse();
  await choose(lostBrowser, "aero-vault.usage");
  await read(lostBrowser);
  await lostBrowser.getByText("1,048,576 B", { exact: true }).waitFor();
  await prepareAction("准备同步本次范围");
  await actions.locator("[data-account-task-pending]").waitFor();
  assert.equal(posts().length, 1);
  assert(!currentRequests().some((item) => item.path.endsWith("/execute")));
  const pointer = await page.evaluate(() =>
    Object.entries(sessionStorage)
      .filter(([key]) => key.startsWith("aero-id:command-previews:"))
      .map(([, value]) => value),
  );
  assert(pointer.length > 0);
  await observed("scoped-task-lost-prepare-keeps-pending-visible");

  await load("scoped-task-lost-prepare", { clear: false });
  await browse();
  await actions.locator("[data-account-task-pending]").waitFor();
  await actions
    .getByRole("button", { name: "查询原意图 / 回执", exact: true })
    .click();
  await settleDialog();
  assert.equal(posts().length, 1, "lost response recovery is GET only");
  assert(
    currentRequests().some(
      (item) =>
        item.method === "GET" && item.path === "/v1/command-intents/by-key",
    ),
  );
  assert((await dialog.innerText()).includes("aero-vault.usage"));
  await observed("scoped-task-lost-prepare-get-original-key-no-reprepare");
  await confirm();
  assertJobRoute();
  assert.equal(posts().length, 2);
  assertNoSideCommands();
  await observed("scoped-task-lost-prepare-confirmed-original-job");

  await load("scoped-task-lost-execute");
  const lostExecuteBrowser = await browse();
  await choose(lostExecuteBrowser, "aero-vault.usage");
  await read(lostExecuteBrowser);
  await lostExecuteBrowser.getByText("1,048,576 B", { exact: true }).waitFor();
  await prepareAction("准备同步本次范围");
  await settleDialog();
  const pointersBeforeExecute = await storedPointers();
  assert.equal(pointersBeforeExecute.length, 1);
  const pointerBefore = pointersBeforeExecute[0].value[0];
  assert.equal(pointerBefore.intentID, scopedTaskIntentID);
  assert.equal(pointerBefore.receiptID, undefined);
  await dialog
    .getByRole("textbox", { name: "输入“确认”继续", exact: true })
    .fill("确认");
  await dialog
    .getByRole("button", {
      name: "确认创建任务 / Operation 回执",
      exact: true,
    })
    .click();
  await dialog.getByText("无法连接 aero-id", { exact: false }).waitFor();
  assert.equal(posts().length, 2);
  assert.equal(
    currentRequests().filter((item) => item.path.endsWith("/execute")).length,
    1,
    "execute lost response is not retried while the dialog stays open",
  );
  await observed("scoped-task-lost-execute-keeps-original-intent");
  await dialog
    .getByRole("button", { name: "关闭（不回滚）", exact: true })
    .click();
  await dialog.waitFor({ state: "detached" });
  await lostExecuteBrowser
    .getByRole("button", { name: "清除选择", exact: true })
    .click();
  await actions.locator("[data-account-task-pending]").waitFor();
  assert.equal(
    await actions
      .getByRole("button", { name: "准备同步本次范围", exact: true })
      .isDisabled(),
    true,
  );
  assert.equal(
    await actions
      .getByRole("button", { name: "准备加密导出本次范围", exact: true })
      .isDisabled(),
    true,
  );
  assert.deepEqual(await storedPointers(), pointersBeforeExecute);
  await observed("scoped-task-lost-execute-cleared-scope-keeps-pending");

  await load("scoped-task-lost-execute", { clear: false });
  await browse();
  await actions.locator("[data-account-task-pending]").waitFor();
  assert.deepEqual(await storedPointers(), pointersBeforeExecute);
  await actions
    .getByRole("button", { name: "查询原意图 / 回执", exact: true })
    .click();
  await page.locator("[data-job-summary]").waitFor({ timeout: 10000 });
  assertJobRoute();
  assert.equal(
    posts().length,
    2,
    "GET-only recovery never prepares or retries",
  );
  assert.equal(
    currentRequests().filter(
      (item) =>
        item.method === "GET" &&
        item.path === `/v1/command-intents/${scopedTaskIntentID}`,
    ).length,
    1,
    "execute lost response is recovered by the original intent ID",
  );
  assert(
    !currentRequests().some(
      (item) => item.path === "/v1/command-intents/by-key",
    ),
  );
  const prepareFact = facts.find(
    (item) => item.scenario === active && item.action === "prepare",
  );
  const executeFact = facts.find(
    (item) => item.scenario === active && item.action === "execute",
  );
  const recoveredFact = facts.find(
    (item) => item.scenario === active && item.action === "get-original-intent",
  );
  assert.equal(recoveredFact.intent_id, scopedTaskIntentID);
  assert.equal(recoveredFact.status, "executed");
  assert.equal(recoveredFact.expires_at, executeFact.expires_at);
  assert.deepEqual(recoveredFact.datasets, prepareFact.plan.datasets);
  await observed("scoped-task-lost-execute-get-original-id-adopts-receipt");
  await page.reload({ waitUntil: "networkidle" });
  await page.locator("[data-job-summary]").waitFor();
  assertJobRoute();
  assert.equal(posts().length, 2);
  await observed("scoped-task-lost-execute-original-route-survives-refresh");

  await load("scoped-task-mobile");
  const mobileBrowser = await browse();
  await choose(mobileBrowser, "aero-vault.usage");
  await read(mobileBrowser);
  await mobileBrowser.getByText("1,048,576 B", { exact: true }).waitFor();
  await page.setViewportSize({ width: 390, height: 844 });
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "source task preparation must fit the narrow viewport",
  );
  const mobilePrepare = actions.getByRole("button", {
    name: "准备同步本次范围",
    exact: true,
  });
  await mobilePrepare.focus();
  await mobilePrepare.press("Enter");
  await settleDialog();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "server preview must fit the narrow viewport",
  );
  await observed("scoped-task-mobile-keyboard-preview");
  await dialog
    .getByRole("textbox", { name: "输入“确认”继续", exact: true })
    .fill("确认");
  const mobileConfirm = dialog.getByRole("button", {
    name: "确认创建任务 / Operation 回执",
    exact: true,
  });
  await mobileConfirm.focus();
  await mobileConfirm.press("Enter");
  await page.locator("[data-job-summary]").waitFor();
  assertJobRoute();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "original job route must fit the narrow viewport",
  );
  await observed("scoped-task-mobile-keyboard-confirm-original-job");
  await page.setViewportSize({ width: 1440, height: 1100 });

  const own = scenarioRequests();
  assert(
    own.every((request) => !request.query.includes(scopedTaskSourceScope)),
  );
  assert.equal(
    own.filter((request) => request.method === "POST").length,
    10,
    "normal, export, prepare-lost, execute-lost and mobile flows each prepare once; only successful confirmations execute once",
  );
  await save(
    "scoped-task-observations.json",
    JSON.stringify(
      {
        observations,
        facts,
        methods: [...new Set(own.map((request) => request.method))],
        posts: own
          .filter((request) => request.method === "POST")
          .map(({ method, path }) => ({ method, path })),
        live_sources: "not_executed",
        oidc: "not_executed",
      },
      null,
      2,
    ),
  );
  return passed;
}
