import assert from "node:assert/strict";

// Published Iris, original pages/client, controlled local GET responses only.
export async function runVaultTenantSummaryScenarios({
  page,
  origin,
  requests,
  setScenario,
  checkpoint,
}) {
  const fixtureURL = `${origin}/browser-fixtures/vault-tenant-summary.html`;
  const dataset = "aero-vault.tenants";
  const card = () => page.locator(`[data-resource-dataset="${dataset}"]`);
  const rows = () =>
    card()
      .getByRole("list", { name: "Vault 来源报告的租户记录" })
      .locator("li");
  const scope = () => page.locator('[aria-label="本次读取范围"]');
  let visit = 0;
  let checkpoints = 0;
  async function check(name) {
    await checkpoint(`vault-tenant-${name}`);
    checkpoints += 1;
  }
  async function open(name, route = "resources") {
    setScenario(`vault-tenant-${name}`);
    // Case selects behavior; visit only forces a fresh document, never API semantics.
    await page.goto(
      `${fixtureURL}?case=${encodeURIComponent(name)}&visit=${++visit}#/${route}`,
      {
        waitUntil: "networkidle",
        timeout: 30000,
      },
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
  assert(text.includes("opaque-vault-tenant"));
  assert(text.includes("active（Vault 报告为活跃）"));
  assert(text.includes("不是 Snaplink 身份状态"));
  for (const metadata of [
    "aero-vault",
    "local",
    "7 （仅该来源）",
    "2026-10-16T09:00:00Z",
    "2026-10-16T09:01:00Z",
    "2099-01-01T00:00:00Z",
  ])
    assert(text.includes(metadata));
  assert.equal(await card().locator("button,a,input").count(), 0);
  assert.deepEqual(
    await page
      .locator("[data-resource-dataset]")
      .evaluateAll((nodes) =>
        nodes.map((node) => node.getAttribute("data-resource-dataset")),
      ),
    ["aero-vault.usage", "aero-vault.buckets", "aero-im.workspaces", dataset],
  );
  await check("active-source-fields");

  const beforeRefresh = requests.length;
  setScenario("vault-tenant-unknown");
  await page.getByRole("button", { name: "刷新资源摘要", exact: true }).click();
  await card()
    .getByText("unknown（Vault 未查到租户行）", { exact: true })
    .waitFor();
  assert.equal(requests.length - beforeRefresh, 2);
  assert.deepEqual(
    requests
      .slice(beforeRefresh)
      .map((item) => item.path)
      .sort(),
    ["/v1/account-datasets", "/v1/me/resources"],
  );
  assert((await card().innerText()).includes("本地投影可读"));
  await check("explicit-get-refresh-source-unknown");

  for (const [name, expected, visible] of [
    ["qualification-unknown", "本地读取资格：未知", true],
    ["denied", "读取被拒绝", false],
    ["source-denied", "读取被拒绝", false],
    ["malformed", "租户列表字段无效，未展示", false],
    ["unsupported", "不支持的租户状态（未展示原值）", true],
    ["empty", "本次投影未列出租户；不证明远端没有租户。", false],
    ["missing", "待同步", false],
    ["unavailable", "投影不可用", false],
  ]) {
    await open(name);
    text = await card().innerText();
    assert(text.includes(expected));
    assert.equal(text.includes("opaque-vault-tenant"), visible);
    if (name === "qualification-unknown")
      assert(text.includes("摘要连接未启用"));
    if (name === "malformed") assert(!text.includes("本次投影未列出租户"));
    await check(name);
  }
  await open("partial");
  text = await card().innerText();
  assert.equal(await rows().count(), 50);
  for (const expected of [
    "陈旧投影",
    "聚合结果不完整",
    "来源投影已截断",
    "其余未验证或展示",
    "不是来源总数",
    "unknown（Vault 未查到租户行）",
  ])
    assert(text.includes(expected));
  assert(!text.includes("unsupported-beyond-prefix"));
  await check("stale-partial-bounded-prefix");

  await open("healthy", "overview");
  assert((await card().innerText()).includes("opaque-vault-tenant"));
  assert.equal(
    requests.slice(start).filter((item) => item.path === "/v1/me/data").length,
    0,
  );
  await check("overview-shared-view");

  await open("healthy", "data");
  assert.equal(await card().count(), 0);
  const beforeSelect = requests.length;
  await choose("aero-vault.usage");
  assert.equal(requests.length, beforeSelect);
  await readByKeyboard();
  await scope().waitFor();
  assert.equal(
    await card().count(),
    0,
    "extra returned tenants must remain unselected",
  );
  const clear = page.getByRole("button", { name: "清除选择", exact: true });
  await clear.focus();
  await clear.press("Enter");
  await scope().waitFor({ state: "detached" });
  const beforeTenantSelect = requests.length;
  await choose(dataset);
  assert.equal(requests.length, beforeTenantSelect);
  await page.setViewportSize({ width: 390, height: 844 });
  await readByKeyboard();
  await card().getByText("opaque-vault-tenant", { exact: true }).waitFor();
  assert.equal(await page.locator("[data-resource-dataset]").count(), 1);
  assert.deepEqual(
    [...new URLSearchParams(requests.at(-1).query)],
    [
      ["dataset", dataset],
      ["consistency", "eventual"],
    ],
  );
  const diagnostic = page.getByText("本次投影元数据与读取边界", {
    exact: true,
  });
  await diagnostic.focus();
  await diagnostic.press("Enter");
  assert.equal(await page.locator("details").getAttribute("open"), "");
  assert(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
    "tenant rows and expanded diagnostics must fit 390px",
  );
  await check("selected-only-mobile-keyboard");
  const beforeClear = requests.length;
  await clear.focus();
  await clear.press("Enter");
  await scope().waitFor({ state: "detached" });
  assert.equal(await card().count(), 0);
  assert.equal(requests.length, beforeClear);
  await check("clear-does-not-read");
  await page.setViewportSize({ width: 1440, height: 1100 });

  await open("read-failure", "data");
  await choose(dataset);
  await readByKeyboard();
  await page.getByText("受控租户摘要读取故障", { exact: true }).waitFor();
  assert.equal(await card().count(), 0);
  const failedRead = requests.at(-1);
  const beforeRecovery = requests.length;
  setScenario("vault-tenant-healthy");
  await readByKeyboard();
  await card().getByText("opaque-vault-tenant", { exact: true }).waitFor();
  assert.equal(requests.length, beforeRecovery + 1);
  assert.equal(requests.at(-1).path, failedRead.path);
  assert.equal(requests.at(-1).query, failedRead.query);
  await check("failure-explicit-get-recovery");
  assert(
    requests
      .slice(start)
      .every(
        (item) =>
          item.scenario.startsWith("vault-tenant-") && item.method === "GET",
      ),
  );
  return checkpoints;
}
