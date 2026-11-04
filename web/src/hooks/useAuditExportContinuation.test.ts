import { defineComponent, h, nextTick, ref, shallowRef } from "vue";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import type { JsonRecord } from "../types";
import { useAuditExportContinuation } from "./useAuditExportContinuation";
import {
  auditContinuationStorageKey,
  loadAuditContinuationPointers,
} from "../components/auditExportContinuationStorage";
import { auditContinuationHash } from "../components/auditExportContinuation";
import {
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testOtherAccountID,
  testReceiptID,
  testScope,
  unmountCommandTests,
} from "../components/commandTestFixtures";

const actualDigest = crypto.subtle.digest.bind(crypto.subtle);
const childID = "01800000-0000-7000-8000-0000000000ab";
const key = `audit-export-continuation:${testReceiptID}`;
const parent = (): JsonRecord => ({
  job_id: testReceiptID,
  job_type: "audit_export",
  account_id: testAccountID,
  tenant_id: "tenant-a",
  actor_uid: "original-actor",
  status: "completed",
  result: { truncated: true, continuation_job_id: testReceiptID },
});
const child = (patch: JsonRecord = {}): JsonRecord => ({
  ...parent(),
  job_id: childID,
  status: "completed",
  idempotency_key: key,
  request: { audit_export_continuation_job_id: testReceiptID },
  ...patch,
});
const json = (data: JsonRecord) => new Response(JSON.stringify({ data }));
function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}
function mountFlow() {
  const original = shallowRef<JsonRecord | undefined>(parent());
  const readable = ref(true);
  const blocked = ref(false);
  const report = ref(commandTestReport());
  const scope = ref<string | undefined>(testScope);
  let post = async () => json({ job_id: childID, status: "pending" });
  let get = async () => json(child());
  const requests: Array<{ method: string; path: string }> = [];
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = new URL(String(input)).pathname;
      requests.push({ method: init!.method!, path });
      if (path === "/v1/audit/export") {
        expect(
          loadAuditContinuationPointers(
            localStorage,
            await auditContinuationHash(testScope),
          ),
        ).toHaveLength(1);
        expect(JSON.parse(String(init?.body))).toEqual({
          continuation_job_id: testReceiptID,
          idempotency_key: key,
        });
        return post();
      }
      if (path === `/v1/sync/jobs/${childID}`) return get();
      throw new Error("unexpected request");
    },
  );
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "memory-fixture",
    fetcher as typeof fetch,
  );
  const onBusy = vi.fn();
  let flow!: ReturnType<typeof useAuditExportContinuation>;
  const component = defineComponent({
    setup() {
      flow = useAuditExportContinuation({
        client: () => client,
        parentID: () => testReceiptID,
        parent: () => original.value,
        readable: () => readable.value,
        blocked: () => blocked.value,
        onBusy,
      });
      return () => h("div");
    },
  });
  const mounted = mountCommandTest(component, {}, { report, scope });
  return {
    ...mounted,
    original,
    readable,
    blocked,
    report,
    scope,
    requests,
    onBusy,
    flow,
    setPost: (fn: typeof post) => {
      post = fn;
    },
    setGet: (fn: typeof get) => {
      get = fn;
    },
  };
}
async function ready() {
  const item = mountFlow();
  await flushCommandUI();
  expect(item.flow.canCreate.value).toBe(true);
  item.flow.open();
  item.flow.confirmation.value = testReceiptID;
  return item;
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

describe("final continuation handler lifecycle and admission", () => {
  it("runs the complete real-client POST -> child GET binding with actual SHA-256, awaiting the explicit initialization promise rather than a timing retry", async () => {
    const digests: Promise<ArrayBuffer>[] = [];
    vi.mocked(crypto.subtle.digest).mockImplementation((algorithm, data) => {
      const pending = actualDigest(algorithm, data);
      digests.push(pending);
      return pending;
    });
    const item = mountFlow();
    await digests[0];
    await nextTick();
    expect(item.flow.canCreate.value).toBe(true);
    item.flow.open();
    item.flow.confirmation.value = testReceiptID;
    await item.flow.create();
    expect(item.flow.verified.value).toEqual({
      id: childID,
      status: "completed",
    });
    expect(item.requests.map((request) => request.method)).toEqual([
      "POST",
      "GET",
    ]);
  });
  it.each([
    "",
    ` ${testReceiptID}`,
    `${testReceiptID} `,
    "wrong-parent",
    testOtherAccountID,
  ])(
    "rejects retained final callback for nonexact confirmation %s",
    async (confirmation) => {
      const item = await ready();
      item.flow.confirmation.value = confirmation;
      await item.flow.create();
      expect(item.requests).toEqual([]);
      expect(localStorage.length).toBe(0);
    },
  );
  it.each([
    "read-loading",
    "read-error",
    "busy-download",
    "wrong-parent",
    "unmounted",
    "audit.export",
    "audit.read",
    "unknown",
    "home",
    "scope",
  ])(
    "rechecks current %s in a previously opened confirmation",
    async (reason) => {
      const item = await ready();
      if (reason.startsWith("read-")) item.readable.value = false;
      if (reason === "busy-download") item.blocked.value = true;
      if (reason === "wrong-parent")
        item.original.value = { ...parent(), job_id: testOtherAccountID };
      if (reason === "unmounted") item.app.unmount();
      if (["audit.export", "audit.read", "unknown"].includes(reason))
        Object.assign(
          item.report.value.capabilities.find(
            (f) => f.name === (reason === "unknown" ? "audit.export" : reason),
          )!,
          {
            available: false,
            authorization: reason === "unknown" ? "unknown" : "denied",
          },
        );
      if (reason === "home") item.report.value.home_region = "remote";
      if (reason === "scope")
        item.scope.value = testScope.replace("tenant-a", "tenant-b");
      await item.flow.create();
      expect(item.requests).toEqual([]);
      expect(localStorage.length).toBe(0);
    },
  );
  it("rechecks exact confirmation after async binding hash without POST or pointer", async () => {
    const item = await ready();
    const held = deferred<ArrayBuffer>();
    vi.mocked(crypto.subtle.digest).mockImplementationOnce(() => held.promise);
    const pending = item.flow.create();
    item.flow.confirmation.value = "";
    held.resolve(new Uint8Array(32).buffer);
    await pending;
    expect(item.requests).toEqual([]);
    expect(localStorage.length).toBe(0);
  });
  it("rechecks revocation/unmount during async hashing; a new view cannot borrow the old listener", async () => {
    const item = await ready();
    const held = deferred<ArrayBuffer>();
    vi.mocked(crypto.subtle.digest).mockImplementationOnce(() => held.promise);
    const pending = item.flow.create();
    item.app.unmount();
    const next = mountFlow();
    held.resolve(new Uint8Array(32).buffer);
    await pending;
    await flushCommandUI();
    expect(item.requests).toEqual([]);
    expect(next.requests).toEqual([]);
    expect(next.flow.pointer.value).toBeUndefined();
  });
  it("is single in-flight across POST response and original child response body", async () => {
    const item = await ready();
    const post = deferred<Response>();
    const get = deferred<Response>();
    item.setPost(() => post.promise);
    item.setGet(() => get.promise);
    const first = item.flow.create();
    await flushCommandUI();
    await item.flow.create();
    expect(item.requests).toHaveLength(1);
    post.resolve(json({ job_id: childID, status: "pending" }));
    await flushCommandUI();
    await item.flow.create();
    expect(item.requests.map((r) => r.method)).toEqual(["POST", "GET"]);
    get.resolve(json(child()));
    await first;
    expect(item.flow.verified.value).toEqual({
      id: childID,
      status: "completed",
    });
    await item.flow.create();
    expect(item.requests.map((r) => r.method)).toEqual(["POST", "GET"]);
  });
  it("persists an admitted late POST receipt in the old scope but does not GET or adopt it in a replacement scope", async () => {
    const item = await ready();
    const held = deferred<Response>();
    item.setPost(() => held.promise);
    const pending = item.flow.create();
    await flushCommandUI();
    item.scope.value = testScope.replace(testAccountID, testOtherAccountID);
    item.report.value = {
      ...commandTestReport(),
      account_id: testOtherAccountID,
    };
    held.resolve(json({ job_id: childID, status: "pending" }));
    await pending;
    await flushCommandUI();
    expect(item.requests.map((r) => r.method)).toEqual(["POST"]);
    expect(item.flow.verified.value).toBeUndefined();
    expect(item.flow.pointer.value).toBeUndefined();
    expect(
      loadAuditContinuationPointers(
        localStorage,
        await auditContinuationHash(testScope),
      )[0].childID,
    ).toBe(childID);
  });
  it("does not adopt a late child GET or late binding hash after scope replacement", async () => {
    const item = await ready();
    const held = deferred<Response>();
    item.setGet(() => held.promise);
    const pending = item.flow.create();
    await flushCommandUI();
    item.scope.value = testScope.replace("console", "other-client");
    held.resolve(json(child()));
    await pending;
    await flushCommandUI();
    expect(item.flow.verified.value).toBeUndefined();
    expect(item.flow.pointer.value).toBeUndefined();
  });
  it.each([
    { actor_uid: "another-actor" },
    { account_id: testOtherAccountID },
    { tenant_id: "tenant-b" },
    { job_type: "export" },
    { request: { audit_export_continuation_job_id: childID } },
    { idempotency_key: "other-key" },
    { job_id: testReceiptID },
    { status: "requested" },
  ])("does not prove success from a wrong child %#", async (patch) => {
    const item = await ready();
    item.setGet(async () => json(child(patch)));
    await item.flow.create();
    expect(item.flow.verified.value).toBeUndefined();
    expect(item.flow.pointer.value?.childID).toBe(childID);
    expect(item.flow.outcome.value).toBe("unknown");
    expect(item.flow.notice.value).not.toMatch(/another-actor|other-key|SQL/);
    await item.flow.recover();
    expect(item.requests.filter((r) => r.method === "POST")).toHaveLength(1);
    expect(item.requests.at(-1)?.path).toBe(`/v1/sync/jobs/${childID}`);
  });
  it("fails closed on storage write failure, preserving raw recovery records and never sending POST", async () => {
    const item = await ready();
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("raw secret URL");
    });
    await item.flow.create();
    expect(item.requests).toEqual([]);
    expect(item.flow.storageBlocked.value).toBe(true);
    expect(item.flow.notice.value).not.toContain("raw secret");
    expect(item.flow.canCreate.value).toBe(false);
    expect(item.flow.canRecover.value).toBe(true);
  });
  it("detects cross-tab submitted pointer before POST; local coordination is not the durable dedup authority", async () => {
    const first = await ready();
    const second = await ready();
    await first.flow.create();
    await second.flow.create();
    expect(first.requests.filter((r) => r.method === "POST")).toHaveLength(1);
    expect(second.requests).toEqual([]);
    expect(second.flow.pointer.value?.childID).toBe(childID);
  });
  it("keeps this mounted handler single-flight through scope/home invalidation until the admitted POST settles", async () => {
    const item = await ready();
    const held = deferred<Response>();
    item.setPost(() => held.promise);
    const pending = item.flow.create();
    await flushCommandUI();
    expect(item.flow.busy.value).toBe(true);
    item.report.value.home_region = "remote";
    await flushCommandUI();
    expect(item.flow.busy.value).toBe(true);
    expect(item.onBusy.mock.calls.at(-1)).toEqual([true]);
    await item.flow.create();
    expect(item.requests.map((request) => request.method)).toEqual(["POST"]);
    held.resolve(json({ job_id: childID, status: "pending" }));
    await pending;
    expect(item.flow.busy.value).toBe(false);
    expect(item.flow.verified.value).toBeUndefined();
  });
  it("an admitted POST is not rolled back by unmount; a late canonical child is retained in the old scope without GET", async () => {
    const item = await ready();
    const held = deferred<Response>();
    item.setPost(() => held.promise);
    const pending = item.flow.create();
    await flushCommandUI();
    item.app.unmount();
    held.resolve(json({ job_id: childID, status: "pending" }));
    await pending;
    expect(item.requests.map((request) => request.method)).toEqual(["POST"]);
    expect(
      loadAuditContinuationPointers(
        localStorage,
        await auditContinuationHash(testScope),
      )[0].childID,
    ).toBe(childID);
  });
  it("a late child binding hash after scope replacement cannot verify the new view", async () => {
    const item = await ready();
    const held = deferred<ArrayBuffer>();
    item.setGet(async () => {
      vi.mocked(crypto.subtle.digest).mockImplementationOnce(
        () => held.promise,
      );
      return json(child());
    });
    const pending = item.flow.create();
    await flushCommandUI();
    expect(item.flow.verified.value).toBeUndefined();
    item.scope.value = testScope.replace("tenant-a", "tenant-b");
    held.resolve(new Uint8Array(32).buffer);
    await pending;
    await flushCommandUI();
    expect(item.flow.verified.value).toBeUndefined();
    expect(item.flow.pointer.value).toBeUndefined();
  });
  it("does not admit another POST while the first response body is still being read", async () => {
    const item = await ready();
    let body!: ReadableStreamDefaultController<Uint8Array>;
    item.setPost(
      async () =>
        new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              body = controller;
            },
          }),
        ),
    );
    const pending = item.flow.create();
    await flushCommandUI();
    await item.flow.create();
    expect(item.requests.map((request) => request.method)).toEqual(["POST"]);
    body.enqueue(
      new TextEncoder().encode(
        JSON.stringify({ data: { job_id: childID, status: "pending" } }),
      ),
    );
    body.close();
    await pending;
    expect(item.flow.verified.value?.id).toBe(childID);
    expect(item.requests.map((request) => request.method)).toEqual([
      "POST",
      "GET",
    ]);
  });
  it("storage corruption appearing after dialog open cannot be treated as unsubmitted", async () => {
    const item = await ready();
    localStorage.setItem(
      auditContinuationStorageKey(await auditContinuationHash(testScope)),
      "bad-json",
    );
    await item.flow.create();
    expect(item.requests).toEqual([]);
    expect(item.flow.storageBlocked.value).toBe(true);
    expect(item.flow.canCreate.value).toBe(false);
  });
});
