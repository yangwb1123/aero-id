import assert from "node:assert/strict";
import { datasetSelectionDatasets } from "./dataset-selection-data.mjs";

const datasetNames = (source) =>
  datasetSelectionDatasets
    .filter((dataset) => dataset.source === source)
    .map((dataset) => dataset.name);

// Runs only through the controller-owned entry after the fixture is wired.
// This module never launches Chrome and does not substitute for component tests.
export async function runDatasetSelectionScenarios({
  page,
  origin,
  requests,
  checkpoint,
  setScenario,
}) {
  let count = 0;
  let serial = 0;
  const selection = () => page.locator("[data-dataset-selection]");
  const group = (source) => page.locator(`[data-dataset-group="${source}"]`);
  const groupAction = (source, action) =>
    group(source).locator(`[data-dataset-group-action="${action}"]`);
  const checkbox = (name) =>
    page.locator(`[data-dataset-name="${name}"] input[type="checkbox"]`);
  const selectionRequests = () =>
    requests.filter((item) =>
      item.scenario?.startsWith("dataset-selection-"),
    );
  const selectedCount = async () =>
    Number(
      await page
        .locator("[data-dataset-selected-count]")
        .getAttribute("data-dataset-selected-count"),
    );
  const checkedNames = () =>
    page
      .locator("[data-dataset-name]")
      .evaluateAll((elements) =>
        elements
          .filter((element) => element.querySelector("input")?.checked)
          .map((element) => element.dataset.datasetName),
      );
  async function load(name) {
    setScenario(name);
    await page.goto(
      `${origin}/browser-fixtures/dataset-selection.html?case=${encodeURIComponent(name)}&visit=${++serial}#/jobs`,
      { waitUntil: "networkidle", timeout: 30000 },
    );
    await page
      .getByRole("heading", { name: "同步与导出", exact: true })
      .waitFor();
    await selection().waitFor();
  }
  async function waitSelected(total) {
    await page.waitForFunction(
      (expected) =>
        document.querySelectorAll(
          '[data-dataset-name] input[type="checkbox"]:checked',
        ).length === expected,
      total,
    );
  }
  async function check(name) {
    assert.equal(await selection().count(), 1);
    assert(
      selectionRequests().every(
        (item) =>
          item.method === "GET" &&
          [
            "/v1/account-datasets",
            "/v1/me/capabilities",
            "/v1/sync/jobs",
          ].includes(item.path),
      ),
      "selection fixture must only issue its original GET reads",
    );
    await checkpoint(name);
    count++;
  }

  await page.setViewportSize({ width: 1440, height: 1100 });
  await load("dataset-selection-ready");
  assert.equal(await selectedCount(), 0);
  assert.deepEqual(await checkedNames(), []);
  assert.equal(await page.locator("[data-dataset-group]").count(), 3);
  const vault = await group("aero-vault").innerText();
  assert(vault.includes("Aero Vault") && vault.includes("aero-vault"));
  assert(vault.includes("Vault 租户") && vault.includes("aero-vault.tenants"));
  assert(vault.includes("Vault 桶引用") && vault.includes("aero-vault.buckets"));
  assert(vault.includes("Vault 用量") && vault.includes("aero-vault.usage"));
  const im = await group("aero-im").innerText();
  assert(im.includes("Aero IM") && im.includes("aero-im"));
  assert(im.includes("IM 活动摘要") && im.includes("aero-im.activity_summary"));
  assert.equal(await groupAction("aero-vault", "select").count(), 1);
  assert.equal(await groupAction("aero-vault", "clear").count(), 1);
  assert.equal(await groupAction("aero-vault", "clear").isDisabled(), true);
  await check("dataset-selection-initial-empty-and-labeled-groups");

  const beforeGroupActions = requests.length;
  await groupAction("aero-vault", "select").click();
  await waitSelected(datasetNames("aero-vault").length);
  assert.deepEqual(await checkedNames(), datasetNames("aero-vault"));
  assert.equal(await selectedCount(), datasetNames("aero-vault").length);
  assert.equal(
    await groupAction("aero-vault", "select").isDisabled(),
    true,
  );
  assert.equal(await groupAction("aero-im", "clear").isDisabled(), true);
  await groupAction("aero-im", "select").click();
  await waitSelected(
    datasetNames("aero-vault").length + datasetNames("aero-im").length,
  );
  assert.deepEqual(await checkedNames(), [
    ...datasetNames("aero-im"),
    ...datasetNames("aero-vault"),
  ]);
  await groupAction("aero-vault", "clear").click();
  await waitSelected(datasetNames("aero-im").length);
  assert.deepEqual(await checkedNames(), datasetNames("aero-im"));
  assert.equal(await selectedCount(), datasetNames("aero-im").length);
  assert.equal(requests.length, beforeGroupActions);
  await check("dataset-selection-group-actions-preserve-other-groups");

  await groupAction("aero-im", "clear").click();
  await waitSelected(0);
  await checkbox("snaplink.tenants").focus();
  await page.keyboard.press("Space");
  await waitSelected(1);
  assert.deepEqual(await checkedNames(), ["snaplink.tenants"]);
  await groupAction("snaplink", "select").focus();
  await page.keyboard.press("Enter");
  await waitSelected(datasetNames("snaplink").length);
  assert.deepEqual(await checkedNames(), datasetNames("snaplink"));
  await checkbox("snaplink.identity").focus();
  await page.keyboard.press("Space");
  await waitSelected(datasetNames("snaplink").length - 1);
  assert.deepEqual(
    await checkedNames(),
    datasetNames("snaplink").filter((name) => name !== "snaplink.identity"),
  );
  assert.equal(requests.length, beforeGroupActions);
  await check("dataset-selection-keyboard-registry-names-only");

  await page.setViewportSize({ width: 390, height: 844 });
  await selection().waitFor();
  const narrow = await selection().evaluate((element) => {
    const box = element.getBoundingClientRect();
    const buttons = [...element.querySelectorAll("[data-dataset-group-action]")].map(
      (button) => {
        const rect = button.getBoundingClientRect();
        return { left: rect.left, right: rect.right, width: rect.width };
      },
    );
    return {
      left: box.left,
      right: box.right,
      width: box.width,
      scrollWidth: element.scrollWidth,
      clientWidth: element.clientWidth,
      buttons,
    };
  });
  assert(narrow.width <= 390 && narrow.left >= 0 && narrow.right <= 390);
  assert(narrow.scrollWidth <= narrow.clientWidth + 1);
  assert(
    narrow.buttons.length >= 6 &&
      narrow.buttons.every(
        (button) =>
          button.width > 0 &&
          button.left >= 0 &&
          button.right <= 390,
      ),
    "each group action must remain readable inside the narrow viewport",
  );
  assert(await group("aero-vault").isVisible());
  await check("dataset-selection-narrow-readable-and-visible");
  await page.setViewportSize({ width: 1440, height: 1100 });

  await load("dataset-selection-pending");
  const beforeDisabled = requests.length;
  assert.equal(await selectedCount(), 0);
  assert.deepEqual(await checkedNames(), []);
  assert.notEqual(await selection().getAttribute("disabled"), null);
  for (const source of ["snaplink", "aero-im", "aero-vault"]) {
    assert.equal(await groupAction(source, "select").isDisabled(), true);
    assert.equal(await groupAction(source, "clear").isDisabled(), true);
  }
  assert.equal(await checkbox("aero-vault.usage").isDisabled(), true);
  await groupAction("aero-vault", "select").dispatchEvent("click");
  await checkbox("aero-vault.usage").dispatchEvent("change");
  assert.equal(await selectedCount(), 0);
  assert.deepEqual(await checkedNames(), []);
  assert.equal(requests.length, beforeDisabled);
  await check("dataset-selection-disabled-state-never-sends");

  return count;
}
