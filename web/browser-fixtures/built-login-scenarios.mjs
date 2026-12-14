import assert from "node:assert/strict";
import { join } from "node:path";
import vue from "@vitejs/plugin-vue";
import { build } from "vite";
import { builtLoginScenario } from "./built-login-data.mjs";

const assetTypes = {
  js: "text/javascript",
  css: "text/css",
  svg: "image/svg+xml",
  png: "image/png",
  woff2: "font/woff2",
};

export async function buildLoginArtifacts(root, profile) {
  const outDir = join(profile, "built-login");
  const oldNodeEnv = process.env.NODE_ENV;
  let result;
  try {
    process.env.NODE_ENV = "production";
    result = await build({
      root,
      configFile: false,
      envDir: false,
      envPrefix: [],
      mode: "production",
      plugins: [vue()],
      build: { outDir, emptyOutDir: false },
    });
  } finally {
    if (oldNodeEnv === undefined) delete process.env.NODE_ENV;
    else process.env.NODE_ENV = oldNodeEnv;
  }
  const assets = new Map();
  const lazyRouteAssets = {};
  for (const bundle of Array.isArray(result) ? result : [result]) {
    for (const item of bundle.output) {
      const { fileName } = item;
      if (!fileName.startsWith("assets/")) continue;
      const match = /^assets\/[A-Za-z0-9_.-]+\.([a-z0-9]+)$/u.exec(fileName);
      assert(
        match && Object.hasOwn(assetTypes, match[1]),
        "unexpected production asset type",
      );
      assets.set("/" + fileName, {
        path: join(outDir, fileName),
        contentType: assetTypes[match[1]],
      });
      if (item.type !== "chunk" || !item.isDynamicEntry) continue;
      if (item.facadeModuleId?.endsWith("/src/pages/ReplaysPage.vue"))
        lazyRouteAssets.replay = "/" + fileName;
      if (item.facadeModuleId?.endsWith("/src/pages/AdminGovernancePage.vue"))
        lazyRouteAssets.adminGovernance = "/" + fileName;
    }
  }
  assert(assets.size >= 2, "missing compiled application assets");
  return { index: join(outDir, "index.html"), assets, lazyRouteAssets };
}

async function cleanBrowserState(page, fixture, hash) {
  return page.evaluate(
    ({ pendingKey, privateValues, hash }) => {
      const containsPrivateValue = (value) =>
        privateValues.some((secret) => value?.includes(secret));
      const storageClean = [localStorage, sessionStorage].every((storage) =>
        Array.from({ length: storage.length }, (_, index) =>
          storage.key(index),
        ).every(
          (key) =>
            !containsPrivateValue(key) &&
            !containsPrivateValue(storage.getItem(key)),
        ),
      );
      return {
        callback_url_clean:
          location.pathname === "/" &&
          location.search === "" &&
          location.hash === hash,
        oauth_pending_removed: sessionStorage.getItem(pendingKey) === null,
        web_storage_has_no_oauth_material: storageClean,
        overview_dom_has_no_oauth_material: !containsPrivateValue(
          document.documentElement.innerHTML,
        ),
      };
    },
    {
      pendingKey: fixture.pendingKey,
      privateValues: fixture.browserSecrets(),
      hash,
    },
  );
}

export async function runBuiltLoginScenario({
  page,
  origin,
  fixture,
  setScenario,
  checkpoint,
}) {
  setScenario(builtLoginScenario);
  const login = page.getByRole("heading", {
    name: "统一账户控制台",
    exact: true,
  });
  const overview = page.getByRole("heading", { name: "账户概览", exact: true });
  await page.goto(`${origin}/#/overview`, { waitUntil: "domcontentloaded" });
  await login.waitFor();
  await page
    .getByRole("button", { name: "使用 Snaplink 登录", exact: true })
    .click();
  await page
    .getByRole("heading", { name: "受控 Hosted Login", exact: true })
    .waitFor();
  await page.getByRole("button", { name: "继续受控登录", exact: true }).click();
  await overview.waitFor();
  await page.getByText("Snaplink 已认证", { exact: true }).waitFor();
  const accountContext = page.locator('[aria-label="本次投影账户范围"]');
  await accountContext
    .getByText(fixture.account.account_id, { exact: true })
    .waitFor();
  await accountContext
    .getByText(fixture.account.tenant_id, { exact: true })
    .waitFor();
  const browserEvidence = await cleanBrowserState(page, fixture, "#/overview");
  assert(
    Object.values(browserEvidence).every(Boolean),
    "production callback retained OAuth material",
  );
  await checkpoint("built-app-synthetic-oauth-overview");

  fixture.beginReplayNavigation();
  const replay = page.getByRole("heading", {
    name: "审计 Replay",
    exact: true,
  });
  await page.getByRole("button", { name: "审计 Replay", exact: true }).click();
  await replay.waitFor();
  await page
    .getByRole("button", { name: "执行 Forensic 重建", exact: true })
    .waitFor();
  assert(
    Object.values(await cleanBrowserState(page, fixture, "#/replays")).every(
      Boolean,
    ),
    "admitted Replay did not preserve clean authenticated navigation",
  );
  fixture.beginDeniedAdminDeepLink();
  await checkpoint("built-app-admitted-replay-import");

  const admin = page.locator(
    '[data-iris-nav-item][data-key="admin-governance"]',
  );
  assert(
    await admin.isDisabled(),
    "Admin Governance unexpectedly admitted in menus",
  );
  await page.evaluate(() => {
    window.location.hash = "#/admin-governance";
  });
  await page
    .getByText("当前页面不可用。能力状态是提示", { exact: false })
    .waitFor();
  assert.equal(await replay.count(), 0);
  assert.equal(
    await page
      .getByRole("heading", { name: "管理员治理", exact: true })
      .count(),
    0,
  );
  assert(
    Object.values(
      await cleanBrowserState(page, fixture, "#/admin-governance"),
    ).every(Boolean),
    "denied Admin Governance deep link did not preserve clean navigation",
  );
  fixture.verifyDeniedAdminDeepLink();
  await checkpoint("built-app-denied-admin-governance-deep-link");

  await page.getByRole("button", { name: "账户概览", exact: true }).click();
  await overview.waitFor();
  const beforeReload = fixture.beginReload();
  await page.reload({ waitUntil: "networkidle" });
  await login.waitFor();
  assert.equal(await overview.count(), 0);
  return {
    ...fixture.complete(beforeReload),
    ...browserEvidence,
    reload_returns_to_login: true,
  };
}
