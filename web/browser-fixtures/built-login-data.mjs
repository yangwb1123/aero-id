import assert from "node:assert/strict";
import { createHash, randomBytes } from "node:crypto";

export const builtLoginScenario = "built-login-loopback";

const clientID = "aero-account-console-fixture";
const resource = "aero-id";
const scopes = ["openid", "profile", "account:read"];
const account = {
  account_id: "01800000-0000-7000-8000-000000000075",
  tenant_id: "built-login-tenant",
  home_region: "local",
  canonical_uid: "built-login-account",
  status: "active",
};
const profile = { display_name: "受控登录账户" };
const issuerPath = "/fixture-snaplink";
const discoveryPath = issuerPath + "/.well-known/openid-configuration";
const hostedPath = issuerPath + "/login";
const approvePath = issuerPath + "/approve";
const tokenPath = issuerPath + "/oauth/token";
const protectedPaths = [
  "/v1/me",
  "/v1/me/capabilities",
  "/v1/account-datasets",
  "/v1/me/overview",
];
const capability = (name, authorization, authorization_scope) => ({
  name,
  registered: true,
  enabled: true,
  available: authorization === "allowed",
  authorization,
  authorization_scope,
});
const random = () => randomBytes(32).toString("base64url");
const opaque43 = /^[A-Za-z0-9_-]{43}$/u;

const headers = { "cache-control": "no-store" };
const json = (value) => ({
  status: 200,
  headers,
  contentType: "application/json",
  body: JSON.stringify(value),
});

function exactParameters(params, expected, extras = []) {
  const keys = [...Object.keys(expected), ...extras].sort();
  assert(
    [...params.keys()].sort().join(",") === keys.join(",") &&
      params.size === keys.length,
    "unexpected fixture parameter set",
  );
  for (const [name, value] of Object.entries(expected))
    assert(params.get(name) === value, "fixture parameter binding failed");
}

function contentType(header) {
  return (header ?? "").split(";")[0].trim();
}

