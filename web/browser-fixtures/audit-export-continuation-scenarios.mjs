import assert from "node:assert/strict";
import {
  auditContinuationParentID as parentID,
  auditContinuationChildID as childID,
  auditContinuationListCursor,
} from "./audit-export-continuation-data.mjs";

// Only the controller-owned original browser entry runs this. No browser launch,
// live login or grants here; all transport branches are exact synthetic contracts.
export async function runAuditExportContinuationScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
  save,
  facts,
}) {
  let passed = 0;
  let visit = 0;
  const panel = () => page.locator("[data-audit-continuation]");
  const openButton = () =>
    page.getByRole("button", { name: "导出下一有界窗口", exact: true });
  const submitButton = () =>
    page.getByRole("button", { name: "确认创建下一窗口", exact: true });
  const confirmInput = () => page.locator("[data-audit-continuation-confirm]");
  const recoverButton = () =>
    page.getByRole("button", { name: "仅 GET 核实原续窗", exact: true });
  const childLink = () => page.locator("[data-audit-continuation-child]");
  const calls = (name) => requests.filter((item) => item.scenario === name);
  const posts = (name) => calls(name).filter((item) => item.method === "POST");
  async function load(name, { clear = true } = {}) {
    setScenario(name);
    if (clear)
      await page.evaluate(() => {
        for (const key of Object.keys(localStorage))
          if (key.startsWith("aero-id:audit-export-continuation:"))
            localStorage.removeItem(key);
      });
    await page.goto(
      `${origin}/browser-fixtures/audit-export-continuation.html?case=${encodeURIComponent(name)}&visit=${++visit}#/jobs/${parentID}`,
      { waitUntil: "networkidle", timeout: 30000 },
    );
    await panel().waitFor();
  }
  async function outcome(value) {
    await page.waitForFunction(
      (expected) =>
        document
          .querySelector("[data-audit-continuation]")
          ?.getAttribute("data-outcome") === expected,
      value,
    );
  }
  async function submit() {
    await openButton().click();
    await confirmInput().fill(parentID);
    await submitButton().click();
  }
  async function check(name) {
    await page
      .locator('[data-iris-dialog-backdrop] > [aria-modal="true"]')
      .evaluateAll((elements) =>
        Promise.all(
          elements.flatMap((element) =>
            element.getAnimations().map((animation) => animation.finished),
          ),
        ),
      );
    assert(
      requests
        .filter(
          (item) =>
            item.scenario.startsWith("audit-continuation-") &&
            item.method !== "GET",
        )
        .every(
          (item) =>
            item.method === "POST" &&
            item.path === "/v1/audit/export" &&
            item.original_command_validated === true,
        ),
    );
    await checkpoint(name);
    passed++;
  }

  await page.setViewportSize({ width: 1440, height: 1100 });
  await load("audit-continuation-normal");
  await openButton().waitFor();
  assert((await panel().innerText()).includes("不重生成原制品"));
  assert((await panel().innerText()).includes("最多100,000条"));
  // An already expired/consumed original artifact does not exhaust the source
  // cursor, permit re-Put or extend the old fixture TTL.
  assert.equal(
    await page
      .getByRole("button", { name: "一次性下载", exact: true })
      .isDisabled(),
    true,
  );
  await openButton().click();
  assert.equal(await submitButton().isDisabled(), true);
  await confirmInput().fill(` ${parentID}`);
  assert.equal(await submitButton().isDisabled(), true);
  await confirmInput().fill(parentID.toUpperCase());
  assert.equal(await submitButton().isDisabled(), true);
  assert.equal(posts("audit-continuation-normal").length, 0);
  await check("audit-continuation-explicit-exact-parent-and-bounded-warning");
  await confirmInput().fill(parentID);
  await submitButton().click();
  await childLink().waitFor();
  assert.equal(await childLink().getAttribute("href"), `#/jobs/${childID}`);
  assert.equal(posts("audit-continuation-normal").length, 1);
  assert(
    calls("audit-continuation-normal").some(
      (item) =>
        item.path === `/v1/sync/jobs/${childID}` && item.method === "GET",
    ),
  );
  await check("audit-continuation-original-post-child-get-binding");
  await childLink().click();
  await page.waitForFunction((id) => location.hash === `#/jobs/${id}`, childID);
  await page.locator("[data-job-summary]").waitFor();
  assert.equal(new URL(page.url()).hash, `#/jobs/${childID}`);
  assert.equal(posts("audit-continuation-normal").length, 1);
  await check("audit-continuation-adopts-existing-child-detail-route-no-run");

  await load("audit-continuation-partial");
  await submit();
  await childLink().waitFor();
  assert.equal(posts("audit-continuation-partial").length, 1);
  await check("audit-continuation-partially-completed-parent-next-window");

  // Keep the previous scope's known pointer. A different self account must not
  // adopt it or create a continuation of the old parent's returned metadata.
  await load("audit-continuation-wrong-scope", { clear: false });
  assert.equal(await openButton().count(), 0);
  assert.equal(await recoverButton().count(), 0);
  assert.equal(await childLink().count(), 0);
  assert.equal(posts("audit-continuation-wrong-scope").length, 0);
  await check("audit-continuation-wrong-account-no-borrowed-pointer-or-grant");

  for (const name of [
    "audit-continuation-not-truncated",
    "audit-continuation-missing-ref",
    "audit-continuation-wrong-ref",
    "audit-continuation-running",
  ]) {
    await load(name);
    assert.equal(await openButton().count(), 0);
    assert.equal(posts(name).length, 0);
  }
  await check("audit-continuation-false-missing-wrong-ref-running-ineligible");
  for (const name of [
    "audit-continuation-denied",
    "audit-continuation-unknown-capability",
  ]) {
    await load(name);
    assert.equal(await openButton().count(), 0);
    assert.equal(posts(name).length, 0);
    await check(`${name}-no-creation`);
  }

  await load("audit-continuation-server-denied");
  await submit();
  await outcome("denied");
  assert.equal(posts("audit-continuation-server-denied").length, 1);
  assert((await panel().innerText()).includes("当前请求被拒绝"));
  await check(
    "audit-continuation-current-server-denial-keeps-original-pointer",
  );

  await load("audit-continuation-lost-reply");
  await submit();
  await outcome("unknown");
  assert.equal(await childLink().count(), 0);
  assert.equal(posts("audit-continuation-lost-reply").length, 1);
  await page.reload({ waitUntil: "networkidle" });
  await recoverButton().waitFor();
  assert.equal(posts("audit-continuation-lost-reply").length, 1);
  const beforeRecovery = requests.length;
  await recoverButton().click();
  await childLink().waitFor();
  const reads = requests.slice(beforeRecovery);
  assert(reads.every((item) => item.method === "GET"));
  assert.deepEqual(
    reads
      .filter((item) => item.path === "/v1/sync/jobs")
      .map((item) => new URLSearchParams(item.query).get("cursor")),
    [null, auditContinuationListCursor],
  );
  assert.equal(posts("audit-continuation-lost-reply").length, 1);
  await check(
    "audit-continuation-lost-reply-reload-explicit-get-only-original-cursor",
  );

  await load("audit-continuation-bad-child");
  await submit();
  await outcome("unknown");
  assert.equal(await childLink().count(), 0);
  await page.getByRole("button", { name: "取消", exact: true }).click();
  const knownBefore = requests.length;
  await recoverButton().click();
  await outcome("failed");
  assert.deepEqual(
    requests.slice(knownBefore).map((item) => [item.method, item.path]),
    [["GET", `/v1/sync/jobs/${childID}`]],
  );
  assert.equal(posts("audit-continuation-bad-child").length, 1);
  await check("audit-continuation-wrong-child-actor-known-id-get-only");

  await load("audit-continuation-bad-receipt");
  await submit();
  await outcome("unknown");
  assert.equal(await childLink().count(), 0);
  assert(
    !calls("audit-continuation-bad-receipt").some(
      (item) => item.path === `/v1/sync/jobs/${childID}`,
    ),
  );
  await check("audit-continuation-nil-receipt-not-alias-or-download-url");

  await load("audit-continuation-scan-limit");
  await submit();
  await outcome("unknown");
  await page.getByRole("button", { name: "取消", exact: true }).click();
  const scanBefore = requests.length;
  await recoverButton().click();
  await outcome("limit");
  assert.equal(
    requests.slice(scanBefore).filter((item) => item.path === "/v1/sync/jobs")
      .length,
    3,
  );
  assert((await panel().innerText()).includes("后续未覆盖"));
  assert.equal(posts("audit-continuation-scan-limit").length, 1);
  await check(
    "audit-continuation-bounded-three-page-recovery-not-found-is-not-unsubmitted",
  );

  await page.setViewportSize({ width: 390, height: 844 });
  await load("audit-continuation-mobile");
  await openButton().focus();
  await page.keyboard.press("Enter");
  await confirmInput().focus();
  await page.keyboard.type(parentID);
  await submitButton().focus();
  assert.equal(await submitButton().isDisabled(), false);
  await check("audit-continuation-390px-keyboard-exact-parent-confirmation");
  await page.keyboard.press("Enter");
  await childLink().waitFor();
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
  );
  const bounds = await panel().boundingBox();
  assert(bounds && bounds.x >= 0 && bounds.x + bounds.width <= 390);
  assert.equal(posts("audit-continuation-mobile").length, 1);
  await check("audit-continuation-390px-original-child-link-no-overflow");
  await page.setViewportSize({ width: 1440, height: 1100 });
  if (save)
    await save(
      "audit-export-continuation.facts.json",
      `${JSON.stringify(facts, null, 2)}\n`,
    );
  return passed;
}
