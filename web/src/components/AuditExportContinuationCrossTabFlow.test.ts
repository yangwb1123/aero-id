import { nextTick } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import JobDetails from "./JobDetails.vue";
import {
  auditContinuationHash,
  auditContinuationKey,
  auditParentBinding,
} from "./auditExportContinuation";
import {
  auditContinuationStorageKey,
  loadAuditContinuationPointers as load,
  saveAuditContinuationPointer as save,
  type AuditContinuationPointer,
} from "./auditExportContinuationStorage";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testReceiptID,
  testScope,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { irisCommandTestStubs } = await import("./commandTestFixtures");
  return irisCommandTestStubs();
});
const parentA = testReceiptID;
const parentB = "01800000-0000-7000-8000-000000000004";
const childA = "01800000-0000-7000-8000-0000000000ab";
const childB = "01800000-0000-7000-8000-0000000000ac";
const parent = (id: string): JsonRecord => ({
  job_id: id,
  job_type: "audit_export",
  status: "completed",
  account_id: testAccountID,
  tenant_id: "tenant-a",
  actor_uid: "original-initiator",
  result: { truncated: true, continuation_job_id: id },
});
const child = (parentID: string, childID: string): JsonRecord => ({
  ...parent(parentID),
  job_id: childID,
  idempotency_key: auditContinuationKey(parentID),
  request: { audit_export_continuation_job_id: parentID },
});
const json = (data: JsonRecord) =>
  new Response(JSON.stringify({ data }), { status: 200 });
async function pointer(
  parentID: string,
  childID?: string,
): Promise<AuditContinuationPointer> {
  return {
    parentID,
    key: auditContinuationKey(parentID),
    bindingHash: await auditParentBinding(parent(parentID), parentID),
    disposition: "submitted",
    ...(childID ? { childID } : {}),
  };
}
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}
function fixture() {
  let post = async () => {
    throw new Error("unexpected POST; fixture already has submitted jobs");
    return json({});
  };
  let readChild = async (id: string) =>
    json(id === childA ? child(parentA, childA) : child(parentB, childB));
  const calls: Array<{ path: string; method: string; cursor: string | null }> =
    [];
  const cursor = "original/+?%&opaque=cursor";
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
      if (url.pathname === "/v1/audit/export") {
        expect(JSON.parse(String(init?.body))).toEqual({
          continuation_job_id: parentA,
          idempotency_key: auditContinuationKey(parentA),
        });
        return post();
      }
      if (url.pathname === "/v1/sync/jobs") {
        expect(url.searchParams.get("limit")).toBe("50");
        return json({
          jobs: url.searchParams.has("cursor")
            ? [child(parentB, childB)]
            : [child(parentA, childA)],
          next_cursor: url.searchParams.has("cursor") ? "" : cursor,
        });
      }
      const id = url.pathname.split("/").at(-1)!;
      if ([parentA, parentB].includes(id)) return json(parent(id));
      if ([childA, childB].includes(id)) return readChild(id);
      throw new Error("unexpected GET path");
    }) as typeof fetch,
  );
  return {
    calls,
    cursor,
    mount: (id = parentA) =>
      mountCommandTest(JobDetails, { client, jobId: id }),
    setPost: (fn: typeof post) => {
      post = fn;
    },
    setChild: (fn: typeof readChild) => {
      readChild = fn;
    },
  };
}
type Mounted = ReturnType<ReturnType<typeof fixture>["mount"]>;
async function submit(item: Mounted, beforeConfirm = () => {}) {
  await flushCommandUI();
  commandButton(item.root, "导出下一有界窗口").click();
  await nextTick();
  const input = item.root.querySelector<HTMLInputElement>(
    "[data-audit-continuation-confirm]",
  )!;
  input.value = parentA;
  input.dispatchEvent(new Event("input"));
  await nextTick();
  beforeConfirm();
  commandButton(item.root, "确认创建下一窗口").click();
  await flushCommandUI();
}
const link = (root: HTMLElement) =>
  root.querySelector("[data-audit-continuation-child]")?.getAttribute("href");
const entries = () =>
  Object.keys(localStorage)
    .sort()
    .map((key) => [key, localStorage.getItem(key)]);
