import { createHash } from "node:crypto";
import { JSDOM } from "jsdom";
import { describe, expect, it } from "vitest";
import { createBuiltLoginFixture } from "./built-login-data.mjs";

const origin = "http://127.0.0.1:51234";
const clientID = "aero-account-console-fixture";
const issuer = origin + "/fixture-snaplink";
const verifier = "v".repeat(43);
const state = "s".repeat(43);
const nonce = "n".repeat(43);
const form = "application/x-www-form-urlencoded";
const lazyRouteAssets = {
  replay: "/assets/ReplaysPage-fixture.js",
  adminGovernance: "/assets/AdminGovernancePage-fixture.js",
};

function fixture() {
  const created = createBuiltLoginFixture(origin, {
    index: "/tmp/fixture-build/index.html",
    lazyRouteAssets,
    assets: new Map([
      [
        "/assets/index-generate.js",
        {
          contentType: "text/javascript",
          path: "/tmp/fixture-build/assets/index-generate.js",
        },
      ],
      [
        "/assets/index-generate.css",
        {
          contentType: "text/css",
          path: "/tmp/fixture-build/assets/index-generate.css",
        },
      ],
      ...Object.values(lazyRouteAssets).map((asset) => [
        asset,
        { contentType: "text/javascript", path: "/tmp/fixture-build" + asset },
      ]),
    ]),
  });
  const request = (url, options = {}) =>
    created.response(new URL(url, origin), {
      method: "GET",
      navigation: false,
      headers: {},
      body: null,
      ...options,
    });
  return { created, request };
}