export function createBuiltLoginFixture(origin, artifacts) {
  const issuer = origin + issuerPath;
  const redirect = origin + "/";
  const accessToken = random();
  const code = random();
  const observations = [];
  const assetsSeen = new Set();
  const { replay, adminGovernance } = artifacts.lazyRouteAssets;
  assert(
    replay !== adminGovernance &&
      [replay, adminGovernance].every(
        (asset) =>
          artifacts.assets.get(asset)?.contentType === "text/javascript",
      ),
    "missing distinct production route scripts",
  );
  const api = new Map([
    ["/v1/me", () => ({ account, profile, sources: [], memberships: [] })],
    [
      "/v1/me/capabilities",
      () => ({
        schema_version: 1,
        ...account,
        issuer,
        client_id: clientID,
        authorization_version: "unsupported",
        local_region: "local",
        generated_at: new Date().toISOString(),
        partial: false,
        capabilities: [
          capability("account.self.read", "allowed", "self"),
          capability("audit.replay", "allowed", "global"),
          capability("audit.read", "denied", "global"),
          capability("system.config", "denied", "global"),
          capability("user.ban", "denied", "global"),
        ],
        datasets: [],
      }),
    ],
    ["/v1/account-datasets", () => ({ datasets: [] })],
    [
      "/v1/me/overview",
      () => ({
        account,
        profile,
        snapshots: [],
        consistency: "eventual",
        partial: false,
        generated_at: new Date().toISOString(),
        stale_datasets: [],
        source_errors: {},
      }),
    ],
  ]);
  let phase = "start";
  let pending;
  let verifier;
  let protectedReads = 0;
  const seenProtected = new Set();
  let protectedNavigation = "overview";
  let replayChunkRequests = 0;
  let adminChunkRequests = 0;
  let replayHandlerRequests = 0;
  let adminHandlerRequests = 0;

  function observe(stage, request, url) {
    observations.push({ stage, method: request.method, path: url.pathname });
  }

  function navigation(request, method) {
    assert(
      request.navigation && request.method === method,
      "unexpected fixture navigation",
    );
    assert(
      !request.headers.authorization,
      "bearer reached an OAuth navigation",
    );
  }

  function index(url, request) {
    navigation(request, "GET");
    if (url.search) {
      assert(phase === "code-issued", "unexpected fixture callback");
      exactParameters(url.searchParams, {
        code,
        state: pending.state,
        iss: issuer,
      });
      phase = "callback";
    } else if (phase === "start") {
      phase = "anonymous";
    } else {
      assert(phase === "reload", "unexpected clean app navigation");
      phase = "reloaded";
    }
    observe(phase, request, url);
    return {
      status: 200,
      headers,
      path: artifacts.index,
      contentType: "text/html",
    };
  }

  function runtimeConfig(url, request) {
    assert(
      !url.search && request.method === "GET",
      "unexpected fixture runtime configuration request",
    );
    assert(
      !request.headers.authorization,
      "bearer reached fixture runtime configuration",
    );
    return {
      status: 200,
      headers,
      contentType: "text/javascript",
      body: `window.__AERO_PLATFORM_CONFIG__ = ${JSON.stringify({
        snaplinkIssuer: issuer,
        snaplinkHostedLoginUrl: origin + hostedPath,
        snaplinkClientId: clientID,
        snaplinkResource: resource,
        snaplinkScopes: scopes,
        redirectUri: redirect,
        aeroIdApiBase: origin + "/v1",
      })};`,
    };
  }

  function discovery(url, request) {
    assert(
      !url.search && request.method === "GET",
      "unexpected discovery request",
    );
    assert(
      !request.headers.authorization && !request.headers.cookie,
      "unexpected discovery credentials",
    );
    assert(
      phase === "anonymous" || phase === "callback",
      "unexpected discovery lifetime",
    );
    phase = phase === "anonymous" ? "discovered" : "callback-discovered";
    observe(phase, request, url);
    return json({
      issuer,
      authorization_endpoint: origin + issuerPath + "/auth/login",
      token_endpoint: origin + tokenPath,
      code_challenge_methods_supported: ["S256"],
    });
  }

  function hostedLogin(url, request) {
    navigation(request, "GET");
    assert(phase === "discovered", "unexpected Hosted Login lifetime");
    exactParameters(
      url.searchParams,
      {
        client_id: clientID,
        redirect_uri: redirect,
        response_type: "code",
        resource,
        scope: scopes.join(" "),
        code_challenge_method: "S256",
      },
      ["state", "nonce", "code_challenge"],
    );
    pending = {
      state: url.searchParams.get("state"),
      nonce: url.searchParams.get("nonce"),
      challenge: url.searchParams.get("code_challenge"),
    };
    assert(
      new Set(Object.values(pending)).size === 3 &&
        Object.values(pending).every((value) => opaque43.test(value)),
      "invalid synthetic authorization proof",
    );
    phase = "hosted";
    observe(phase, request, url);
    return {
      status: 200,
      headers,
      contentType: "text/html; charset=utf-8",
      body: `<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8"><title>受控 Hosted Login</title><link rel="icon" href="data:,"></head><body>
        <h1>受控 Hosted Login</h1>
        <form method="post" action="${approvePath}">
          <button name="decision" value="continue" type="submit">继续受控登录</button>
        </form></body></html>`,
    };
  }

  function approve(url, request) {
    navigation(request, "POST");
    assert(!url.search && phase === "hosted", "unexpected approval lifetime");
    assert(
      contentType(request.headers["content-type"]) ===
        "application/x-www-form-urlencoded",
      "unexpected approval encoding",
    );
    exactParameters(new URLSearchParams(request.body), {
      decision: "continue",
    });
    phase = "code-issued";
    observe(phase, request, url);
    const callback = new URL(redirect);
    callback.search = new URLSearchParams({
      code,
      state: pending.state,
      iss: issuer,
    });
    // Playwright's Chromium route skips HTTP redirect targets. This fixture
    // uses the Hosted Login document to start a fresh, guarded navigation.
    return {
      status: 200,
      headers: { ...headers, "referrer-policy": "no-referrer" },
      contentType: "text/html; charset=utf-8",
      body: `<!doctype html><html lang="zh-CN"><head><meta charset="UTF-8"><title>正在返回控制台</title>
        <link rel="icon" href="data:,"></head><body>
        <script>window.location.replace(${JSON.stringify(callback.href)});</script>
        </body></html>`,
    };
  }

  function token(url, request) {
    assert(
      !url.search &&
        request.method === "POST" &&
        phase === "callback-discovered",
      "unexpected or repeated token exchange",
    );
    assert(
      !request.headers.authorization && !request.headers.cookie,
      "unexpected token exchange credentials",
    );
    assert(
      contentType(request.headers["content-type"]) ===
        "application/x-www-form-urlencoded",
      "unexpected token encoding",
    );
    const form = new URLSearchParams(request.body);
    exactParameters(
      form,
      {
        grant_type: "authorization_code",
        code,
        client_id: clientID,
        redirect_uri: redirect,
        resource,
      },
      ["code_verifier"],
    );
    verifier = form.get("code_verifier");
    assert(
      opaque43.test(verifier) &&
        createHash("sha256").update(verifier).digest("base64url") ===
          pending.challenge,
      "synthetic PKCE challenge mismatch",
    );
    phase = "token-issued";
    observe(phase, request, url);
    return json({
      access_token: accessToken,
      token_type: "Bearer",
      expires_in: 300,
      scope: scopes.join(" "),
    });
  }

  function protectedRead(url, request) {
    assert(
      phase === "token-issued" && request.method === "GET",
      "unexpected protected fixture request",
    );
    assert(
      request.headers.authorization === `Bearer ${accessToken}`,
      "protected fixture bearer mismatch",
    );
    assert(
      !request.headers["idempotency-key"] && !request.body,
      "protected fixture read carries a command",
    );
    exactParameters(
      url.searchParams,
      url.pathname === "/v1/me/overview" ? { consistency: "eventual" } : {},
    );
    protectedReads++;
    seenProtected.add(url.pathname);
    observe("protected-read", request, url);
    return json({ data: api.get(url.pathname)() });
  }

  function response(url, request) {
    assert(url.origin === origin, "unexpected OAuth fixture origin");
    if (url.pathname === "/") return index(url, request);
    if (url.pathname === "/runtime-config.js")
      return runtimeConfig(url, request);
    if (url.pathname === discoveryPath) return discovery(url, request);
    if (url.pathname === hostedPath) return hostedLogin(url, request);
    if (url.pathname === approvePath) return approve(url, request);
    if (url.pathname === tokenPath) return token(url, request);
    if (api.has(url.pathname)) return protectedRead(url, request);
    if (/^\/v1\/audit\/replays(?:\/|$)/u.test(url.pathname)) {
      replayHandlerRequests++;
      assert.fail("opening the Replay route must not call its handlers");
    }
    if (/^\/v1\/admin(?:\/|$)/u.test(url.pathname)) {
      adminHandlerRequests++;
      assert.fail("denied Admin Governance requested a handler");
    }
    const asset = artifacts.assets.get(url.pathname);
    assert(asset, "unexpected fixture path");
    assert(
      !url.search && request.method === "GET" && !request.headers.authorization,
      "unexpected fixture asset request",
    );
    if (url.pathname === replay) {
      replayChunkRequests++;
      assert(
        phase === "token-issued" && protectedNavigation === "replay",
        "Replay code requested outside its admitted navigation",
      );
    }
    if (url.pathname === adminGovernance) {
      adminChunkRequests++;
      assert.fail("denied Admin Governance requested its code");
    }
    assetsSeen.add(url.pathname);
    return { status: 200, headers, ...asset };
  }

  function assertNoProtectedRouteEffects() {
    assert(
      adminChunkRequests === 0 &&
        adminHandlerRequests === 0 &&
        replayHandlerRequests === 0,
      "protected route attempted unexpected code or handler access",
    );
  }

  return {
    response,
    account,
    pendingKey: `aero-platform-console:pkce:${clientID}`,
    browserSecrets: () =>
      [accessToken, code, ...Object.values(pending ?? {}), verifier].filter(
        Boolean,
      ),
    beginReplayNavigation() {
      assert(
        phase === "token-issued" &&
          protectedNavigation === "overview" &&
          protectedPaths.every((path) => seenProtected.has(path)),
        "built overview did not make all scoped reads",
      );
      assert(
        assetsSeen.size >= 2,
        "built app scripts and styles were not fetched",
      );
      assert.equal(replayChunkRequests, 0, "Replay loaded before navigation");
      protectedNavigation = "replay";
    },
    beginDeniedAdminDeepLink() {
      assert(
        protectedNavigation === "replay" && assetsSeen.has(replay),
        "admitted Replay did not load its production script",
      );
      protectedNavigation = "admin-deep-link";
    },
    verifyDeniedAdminDeepLink() {
      assert(
        protectedNavigation === "admin-deep-link",
        "expected a denied Admin Governance deep link",
      );
      assertNoProtectedRouteEffects();
      protectedNavigation = "verified";
    },
    beginReload() {
      assert(
        phase === "token-issued" && protectedNavigation === "verified",
        "complete scoped navigation before reload",
      );
      phase = "reload";
      return protectedReads;
    },
    failureEvidence: () => ({
      phase,
      protected_navigation: protectedNavigation,
      observations,
    }),
    complete(beforeReload) {
      assert(
        phase === "reloaded" &&
          protectedNavigation === "verified" &&
          protectedReads === beforeReload,
        "reload attempted bearer recovery",
      );
      assertNoProtectedRouteEffects();
      return {
        evidence_layer: "production browser build with synthetic OAuth",
        pkce_s256_bound: true,
        token_exchanges: observations.filter(
          ({ stage }) => stage === "token-issued",
        ).length,
        protected_reads: protectedReads,
        built_assets_read: assetsSeen.size,
        replay_code_loaded_after_navigation: true,
        admin_governance_code_requested: false,
        admin_governance_handlers_requested: false,
        replay_handlers_requested: false,
        observations,
      };
    },
  };
}
