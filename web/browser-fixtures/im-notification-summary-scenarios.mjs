import assert from "node:assert/strict";
import {
  imNotificationDataset as dataset,
  imNotificationID as id,
  imNotificationSentinel as sentinel,
  nextIMNotificationHeldRead,
  releaseIMNotificationReads,
} from "./im-notification-summary-data.mjs";

// Independent checkpoints appended after all inherited scenarios, not live acceptance.
export async function runIMNotificationSummaryScenarios({
  page,
  origin,
  requests,
  setScenario,
  checkpoint,
}) {
  const fixtureURL = `${origin}/browser-fixtures/im-notification-summary.html`;
  const card = () => page.locator(`[data-resource-dataset="${dataset}"]`);
  const scope = () => page.locator('[aria-label="本次读取范围"]');
  const rows = () =>
    card().getByRole("list", { name: "IM 来源报告的通知引用" }).locator("li");
  let visit = 0;
  let checkpoints = 0;
  async function check(name) {
    assert(!(await page.locator("body").innerText()).includes(sentinel));
    await checkpoint(`im-notification-${name}`);
    checkpoints += 1;
  }
  async function open(name, route = "resources") {
    setScenario(`im-notification-${name}`);
    // case controls response behavior; visit ONLY forces document reload.
    await page.goto(
      `${fixtureURL}?case=${encodeURIComponent(name)}&visit=${++visit}#/${route}`,
      { waitUntil: "networkidle", timeout: 30000 },
    );
    await page
      .getByRole("heading", {
        name:
          route === "resources"
            ? "资源摘要"
            : route === "overview"
              ? "账户概览"
              : "账户数据浏览",
        exact: true,
      })
      .waitFor();
  }
  async function choose(name) {
    const selector = page.getByLabel("数据集", { exact: true });
    await selector.click();
    await page
      .getByRole("option", {
        name: new RegExp(`^${name.replaceAll(".", "\\.")} ·`),
      })
      .click();
    await page.keyboard.press("Escape");
    assert((await selector.innerText()).includes(name));
  }
  async function readByKeyboard() {
    const button = page.getByRole("button", {
      name: "读取账户数据",
      exact: true,
    });
    await button.focus();
    await button.press("Enter");
  }
  const start = requests.length;
  await open("healthy");
  let text = await card().innerText();
  for (const expected of [
    id,
    "提及",
    "99 条",
    "0.75",
    "2026-10-30T12:34:56.123456789+05:30",
    "未读（来源报告）",
    "来源未提供聚合数",
    "来源未提供发起者",
    "独立查询",
    "7 （仅该来源）",
    "2026-10-30T07:05:00Z",
    "2026-10-30T07:06:00Z",
    "2099-01-01T00:00:00Z",
  ])
    assert(text.includes(expected), expected);
  assert.equal(await card().locator("button,a,input").count(), 0);
  assert.deepEqual(
    await page
      .locator("[data-resource-dataset]")
      .evaluateAll((nodes) =>
        nodes.map((node) => node.getAttribute("data-resource-dataset")),
      ),
    [
      "aero-vault.usage",
      "aero-vault.buckets",
      "aero-im.workspaces",
      "aero-vault.tenants",
      dataset,
    ],
  );
  await check("approved-fields-nanoseconds-offset");

  await open("absent");
  assert.equal(
    await card().count(),
    0,
    "catalog and source error do not create a ghost card",
  );
  assert.equal(await page.locator("[data-resource-dataset]").count(), 4);
  await check("default-no-ghost-card");

  for (const [name, expected, visible] of [
    ["empty", "本次投影未列出通知引用", false],
    ["not-found", "未关联 IM 账户", false],
    ["bad-not-found", "通知摘要字段无效", false],
    ["denied", "读取被拒绝", false],
    ["malformed", "通知列表字段无效，未展示", false],
    ["duplicate", "通知列表字段无效，未展示", false],
    ["wrong-source", "摘要字段无效", false],
    ["duplicate-snapshot", "摘要字段无效", false],
    ["unavailable", "投影不可用", false],
    ["unknown", "投影状态未知", false],
    ["unsupported", "不支持的通知类型", true],
    ["bad-time", "不支持的时间格式", true],
    ["missing-fields", "读取状态未知", true],
    ["qualification-unknown", "本地读取资格：未知", true],
    ["disabled", "摘要连接未启用", true],
  ]) {
    await open(name);
    text = await card().innerText();
    assert(text.includes(expected), `${name}: ${expected}`);
    assert.equal(text.includes(id), visible);
    if (name === "not-found") {
      assert(!text.includes("来源报告的未读数"));
      assert(text.includes("不等于空通知"));
    }
    if (name === "empty")
      assert(
        text.includes("99 条"),
        "independent unread query is not visible row count",
      );
    if (name === "bad-time" || name === "missing-fields") {
      const list = await rows().innerText();
      assert(list.includes("读取状态未知"));
      assert(!list.includes("已读（来源报告）"));
      assert(!list.includes("未读（来源报告）"));
      assert(!list.includes("2026-10-30T07:05:00Z"));
    }
    await check(name);
  }
  await open("partial");
  text = await card().innerText();
  assert.equal(await rows().count(), 50);
  for (const expected of [
    "陈旧投影",
    "历史通知摘要",
    "聚合结果不完整",
    "来源投影已截断",
    "其余未验证或展示",
    "不是来源总数",
  ])
    assert(text.includes(expected));
  await check("stale-partial-source-and-local-truncation");

  await open("healthy", "overview");
  assert((await card().innerText()).includes(id));
  assert.equal(
    requests.slice(start).filter((item) => item.path === "/v1/me/data").length,
    0,
  );
  await check("overview-original-get");

  await open("healthy", "data");
  assert.equal(await card().count(), 0);
  const beforeSelection = requests.length;
  await choose("aero-im.workspaces");
  assert.equal(requests.length, beforeSelection);
  await readByKeyboard();
  await scope().waitFor();
  assert.equal(
    await card().count(),
    0,
    "extra unselected snapshots stay hidden",
  );
  const clear = () =>
    page.getByRole("button", { name: "清除选择", exact: true });
  await clear().click();
  await scope().waitFor({ state: "detached" });
  const beforeNotificationSelect = requests.length;
  await choose(dataset);
  assert.equal(requests.length, beforeNotificationSelect);
  await page.setViewportSize({ width: 390, height: 844 });
  await readByKeyboard();
  await rows().first().waitFor();
  assert.equal(await page.locator("[data-resource-dataset]").count(), 1);
  assert.deepEqual(
    [...new URLSearchParams(requests.at(-1).query)],
    [
      ["dataset", dataset],
      ["consistency", "eventual"],
    ],
  );
  const diagnostics = page.getByText("本次投影元数据与读取边界", {
    exact: true,
  });
  await diagnostics.focus();
  await diagnostics.press("Enter");
  assert.equal(await page.locator("details").getAttribute("open"), "");
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    "390px references, tuple time and diagnostics must fit",
  );
  await check("selected-only-mobile-keyboard");
  const beforeClear = requests.length;
  await clear().focus();
  await clear().press("Enter");
  await scope().waitFor({ state: "detached" });
  assert.equal(await card().count(), 0);
  assert.equal(requests.length, beforeClear);
  await check("clear-no-automatic-read");
  await page.setViewportSize({ width: 1440, height: 1100 });

  for (const [name, expected] of [
    ["missing", "待同步"],
    ["source-denied", "读取被拒绝"],
    ["fault", "来源故障"],
  ]) {
    await open(name, "data");
    await choose(dataset);
    await readByKeyboard();
    await card().waitFor();
    assert((await card().innerText()).includes(expected));
    assert(!(await card().innerText()).includes("0 条"));
    await check(`selected-${name}`);
  }
  await open("read-failure", "data");
  await choose(dataset);
  await readByKeyboard();
  await page.getByText("受控通知摘要读取故障", { exact: true }).waitFor();
  assert.equal(await card().count(), 0);
  const failedRead = requests.at(-1);
  const beforeRecovery = requests.length;
  setScenario("im-notification-healthy");
  await readByKeyboard();
  await rows().first().waitFor();
  assert.equal(requests.length, beforeRecovery + 1);
  assert.equal(requests.at(-1).path, failedRead.path);
  assert.equal(requests.at(-1).query, failedRead.query);
  await check("explicit-get-error-recovery");

  for (const change of ["selection", "clear", "unmount"]) {
    await open("late", "data");
    await choose(dataset);
    const held = nextIMNotificationHeldRead();
    await readByKeyboard();
    await held;
    const failed = page.waitForEvent("requestfailed", {
      predicate: (request) => new URL(request.url()).pathname === "/v1/me/data",
    });
    if (change === "selection") await choose("aero-im.workspaces");
    if (change === "clear") await clear().click();
    if (change === "unmount") {
      // Use the original page link, not a new endpoint or command.
      setScenario("im-notification-absent");
      await page.getByRole("link", { name: "资源摘要", exact: true }).click();
      await page
        .getByRole("heading", { name: "资源摘要", exact: true })
        .waitFor();
    }
    await failed;
    releaseIMNotificationReads();
    assert.equal(await card().count(), 0);
    assert.equal(await scope().count(), 0);
    await check(`cancel-late-${change}`);
  }
  assert(
    requests
      .slice(start)
      .every(
        (item) =>
          item.scenario.startsWith("im-notification-") && item.method === "GET",
      ),
    "zero notification POSTs or source requests",
  );
  return checkpoints;
}
