import assert from "node:assert/strict";
import { canonicalAuditPartition } from "./audit-verification-data.mjs";

export async function runAuditVerificationScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
}) {
  let count = 0;
  const requestsForVerification = () =>
    requests.filter(
      ({ scenario, path }) =>
        scenario.startsWith("audit-verify-") &&
        path === "/v1/audit/verify-page",
    );
  const status = (value) =>
    page.locator(`[data-audit-verification-status="${value}"]`);
  const progress = () => page.locator("[data-audit-verification-progress]");
  const first = () =>
    page.getByRole("button", { name: "验证所属分区链", exact: true });
  const next = () =>
    page.getByRole("button", { name: "核验下一页", exact: true });
  const retry = () =>
    page.getByRole("button", { name: "重试本页", exact: true });
  const restart = () =>
    page.getByRole("button", { name: "从第一页重新核验", exact: true });

  async function load(scenario) {
    setScenario(scenario);
    const before = requestsForVerification().length;
    await page.goto(
      `${origin}/browser-fixtures/job-results.html?verify=${scenario}#/audit`,
      {
        waitUntil: "networkidle",
      },
    );
    await page.getByRole("button", { name: "查看证据", exact: true }).click();
    assert.equal(requestsForVerification().length, before);
  }

  async function check(name) {
    assert(
      requests
        .filter(({ scenario }) => scenario.startsWith("audit-verify-"))
        .every(
          ({ method, path }) =>
            method === "GET" &&
            [
              "/v1/me/capabilities",
              "/v1/audit/events",
              "/v1/audit/verify-page",
            ].includes(path),
        ),
      "audit verification must use scoped reads without calling the old verifier",
    );
    await checkpoint(name);
    count++;
  }

  await load("audit-verify-two-pages");
  const beforeFirst = requestsForVerification().length;
  await first().click();
  await status("in_progress").waitFor();
  assert.equal(requestsForVerification().length, beforeFirst + 1);
  assert.equal(await status("verified").count(), 0);
  assert.match(await progress().innerText(), /50/u);
  assert.match(await progress().innerText(), /51/u);
  await check("audit-verification-explicit-first-page-only");
  await next().click();
  await status("verified").waitFor();
  assert.equal(requestsForVerification().length, beforeFirst + 2);
  assert.match(await progress().innerText(), /51/u);
  assert(
    await page
      .getByText(canonicalAuditPartition, { exact: true })
      .first()
      .isVisible(),
  );
  await check("audit-verification-original-cursor-reaches-fixed-head");

  await load("audit-verify-empty");
  await first().click();
  await status("empty").waitFor();
  assert.equal(await status("verified").count(), 0);
  assert.equal(await next().count(), 0);
  await check("audit-verification-empty-is-distinct");

  await load("audit-verify-unavailable");
  await first().click();
  await status("in_progress").waitFor();
  await next().click();
  await status("error").waitFor();
  const failedQuery = requestsForVerification().at(-1).query;
  const afterFailure = requestsForVerification().length;
  setScenario("audit-verify-two-pages");
  await retry().click();
  await status("verified").waitFor();
  assert.equal(requestsForVerification().length, afterFailure + 1);
  assert.equal(requestsForVerification().at(-1).query, failedQuery);
  await check("audit-verification-transient-failure-retries-original-page");

  await load("audit-verify-cursor-invalid");
  await first().click();
  await status("in_progress").waitFor();
  await next().click();
  await status("error").waitFor();
  assert.equal(await status("verified").count(), 0);
  assert.equal(await next().count(), 0);
  const beforeRestart = requestsForVerification().length;
  setScenario("audit-verify-two-pages");
  await restart().click();
  await status("in_progress").waitFor();
  assert.equal(requestsForVerification().length, beforeRestart + 1);
  assert.equal(
    new URLSearchParams(requestsForVerification().at(-1).query).has("cursor"),
    false,
  );
  await check("audit-verification-cursor-invalid-explicit-new-head");

  for (const failure of ["chain-invalid", "denied", "changed-head"]) {
    await load(`audit-verify-${failure}`);
    await first().click();
    if (failure === "changed-head") {
      await status("in_progress").waitFor();
      await next().click();
    }
    await status("error").waitFor();
    assert.equal(await status("verified").count(), 0);
    assert.equal(await next().count(), 0);
    assert.equal(
      await page
        .getByText("Synthetic upstream details", { exact: true })
        .count(),
      0,
    );
    await check(`audit-verification-${failure}-does-not-confirm`);
  }

  await load("audit-verify-other-tenant");
  assert.equal(
    (await first().count()) ? await first().isEnabled() : false,
    false,
    "a fact carrying another tenant must not admit a verification read",
  );
  await check("audit-verification-wrong-tenant-is-ineligible");

  await page.setViewportSize({ width: 390, height: 844 });
  await load("audit-verify-large-head");
  await first().focus();
  await first().press("Enter");
  await status("in_progress").waitFor();
  assert.match(await progress().innerText(), /9007199254740993/u);
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= window.innerWidth,
    ),
    "390px audit verification must not overflow",
  );
  await check("audit-verification-390px-keyboard-and-exact-sequence");
  await page.setViewportSize({ width: 1440, height: 1100 });
  return count;
}
