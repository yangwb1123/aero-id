import { nextTick } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import JobDetails from "./JobDetails.vue";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testOtherAccountID,
  testReceiptID,
  unmountCommandTests,
} from "./commandTestFixtures";
vi.mock("@iris-ui-kit/vue", async () => {
  const { irisCommandTestStubs } = await import("./commandTestFixtures");
  return irisCommandTestStubs();
});
const childID = "01800000-0000-7000-8000-0000000000ab";
const key = `audit-export-continuation:${testReceiptID}`;
const parentPath = `/v1/sync/jobs/${testReceiptID}`;
const parent = (): JsonRecord => ({
  job_id: testReceiptID,
  job_type: "audit_export",
  status: "completed",
  account_id: testAccountID,
  tenant_id: "tenant-a",
  actor_uid: "original-initiator",
  result: { truncated: true, continuation_job_id: testReceiptID },
});
const child = (patch: JsonRecord = {}): JsonRecord => ({
  ...parent(),
  job_id: childID,
  idempotency_key: key,
  request: { audit_export_continuation_job_id: testReceiptID },
  ...patch,
});
const json = (data: JsonRecord, status = 200) =>
  new Response(JSON.stringify({ data }), { status });
function fixture() {
  let post = async () => {
    throw new Error("SQL https://private.invalid/token-do-not-display");
    return json({});
  };
  let page = async (_cursor?: string | null) =>
    json({ jobs: [child()], next_cursor: "" });
  let readChild = async () => json(child());
  let readParent = async () => json(parent());
  const calls: Array<{ path: string; method: string; cursor: string | null }> =
    [];
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "memory-fixture",
    (async (input, init) => {
      const url = new URL(String(input));
      calls.push({
        path: url.pathname,
        method: init!.method!,
        cursor: url.searchParams.get("cursor"),
      });
      if (url.pathname === parentPath) return readParent();
      if (url.pathname === "/v1/audit/export") return post();
      if (url.pathname === "/v1/sync/jobs") {
        expect(url.searchParams.get("limit")).toBe("50");
        expect(
          [...url.searchParams.keys()].every((name) =>
            ["cursor", "limit"].includes(name),
          ),
        ).toBe(true);
        return page(url.searchParams.get("cursor"));
      }
      if (url.pathname === `/v1/sync/jobs/${childID}`) return readChild();
      throw new Error("unexpected continuation recovery request");
    }) as typeof fetch,
  );
  return {
    client,
    calls,
    mount: () => mountCommandTest(JobDetails, { client, jobId: testReceiptID }),
    setPost: (fn: typeof post) => {
      post = fn;
    },
    setPage: (fn: typeof page) => {
      page = fn;
    },
    setChild: (fn: typeof readChild) => {
      readChild = fn;
    },
    setParent: (fn: typeof readParent) => {
      readParent = fn;
    },
  };
}
async function submit(item: ReturnType<ReturnType<typeof fixture>["mount"]>) {
  await flushCommandUI();
  commandButton(item.root, "导出下一有界窗口").click();
  await nextTick();
  const input = item.root.querySelector<HTMLInputElement>(
    "[data-audit-continuation-confirm]",
  )!;
  input.value = testReceiptID;
  input.dispatchEvent(new Event("input"));
  await nextTick();
  commandButton(item.root, "确认创建下一窗口").click();
  await flushCommandUI();
}
function childLink(root: HTMLElement) {
  return root.querySelector("[data-audit-continuation-child]");
}
beforeEach(() => {
  localStorage.clear();
  vi.spyOn(crypto.subtle, "digest").mockImplementation(
    async (_algorithm, data) => {
      const result = new Uint8Array(32);
      new Uint8Array(data as ArrayBuffer).forEach((byte, i) => {
        result[i % 32] = (result[i % 32] * 31 + byte) % 256;
      });
      return result.buffer;
    },
  );
});
afterEach(() => {
  unmountCommandTests();
  vi.restoreAllMocks();
});

