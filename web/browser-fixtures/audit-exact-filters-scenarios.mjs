import assert from "node:assert/strict";
import { exportJobID } from "./job-results-data.mjs";
import {
  auditExactActorA,
  auditExactActorB,
  auditExactTypeA,
  auditExactTypeB,
  auditExactCursor,
  auditExactRequestID,
} from "./audit-exact-filters-data.mjs";

// Runs only through the original job-results entry with published Iris and the
// controller-owned system Chrome. Component tests are not browser evidence.
export async function runAuditExactFiltersScenarios({
  page,
  origin,
  requests,
  checkpoint,
  save,
  setScenario,
}) {
  let count = 0;
  const observations = [];
  const auditGETs = () =>
    requests.filter(
      (item) =>
        item.scenario.startsWith("auditexact-") &&
        item.path === "/v1/audit/events",
    );
  const actorInput = () =>
    page.getByRole("textbox", { name: "Actor UID（精确匹配）", exact: true });
  const typeInput = () =>
    page.getByRole("textbox", { name: "资源类型（精确匹配）", exact: true });
  const applied = () => page.locator("[data-applied-audit-filter]");
  const context = () => page.locator("[data-task-audit-context]");
  const query = () =>
    page.getByRole("button", { name: "查询", exact: true }).click();
  const fact = (name) => page.getByText(`auditexact.${name}`, { exact: true });
  async function draft(actor = auditExactActorA, type = auditExactTypeA) {
    await actorInput().fill(actor);
    await typeInput().fill(type);
  }
  async function load(name, direct = false) {
    setScenario(name);
    await page.goto(
      `${origin}/browser-fixtures/job-results.html?exact-audit=${name}#/${direct ? "audit" : `jobs/${exportJobID}`}`,
      { waitUntil: "networkidle" },
    );
    if (direct) await fact("direct").waitFor();
    else await page.locator("[data-job-summary]").waitFor();
  }
  function assertQuery(
    actor = auditExactActorA,
    type = auditExactTypeA,
    cursor,
    request = auditExactRequestID,
  ) {
    const params = new URLSearchParams(auditGETs().at(-1).query);
    assert.equal(params.get("actor_uid"), actor);
    assert.equal(params.get("resource_type"), type);
    assert.equal(params.get("cursor"), cursor ?? null);
    assert.equal(params.get("request_id"), request);
    assert.equal(params.get("limit"), "50");
    assert.equal(params.has("tenant_id"), false);
    assert.equal(params.has("resource_path"), false);
  }
  async function check(name) {
    assert(
      requests
        .filter((item) => item.scenario.startsWith("auditexact-"))
        .every((item) => item.method === "GET"),
    );
    observations.push({
      name,
      hash: new URL(page.url()).hash,
      audit_gets: auditGETs().length,
    });
    await checkpoint(name);
    count++;
  }

  await page.setViewportSize({ width: 1440, height: 1100 });
  await load("auditexact-ready");
  const beforeOpen = auditGETs().length;
  await page.locator('[data-audit-link="request"]').click();
  await context().waitFor();
  assert.equal(auditGETs().length, beforeOpen);
  assert.equal(
    await page
      .getByRole("textbox", { name: "Request ID", exact: true })
      .inputValue(),
    auditExactRequestID,
  );
  await draft();
  await query();
  await fact("first").waitFor();
  assertQuery();
  assert((await applied().innerText()).includes(auditExactActorA));
  assert((await applied().innerText()).includes(auditExactTypeA));
  await check("audit-exact-explicit-opaque-conditions");

  await draft(auditExactActorB, auditExactTypeB);
  const beforePage = auditGETs().length;
  setScenario("auditexact-page-failure");
  await page.getByRole("button", { name: "加载更多", exact: true }).click();
  await page.getByText("受控精确审计读取故障", { exact: true }).waitFor();
  assert.equal(auditGETs().length, beforePage + 1);
  assertQuery(auditExactActorA, auditExactTypeA, auditExactCursor);
  assert(await fact("first").isVisible());
  assert(!(await applied().innerText()).includes(auditExactActorB));
  await check("audit-exact-page-failure-keeps-submitted-a-and-original-cursor");
  setScenario("auditexact-ready");
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await fact("next").waitFor();
  assert.equal(auditGETs().length, beforePage + 2);
  assertQuery(auditExactActorA, auditExactTypeA, auditExactCursor);
  await check("audit-exact-explicit-page-retry-not-draft-b");
  await query();
  await fact("updated").waitFor();
  assertQuery(auditExactActorB, auditExactTypeB);
  assert((await applied().innerText()).includes(auditExactActorB));
  assert.equal(await fact("next").count(), 0);
  await check("audit-exact-resubmit-replaces-conditions-and-starts-first-page");

  await load("auditexact-first-failure");
  await page.locator('[data-audit-link="request"]').click();
  await context().waitFor();
  await draft();
  await query();
  await page.getByRole("button", { name: "重试", exact: true }).waitFor();
  assert((await applied().innerText()).includes(auditExactActorA));
  await draft(auditExactActorB, auditExactTypeB);
  const beforeRetry = auditGETs().length;
  setScenario("auditexact-ready");
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await fact("first").waitFor();
  assert.equal(auditGETs().length, beforeRetry + 1);
  assertQuery();
  await check("audit-exact-first-page-error-retries-original-submission");
  const beforeReset = auditGETs().length;
  await page.getByRole("button", { name: "重置", exact: true }).click();
  await page
    .getByText(
      "尚未查询。请确认筛选后点击「查询」；清空条件不会自动读取全部台账。",
      { exact: true },
    )
    .waitFor();
  assert.equal(auditGETs().length, beforeReset);
  assert.equal(await actorInput().inputValue(), "");
  assert.equal(await typeInput().inputValue(), "");
  assert.equal(await applied().count(), 0);
  assert(
    await context()
      .getByRole("link", { name: "返回原任务结果", exact: true })
      .isVisible(),
  );
  await check("audit-exact-reset-does-not-read-all-ledger");

  const beforeDirect = auditGETs().length;
  await load("auditexact-direct", true);
  assert.equal(auditGETs().length, beforeDirect + 1);
  assertQuery(null, null, undefined, null);
  await draft();
  await query();
  await fact("first").waitFor();
  assertQuery(auditExactActorA, auditExactTypeA, undefined, null);
  await check("audit-exact-direct-entry-original-get-and-explicit-filter");

  await load("auditexact-mobile");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.locator('[data-audit-link="request"]').focus();
  await page.locator('[data-audit-link="request"]').press("Enter");
  await context().waitFor();
  await actorInput().focus();
  await actorInput().fill(auditExactActorA);
  await typeInput().focus();
  await typeInput().fill(auditExactTypeA);
  await typeInput().press("Enter");
  await fact("first").waitFor();
  assertQuery();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "390px audit form must not overflow",
  );
  await check("audit-exact-390px-keyboard-query");
  await page.setViewportSize({ width: 1440, height: 1100 });
  await save(
    "audit-exact-filter-observations.json",
    `${JSON.stringify(observations, null, 2)}\n`,
  );
  return count;
}