function interleave(
  hash: string,
  a: AuditContinuationPointer,
  b: AuditContinuationPointer,
) {
  const get = Storage.prototype.getItem;
  let armed = true;
  let bCommitted = false;
  const read = vi
    .spyOn(Storage.prototype, "getItem")
    .mockImplementation(function (this: Storage, key: string) {
      const captured = get.call(this, key);
      if (armed && key === auditContinuationStorageKey(hash)) {
        armed = false;
        // The independent tab's durable submitted pointer, not a second call
        // to the mounted handler. B's entire save/readback completes inside
        // A's paused atomic read, exactly as in the historical reproduction.
        save(localStorage, hash, b);
        expect(load(localStorage, hash)).toContainEqual(b);
        bCommitted = true;
      }
      return captured;
    });
  try {
    save(localStorage, hash, a);
  } catch (reason) {
    expect(reason).toBeInstanceOf(Error);
  } finally {
    read.mockRestore();
  }
  expect(bCommitted).toBe(true);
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

describe("cross-tab persistence -> remount -> original real-client GET-only flow", () => {
  it("keeps the other submitted unknown parent across the stale read, then recovers BOTH parents without POST", async () => {
    const f = fixture();
    const old = f.mount(parentB);
    await flushCommandUI();
    const hash = await auditContinuationHash(testScope);
    interleave(hash, await pointer(parentA), await pointer(parentB));
    old.app.unmount();
    const refreshed = f.mount(parentB);
    await flushCommandUI();
    expect(
      refreshed.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
    expect(link(refreshed.root)).toBeUndefined();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls.slice(before)).toEqual([
      { path: "/v1/sync/jobs", method: "GET", cursor: null },
      { path: "/v1/sync/jobs", method: "GET", cursor: f.cursor },
      { path: `/v1/sync/jobs/${childB}`, method: "GET", cursor: null },
    ]);
    expect(link(refreshed.root)).toBe(`#/jobs/${childB}`);
    const other = f.mount(parentA);
    await flushCommandUI();
    expect(
      other.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
    commandButton(other.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(link(other.root)).toBe(`#/jobs/${childA}`);
    expect(load(localStorage, hash)).toEqual([
      await pointer(parentA, childA),
      await pointer(parentB, childB),
    ]);
    expect(f.calls.every((call) => call.method === "GET")).toBe(true);
  });
  it("a stale unknown cannot remove a known child: after remount only that exact child GET is used", async () => {
    const f = fixture();
    const hash = await auditContinuationHash(testScope);
    save(localStorage, hash, await pointer(parentB));
    save(localStorage, hash, await pointer(parentA));
    const old = f.mount();
    await flushCommandUI();
    interleave(hash, await pointer(parentA), await pointer(parentA, childA));
    old.app.unmount();
    const refreshed = f.mount();
    await flushCommandUI();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls.slice(before)).toEqual([
      { path: `/v1/sync/jobs/${childA}`, method: "GET", cursor: null },
    ]);
    expect(link(refreshed.root)).toBe(`#/jobs/${childA}`);
    expect(load(localStorage, hash)).toContainEqual(await pointer(parentB));
    expect(f.calls.every((call) => call.method === "GET")).toBe(true);
  });
  it("retains an admitted late child after unmount interleaved with another parent, without adopting or GETting until explicit refresh recovery", async () => {
    const f = fixture();
    const held = deferred<Response>();
    f.setPost(() => held.promise);
    const first = f.mount();
    await submit(first);
    expect(f.calls.map((call) => call.method)).toEqual(["GET", "POST"]);
    first.app.unmount();
    const hash = await auditContinuationHash(testScope);
    const other = await pointer(parentB);
    const set = Storage.prototype.setItem;
    let armed = true;
    const write = vi
      .spyOn(Storage.prototype, "setItem")
      .mockImplementation(function (this: Storage, key: string, raw: string) {
        if (armed) {
          armed = false;
          save(localStorage, hash, other);
        }
        set.call(this, key, raw);
      });
    held.resolve(json({ job_id: childA, status: "pending" }));
    await flushCommandUI();
    write.mockRestore();
    expect(armed).toBe(false);
    expect(f.calls.map((call) => call.method)).toEqual(["GET", "POST"]);
    expect(load(localStorage, hash)).toEqual([
      await pointer(parentA, childA),
      other,
    ]);
    const refreshed = f.mount();
    await flushCommandUI();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls.slice(before)).toEqual([
      { path: `/v1/sync/jobs/${childA}`, method: "GET", cursor: null },
    ]);
    expect(link(refreshed.root)).toBe(`#/jobs/${childA}`);
    expect(f.calls.filter((call) => call.method === "POST")).toHaveLength(1);
  });
  it("a late POST receipt conflicting with another tab's known child leaves a durable conflict, never silently choosing the stored child", async () => {
    const f = fixture();
    const held = deferred<Response>();
    f.setPost(() => held.promise);
    const first = f.mount();
    await submit(first);
    const hash = await auditContinuationHash(testScope);
    save(localStorage, hash, await pointer(parentA, childB));
    const original = entries();
    held.resolve(json({ job_id: childA, status: "pending" }));
    await flushCommandUI();
    expect(link(first.root)).toBeUndefined();
    expect(first.root.textContent).toContain("不采用任一 child");
    expect(localStorage.getItem(auditContinuationStorageKey(hash))).toBe(
      JSON.stringify([{ disposition: "conflict" }]),
    );
    expect(entries()).toEqual(expect.arrayContaining(original));
    expect(f.calls.map((call) => call.method)).toEqual(["GET", "POST"]);
    first.app.unmount();
    const refreshed = f.mount();
    await flushCommandUI();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls).toHaveLength(before);
    expect(link(refreshed.root)).toBeUndefined();
    expect(
      refreshed.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
  });
  it("does not silently adopt a child when a conflict becomes durable during its GET, or after remount", async () => {
    const f = fixture();
    const hash = await auditContinuationHash(testScope);
    save(localStorage, hash, await pointer(parentA, childA));
    const original = entries();
    const held = deferred<Response>();
    f.setChild(() => held.promise);
    const first = f.mount();
    await flushCommandUI();
    commandButton(first.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    const conflict = await pointer(parentA, childB);
    expect(() => save(localStorage, hash, conflict)).toThrow();
    held.resolve(json(child(parentA, childA)));
    await flushCommandUI();
    expect(link(first.root)).toBeUndefined();
    expect(entries()).toEqual(expect.arrayContaining(original));
    first.app.unmount();
    const refreshed = f.mount();
    await flushCommandUI();
    expect(
      refreshed.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
    const before = f.calls.length;
    commandButton(refreshed.root, "仅 GET 核实原续窗").click();
    await flushCommandUI();
    expect(f.calls).toHaveLength(before);
    expect(link(refreshed.root)).toBeUndefined();
    expect(refreshed.root.textContent).toContain("保留原指针");
    expect(f.calls.every((call) => call.method === "GET")).toBe(true);
  });
  it.each(["corrupt", "legacy", "quota", "dropped", "capacity", "scan-budget"])(
    "%s appearing after the dialog opens blocks POST and preserves previous durable pointers",
    async (kind) => {
      const f = fixture();
      const hash = await auditContinuationHash(testScope);
      save(localStorage, hash, await pointer(parentB, childB));
      const original = entries();
      const item = f.mount();
      await submit(item, () => {
        if (kind === "corrupt")
          localStorage.setItem(auditContinuationStorageKey(hash), "{");
        if (kind === "legacy")
          localStorage.setItem(
            `aero-id:audit-export-continuation:v1:${hash}`,
            "[]",
          );
        if (kind === "quota" || kind === "dropped") {
          vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
            if (kind === "quota")
              throw new Error("QuotaExceededError private fixture");
          });
        }
        if (kind === "capacity") {
          for (let i = 100; i < 115; i++) {
            const id = `01800000-0000-7000-8000-${i.toString(16).padStart(12, "0")}`;
            save(localStorage, hash, {
              parentID: id,
              key: auditContinuationKey(id),
              bindingHash: "b".repeat(64),
              disposition: "submitted",
            });
          }
        }
        if (kind === "scan-budget") {
          for (let i = 0; i < 513; i++)
            localStorage.setItem(`unrelated:${i}`, "fixture");
        }
      });
      expect(f.calls.map((call) => call.method)).toEqual(["GET"]);
      expect(
        item.root.querySelector("[data-audit-continuation-open]"),
      ).toBeNull();
      expect(item.root.textContent).not.toContain("private fixture");
      expect(entries()).toEqual(expect.arrayContaining(original));
      expect(link(item.root)).toBeUndefined();
    },
  );
});