describe("durable original-parent GET-only recovery", () => {
  it("lost creation reply -> refresh -> explicit original-list/keyset recovery -> verified original child link, without a second POST", async () => {
    const f = fixture();
    const first = f.mount();
    await submit(first);
    expect(first.root.textContent).toContain("创建结果未知");
    expect(first.root.textContent).not.toMatch(
      /SQL|private.invalid|token-do-not-display/,
    );
    expect(f.calls.map((item) => item.method)).toEqual(["GET", "POST"]);
    const retained = localStorage.getItem(Object.keys(localStorage)[0]);
    first.app.unmount();
    const refreshed = f.mount();
    await flushCommandUI();
    expect(localStorage.getItem(Object.keys(localStorage)[0])).toBe(retained);
    expect(childLink(refreshed.root)).toBeNull();
    expect(f.calls.map((item) => item.method)).toEqual(["GET", "POST", "GET"]);
    const cursor = "original/+?%&opaque=cursor";
    f.setPage(async (value) =>
      value === null
        ? json({ jobs: [{ job_id: testOtherAccountID }], next_cursor: cursor })
        : json({ jobs: [child()], next_cursor: "" }),
    );
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls.slice(3)).toEqual([
      { path: "/v1/sync/jobs", method: "GET", cursor: null },
      { path: "/v1/sync/jobs", method: "GET", cursor },
      { path: `/v1/sync/jobs/${childID}`, method: "GET", cursor: null },
    ]);
    expect(childLink(refreshed.root)?.getAttribute("href")).toBe(
      `#/jobs/${childID}`,
    );
    expect(f.calls.filter((r) => r.method === "POST")).toHaveLength(1);
  });
  it("known child recovery only GETs its original ID, even without new-create permission and after a parent read failure", async () => {
    const f = fixture();
    f.setPost(async () => json({ job_id: childID, status: "pending" }));
    f.setChild(async () => json(child({ actor_uid: "wrong-actor" })));
    const first = f.mount();
    await submit(first);
    expect(childLink(first.root)).toBeNull();
    first.app.unmount();
    f.setParent(
      async () =>
        new Response(
          JSON.stringify({
            error: { code: "sync.forbidden", message: "拒绝" },
          }),
          { status: 403 },
        ),
    );
    f.setChild(async () => json(child()));
    const refreshed = f.mount();
    refreshed.report.value!.capabilities.forEach((feature) => {
      if (feature.name === "audit.export")
        Object.assign(feature, { available: false, authorization: "denied" });
    });
    await flushCommandUI();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls.slice(before)).toEqual([
      { path: `/v1/sync/jobs/${childID}`, method: "GET", cursor: null },
    ]);
    expect(childLink(refreshed.root)).not.toBeNull();
    expect(
      refreshed.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
  });
  it("unknown scanning stops at three original pages, declares uncovered rows and does not authorize resubmission", async () => {
    const f = fixture();
    const item = f.mount();
    await submit(item);
    let pages = 0;
    f.setPage(async () =>
      json({
        jobs: Array.from({ length: 50 }, () => ({
          job_id: testOtherAccountID,
        })),
        next_cursor: `opaque-${++pages}`,
      }),
    );
    commandButton(item.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(pages).toBe(3);
    expect(
      f.calls.filter((r) => r.path === "/v1/sync/jobs").map((r) => r.cursor),
    ).toEqual([null, "opaque-1", "opaque-2"]);
    expect(item.root.textContent).toContain("后续未覆盖");
    expect(childLink(item.root)).toBeNull();
    expect(
      item.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
  });
  it.each([
    "empty",
    "nonmatch",
    "wrong-account",
    "wrong-actor",
    "wrong-parent",
    "malformed-page",
    "denied",
  ])(
    "distinguishes a read-only %s outcome without silently creating or adopting a child",
    async (kind) => {
      const f = fixture();
      const item = f.mount();
      await submit(item);
      f.setPage(async () => {
        if (kind === "denied")
          return new Response(
            JSON.stringify({
              error: { code: "forbidden", message: "SQL secret" },
            }),
            { status: 403 },
          );
        if (kind === "malformed-page") return json({ jobs: null });
        const jobs =
          kind === "empty"
            ? []
            : kind === "nonmatch"
              ? [{ job_id: testOtherAccountID }]
              : [
                  child(
                    kind === "wrong-account"
                      ? { account_id: testOtherAccountID }
                      : kind === "wrong-actor"
                        ? { actor_uid: "wrong" }
                        : {
                            request: {
                              audit_export_continuation_job_id:
                                testOtherAccountID,
                            },
                          },
                  ),
                ];
        return json({ jobs, next_cursor: "" });
      });
      commandButton(item.root, "仅 GET 核实原续窗").click();
      await flushCommandUI();
      expect(childLink(item.root)).toBeNull();
      expect(f.calls.filter((r) => r.method === "POST")).toHaveLength(1);
      expect(item.root.textContent).not.toContain("SQL secret");
      const expected =
        kind === "empty"
          ? "empty"
          : kind === "nonmatch"
            ? "not_found"
            : kind === "denied"
              ? "denied"
              : "failed";
      expect(
        item.root
          .querySelector("[data-audit-continuation]")
          ?.getAttribute("data-outcome"),
      ).toBe(expected);
    },
  );
  it("a mismatched or nil POST receipt stays unknown across refresh and never GETs a response alias", async () => {
    const f = fixture();
    f.setPost(async () =>
      json({
        id: childID,
        job_id: "00000000-0000-0000-0000-000000000000",
        status: "pending",
        download_url: "/v1/danger",
      }),
    );
    const item = f.mount();
    await submit(item);
    expect(f.calls.map((r) => r.path)).toEqual([
      parentPath,
      "/v1/audit/export",
    ]);
    expect(item.root.textContent).toContain("创建结果未知");
    expect(localStorage.length).toBe(1);
    expect(
      JSON.parse(localStorage.getItem(Object.keys(localStorage)[0])!)[0]
        .childID,
    ).toBeUndefined();
  });
  it("late list/body results cannot enter a different account/tenant view", async () => {
    const f = fixture();
    const item = f.mount();
    await submit(item);
    let release!: (value: Response) => void;
    f.setPage(
      () =>
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    commandButton(item.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    item.scope.value = item.scope.value!.replace(
      testAccountID,
      testOtherAccountID,
    );
    release(json({ jobs: [child()], next_cursor: "" }));
    await flushCommandUI();
    expect(childLink(item.root)).toBeNull();
    expect(
      f.calls.filter((r) => r.path === `/v1/sync/jobs/${childID}`),
    ).toEqual([]);
    expect(f.calls.filter((r) => r.method === "POST")).toHaveLength(1);
    expect(localStorage.length).toBe(1);
  });
});
