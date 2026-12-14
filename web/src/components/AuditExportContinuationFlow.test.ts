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
function parent(patch: JsonRecord = {}): JsonRecord {
  return {
    job_id: testReceiptID,
    account_id: testAccountID,
    tenant_id: "tenant-a",
    actor_uid: "original-initiator",
    job_type: "audit_export",
    status: "completed",
    result: { truncated: true, continuation_job_id: testReceiptID },
    ...patch,
  };
}
function child(patch: JsonRecord = {}): JsonRecord {
  return {
    ...parent(),
    job_id: childID,
    status: "completed",
    idempotency_key: key,
    request: { audit_export_continuation_job_id: testReceiptID },
    result: { event_count: 0, truncated: false },
    ...patch,
  };
}
function json(data: JsonRecord, status = 200): Response {
  return new Response(JSON.stringify({ data }), { status });
}
function mountFlow(patch: JsonRecord = {}, childPatch: JsonRecord = {}) {
  let post = async () =>
    json(
      {
        job_id: childID,
        status: "pending",
        download_url: "https://untrusted.invalid/never-follow",
      },
      201,
    );
  let download = async () =>
    new Response('{"fixture":"original-artifact"}', {
      headers: { "Content-Type": "application/json" },
    });
  const requests: Array<{
    path: string;
    method?: string;
    body?: unknown;
    key: string | null;
  }> = [];
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input));
      requests.push({
        path: url.pathname,
        method: init?.method,
        body: init?.body ? JSON.parse(String(init.body)) : undefined,
        key: new Headers(init?.headers).get("Idempotency-Key"),
      });
      if (url.pathname === parentPath) return json(parent(patch));
      if (url.pathname === "/v1/audit/export") return post();
      if (url.pathname === `${parentPath}/export/download`) {
        expect(url.searchParams.get("one_time")).toBe("true");
        expect(url.searchParams.get("max_bytes")).toBe("67108864");
        return download();
      }
      if (url.pathname === `/v1/sync/jobs/${childID}`)
        return json(child(childPatch));
      throw new Error("unexpected continuation fixture request");
    },
  );
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "fixture-marker",
    fetcher as typeof fetch,
  );
  return {
    ...mountCommandTest(JobDetails, { client, jobId: testReceiptID }),
    client,
    requests,
    setPost: (fn: typeof post) => {
      post = fn;
    },
    setDownload: (fn: typeof download) => {
      download = fn;
    },
  };
}
async function confirm(
  root: HTMLElement,
  value = testReceiptID,
): Promise<void> {
  await nextTick();
  const input = root.querySelector<HTMLInputElement>(
    "[data-audit-continuation-confirm]",
  );
  expect(input).not.toBeNull();
  input!.value = value;
  input!.dispatchEvent(new Event("input"));
  await nextTick();
}
beforeEach(() => {
  localStorage.clear();
  vi.stubGlobal(
    "URL",
    class extends URL {
      static createObjectURL = vi.fn(() => "blob:original-artifact");
      static revokeObjectURL = vi.fn(() => undefined);
    },
  );
  // Deterministic, input-sensitive digest seam (real SHA-256 is covered in the
  // independent storage tests); no timing sleeps or host thread-pool race.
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
  vi.unstubAllGlobals();
});

describe("original audit-export parent to one bounded child", () => {
  it.each(["completed", "partially_completed"])(
    "requires explicit exact confirmation for a %s parent and verifies the original child GET",
    async (status) => {
      const item = mountFlow({ status });
      await flushCommandUI();
      commandButton(item.root, "导出下一有界窗口").click();
      await flushCommandUI();
      expect(item.requests.filter((r) => r.method === "POST")).toEqual([]);
      await confirm(item.root);
      commandButton(item.root, "确认创建下一窗口").click();
      await flushCommandUI();
      expect(item.requests.filter((r) => r.method === "POST")).toEqual([
        {
          path: "/v1/audit/export",
          method: "POST",
          key,
          body: { idempotency_key: key, continuation_job_id: testReceiptID },
        },
      ]);
      expect(item.requests.at(-1)?.path).toBe(`/v1/sync/jobs/${childID}`);
      expect(
        item.root
          .querySelector("[data-audit-continuation-child]")
          ?.getAttribute("href"),
      ).toBe(`#/jobs/${childID}`);
      expect(item.root.textContent).toContain(testReceiptID);
      expect(item.root.textContent).toContain("不重生成原制品");
    },
  );
  it("coordinates the new in-flight POST with the original download and preserves original once-only consumption afterward", async () => {
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:original-artifact");
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => undefined);
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(
      () => undefined,
    );
    const item = mountFlow();
    let release!: (value: Response) => void;
    item.setPost(
      () =>
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    await flushCommandUI();
    expect(commandButton(item.root, "一次性下载").disabled).toBe(false);
    commandButton(item.root, "导出下一有界窗口").click();
    await confirm(item.root);
    commandButton(item.root, "确认创建下一窗口").click();
    await flushCommandUI();
    expect(commandButton(item.root, "一次性下载").disabled).toBe(true);
    expect(commandButton(item.root, "刷新状态").disabled).toBe(true);
    release(json({ job_id: childID, status: "pending" }, 201));
    await flushCommandUI();
    expect(commandButton(item.root, "一次性下载").disabled).toBe(false);
    commandButton(item.root, "一次性下载").click();
    await nextTick();
    commandButton(item.root, "确认并下载").click();
    await flushCommandUI();
    expect(
      item.requests.filter((r) => r.path.endsWith("/export/download")),
    ).toEqual([
      {
        path: `${parentPath}/export/download`,
        method: "GET",
        body: undefined,
        key: null,
      },
    ]);
    expect(commandButton(item.root, "一次性下载").disabled).toBe(true);
    expect(item.requests.filter((r) => r.method === "POST")).toHaveLength(1);
  });
  it("does not offer a new continuation during an original download and still offers it after consumption without reviving the old artifact", async () => {
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:original-artifact");
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => undefined);
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(
      () => undefined,
    );
    const item = mountFlow();
    let release!: (value: Response) => void;
    item.setDownload(
      () =>
        new Promise((resolve) => {
          release = resolve;
        }),
    );
    await flushCommandUI();
    commandButton(item.root, "一次性下载").click();
    await nextTick();
    commandButton(item.root, "确认并下载").click();
    await flushCommandUI();
    expect(
      item.root.querySelector("[data-audit-continuation-open]"),
    ).toBeNull();
    expect(item.requests.filter((r) => r.method === "POST")).toEqual([]);
    release(new Response('{"fixture":"original-artifact"}'));
    await flushCommandUI();
    expect(commandButton(item.root, "一次性下载").disabled).toBe(true);
    expect(commandButton(item.root, "导出下一有界窗口").disabled).toBe(false);
    expect(item.requests.filter((r) => r.method === "POST")).toEqual([]);
  });
});
