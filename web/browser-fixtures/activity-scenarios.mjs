import assert from "node:assert/strict";
import {
  activityCursor,
  activityGeneratedAt,
  activityOccurredAt,
} from "./activity-data.mjs";

// Executed by the controller's original unfiltered browser entry only. No DOM
// emulation or worker-run Chrome is used as browser evidence.
export async function runActivityScenarios({
  page,
  origin,
  requests,
  checkpoint,
  save,
  setScenario,
}) {
  let count = 0;
  const observations = [];
  const activityGETs = () =>
    requests.filter(
      (item) =>
        item.scenario.startsWith("activity-") &&
        item.path === "/v1/me/activity",
    );
  const summaries = () => page.locator("[data-activity-summary]");
  const fact = (id) => page.getByText(id, { exact: true });
  const refresh = () =>
    page.getByRole("button", { name: "刷新本地活动", exact: true });
  async function load(name) {
    setScenario(name);
    await page.goto(`${origin}/browser-fixtures/activity.html?case=${name}`, {
      waitUntil: "networkidle",
      timeout: 30000,
    });
    await page
      .getByRole("heading", { name: "近期活动", exact: true })
      .waitFor();
  }
  function assertQuery(cursor) {
    const params = new URLSearchParams(activityGETs().at(-1).query);
    assert.deepEqual(
      [...params],
      cursor
        ? [
            ["cursor", cursor],
            ["limit", "50"],
          ]
        : [["limit", "50"]],
    );
  }
  async function check(name) {
    const observed = requests.filter((item) =>
      item.scenario.startsWith("activity-"),
    );
    assert(observed.every((item) => item.method === "GET"));
    assert(
      observed.every((item) =>
        ["/v1/me/activity", "/v1/me/capabilities"].includes(item.path),
      ),
    );
    const text = await page.locator("body").innerText();
    assert(!text.includes("UNAPPROVED-FIELD-MUST-NOT-RENDER"));
    assert(!text.includes("HIDDEN-FALLBACK"));
    observations.push({ name, local_activity_gets: activityGETs().length });
    await checkpoint(name);
    count++;
  }

  await page.setViewportSize({ width: 1440, height: 1100 });
  await load("activity-normal");
  await fact("activity-first").waitFor();
  assertQuery();
  const normal = await summaries().innerText();
  assert(normal.includes("partial=false"));
  assert(normal.includes("不代表完整覆盖"));
  assert(normal.includes("不是事件发生时间、来源版本或新鲜度/因果水位"));
  assert.equal(
    await summaries().locator("time").getAttribute("datetime"),
    activityGeneratedAt,
  );
  assert(
    (await page.locator("table").innerText()).includes(activityOccurredAt),
  );
  assert(
    !(await page.locator("table").innerText()).includes(activityGeneratedAt),
  );
  await check("activity-normal-exact-root-metadata-not-event-time");

  await load("activity-empty");
  await page.locator("[data-activity-empty]").waitFor();
  assert(
    (await page.locator("[data-activity-empty]").innerText()).includes(
      "不证明来源全量为空",
    ),
  );
  assert.equal(await page.locator("table").count(), 0);
  assert((await summaries().innerText()).includes("不代表来源新鲜"));
  await check("activity-successful-null-empty-page-not-full-source-empty");

  await load("activity-partial");
  await fact("activity-first").waitFor();
  const partial = await summaries().innerText();
  assert(partial.includes("partial=true"));
  assert(partial.includes("aero-im：source.unavailable"));
  assert(partial.includes("aero-im.activity_summary"));
  await check("activity-actual-partial-stale-and-source-failure");

  await load("activity-unknown");
  await fact("activity-unknown").waitFor();
  const unknown = await summaries().innerText();
  for (const text of [
    "部分状态未知",
    "生成时间未知",
    "来源故障状态未知",
    "陈旧范围未知",
  ])
    assert(unknown.includes(text));
  assert.equal(await summaries().locator("time").count(), 0);
  await check("activity-missing-metadata-remains-unknown");

  await load("activity-malformed");
  await page
    .getByText("活动响应或元数据无效；请显式重读原本地页，不会同步来源", {
      exact: true,
    })
    .waitFor();
  assert.equal(await summaries().count(), 0);
  assert.equal(await page.locator("[data-activity-empty]").count(), 0);
  await check("activity-bad-root-events-not-legacy-fallback-or-empty");

  await load("activity-paged");
  await fact("activity-first").waitFor();
  const beforePage = activityGETs().length;
  setScenario("activity-page-failure");
  await page.getByRole("button", { name: "加载更多", exact: true }).click();
  await page.getByText("受控本地活动读取故障", { exact: true }).waitFor();
  assert.equal(activityGETs().length, beforePage + 1);
  assertQuery(activityCursor);
  assert(await fact("activity-first").isVisible());
  assert((await summaries().innerText()).includes("partial=true"));
  const failedQuery = activityGETs().at(-1).query;
  await check("activity-next-page-failure-keeps-viewed-and-original-cursor");

  setScenario("activity-ready");
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await fact("activity-next").waitFor();
  assert.equal(activityGETs().length, beforePage + 2);
  assert.equal(activityGETs().at(-1).query, failedQuery);
  assertQuery(activityCursor);
  assert(await fact("activity-first").isVisible());
  assert.equal(await summaries().count(), 2);
  assert((await summaries().first().innerText()).includes("partial=true"));
  assert((await summaries().last().innerText()).includes("partial=false"));
  await check(
    "activity-explicit-original-cursor-retry-preserves-per-page-status",
  );

  setScenario("activity-refreshed");
  const beforeRefresh = activityGETs().length;
  await refresh().click();
  await fact("activity-refreshed").waitFor();
  assert.equal(activityGETs().length, beforeRefresh + 1);
  assertQuery();
  assert.equal(await fact("activity-first").count(), 0);
  assert.equal(await fact("activity-next").count(), 0);
  assert.equal(await summaries().count(), 1);
  await check("activity-explicit-local-refresh-replaces-from-first-page-only");

  await load("activity-first-failure");
  await page.getByText("受控本地活动读取故障", { exact: true }).waitFor();
  assert.equal(await page.locator("[data-activity-empty]").count(), 0);
  const beforeRetry = activityGETs().length;
  setScenario("activity-ready");
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await fact("activity-first").waitFor();
  assert.equal(activityGETs().length, beforeRetry + 1);
  assertQuery();
  await check("activity-first-page-failure-explicit-get-only-recovery");

  await page.setViewportSize({ width: 390, height: 844 });
  setScenario("activity-refreshed");
  const beforeKeyboard = activityGETs().length;
  await refresh().focus();
  assert(await refresh().evaluate((node) => node === document.activeElement));
  await refresh().press("Enter");
  await fact("activity-refreshed").waitFor();
  assert.equal(activityGETs().length, beforeKeyboard + 1);
  assertQuery();
  const region = page.getByRole("region", {
    name: "本地活动表格，可横向滚动",
    exact: true,
  });
  await region.focus();
  assert(
    await region.evaluate(
      (node) =>
        node === document.activeElement && node.scrollWidth > node.clientWidth,
    ),
  );
  await region.press("ArrowRight");
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "390px activity page must not overflow the viewport",
  );
  await check("activity-390px-keyboard-local-refresh-and-scrollable-table");
  await page.setViewportSize({ width: 1440, height: 1100 });
  await save(
    "activity-observations.json",
    `${JSON.stringify(observations, null, 2)}\n`,
  );
  return count;
}