function authorize(request) {
  request("/", { navigation: true });
  request(issuer + "/.well-known/openid-configuration");
  const login = new URL(issuer + "/login");
  login.search = new URLSearchParams({
    client_id: clientID,
    redirect_uri: origin + "/",
    response_type: "code",
    resource: "aero-id",
    scope: "openid profile account:read",
    state,
    nonce,
    code_challenge: createHash("sha256").update(verifier).digest("base64url"),
    code_challenge_method: "S256",
  });
  const hosted = request(login, { navigation: true });
  const page = new JSDOM(Buffer.from(hosted.body), {
    contentType: hosted.contentType,
  });
  try {
    expect(page.window.document.querySelector("h1").textContent).toBe(
      "受控 Hosted Login",
    );
    expect(page.window.document.querySelector("button").textContent).toBe(
      "继续受控登录",
    );
  } finally {
    page.window.close();
  }
  const approval = request(issuer + "/approve", {
    navigation: true,
    method: "POST",
    headers: { "content-type": form },
    body: "decision=continue",
  });
  expect(approval.status).toBe(200);
  expect(approval.headers.location).toBeUndefined();
  const url = /window\.location\.replace\(("[^"]+")\);/u.exec(approval.body);
  expect(Boolean(url)).toBe(true);
  const callback = new URL(JSON.parse(url[1]));
  expect(callback.origin).toBe(origin);
  const code = callback.searchParams.get("code");
  request(callback, { navigation: true });
  request(issuer + "/.well-known/openid-configuration");
  return (pkce = verifier) =>
    request(issuer + "/oauth/token", {
      method: "POST",
      headers: { "content-type": form },
      body: new URLSearchParams({
        grant_type: "authorization_code",
        code,
        client_id: clientID,
        redirect_uri: origin + "/",
        resource: "aero-id",
        code_verifier: pkce,
      }).toString(),
    });
}

function openScopedOverview(request, token) {
  request("/assets/index-generate.js");
  request("/assets/index-generate.css");
  const headers = { authorization: `Bearer ${token}` };
  const me = JSON.parse(request("/v1/me", { headers }).body).data;
  const report = JSON.parse(
    request("/v1/me/capabilities", { headers }).body,
  ).data;
  request("/v1/account-datasets", { headers });
  request("/v1/me/overview?consistency=eventual", { headers });
  return { me, report, headers };
}

describe("built browser OAuth fixture", () => {
  it("issues one valid PKCE exchange, allows scoped API reads, and blocks recovery on reload", () => {
    const { created, request } = fixture();
    expect(() => request("/v1/me")).toThrow(
      "unexpected protected fixture request",
    );
    const exchange = authorize(request);
    expect(() => exchange("x".repeat(43))).toThrow(
      "synthetic PKCE challenge mismatch",
    );
    const token = JSON.parse(exchange().body).access_token;
    expect(() => exchange()).toThrow("unexpected or repeated token exchange");
    expect(() => request("/v1/me")).toThrow(
      "protected fixture bearer mismatch",
    );
    const { me, report, headers } = openScopedOverview(request, token);
    expect(me.account.account_id).toBe(report.account_id);
    expect(me.account.tenant_id).toBe(report.tenant_id);
    expect(report.issuer).toBe(issuer);
    expect(report.client_id).toBe(clientID);
    expect(report.capabilities).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ name: "audit.replay", available: true }),
        ...["audit.read", "system.config", "user.ban"].map((name) =>
          expect.objectContaining({
            name,
            authorization: "denied",
            available: false,
          }),
        ),
      ]),
    );
    created.beginReplayNavigation();
    request(lazyRouteAssets.replay);
    created.beginDeniedAdminDeepLink();
    created.verifyDeniedAdminDeepLink();
    const before = created.beginReload();
    request("/", { navigation: true });
    expect(() => request("/v1/me", { headers })).toThrow(
      "unexpected protected fixture request",
    );
    const evidence = created.complete(before);
    expect(evidence.token_exchanges).toBe(1);
    expect(evidence.protected_reads).toBe(4);
    expect(evidence.replay_code_loaded_after_navigation).toBe(true);
    expect(evidence.admin_governance_code_requested).toBe(false);
    expect(evidence.admin_governance_handlers_requested).toBe(false);
    expect(evidence.replay_handlers_requested).toBe(false);
    expect(JSON.stringify(evidence).includes(token)).toBe(false);
    expect(JSON.stringify(evidence).includes(state)).toBe(false);
    expect(JSON.stringify(evidence).includes(verifier)).toBe(false);
    expect(evidence.observations.every(({ path }) => !path.includes("?"))).toBe(
      true,
    );
  });

  it("rejects Replay prefetch and does not accept navigation before scoped reads", () => {
    const { created, request } = fixture();
    expect(() => created.beginReplayNavigation()).toThrow(
      "built overview did not make all scoped reads",
    );
    expect(() => request(lazyRouteAssets.replay)).toThrow(
      "Replay code requested outside its admitted navigation",
    );
    const token = JSON.parse(authorize(request)().body).access_token;
    openScopedOverview(request, token);
    expect(() => created.beginReplayNavigation()).toThrow(
      "Replay loaded before navigation",
    );
  });

  it.each([
    [
      lazyRouteAssets.adminGovernance,
      "GET",
      "denied Admin Governance requested its code",
    ],
    [
      "/v1/admin/audit-log",
      "GET",
      "denied Admin Governance requested a handler",
    ],
    [
      "/v1/audit/replays",
      "POST",
      "opening the Replay route must not call its handlers",
    ],
  ])(
    "rejects unexpected %s for a scoped navigation",
    (path, method, message) => {
      const { created, request } = fixture();
      const token = JSON.parse(authorize(request)().body).access_token;
      openScopedOverview(request, token);
      created.beginReplayNavigation();
      expect(() => created.beginDeniedAdminDeepLink()).toThrow(
        "admitted Replay did not load its production script",
      );
      request(lazyRouteAssets.replay);
      created.beginDeniedAdminDeepLink();
      expect(() => request(path, { method })).toThrow(message);
      expect(() => created.verifyDeniedAdminDeepLink()).toThrow(
        "protected route attempted unexpected code or handler access",
      );
    },
  );

  it("rejects unknown paths, foreign origins and query parameters on static artifacts", () => {
    const { request } = fixture();
    expect(() => request("http://127.0.0.1:51235/runtime-config.js")).toThrow(
      "unexpected OAuth fixture origin",
    );
    expect(() => request("/src/main.ts")).toThrow("unexpected fixture path");
    expect(() => request("/assets/not-emitted.js")).toThrow(
      "unexpected fixture path",
    );
    expect(() => request("/assets/index-generate.js?key=value")).toThrow(
      "unexpected fixture asset request",
    );
  });
});
