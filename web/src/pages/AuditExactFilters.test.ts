import { defineComponent, h } from "vue";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import AuditPage from "./AuditPage.vue";
import {
  commandButton,
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testReceiptID,
  unmountCommandTests,
} from "../components/commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => ({
  ...(await import("../components/commandTestFixtures")).irisCommandTestStubs(),
  IrisFormField: defineComponent({
    props: { label: String },
    setup:
      (props, { slots }) =>
      () =>
        h("label", [props.label, slots.default?.()]),
  }),
}));
const actorA = " Actor:操作者/part?x=1&tenant_id=other+%#@EXAMPLE,e\u0301 ";
const actorB = "actor:B/not-yet-submitted";
const typeA = "Sync_Job.+%";
const typeB = "operation";
const cursor = "opaque:original/part?value=%+&next=1";
const requestID = "request:original?value=%+&part=1";
const clients: AeroIdClient[] = [];
const releases: Array<() => void> = [];
afterEach(async () => {
  unmountCommandTests();
  releases.splice(0).forEach((release) => release());
  await flushCommandUI();
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
});
function setup(direct = false) {
  const requests: { url: URL; signal: AbortSignal | null | undefined }[] = [];
  let status = 200;
  let held: Promise<Response> | undefined;
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input));
      expect(init?.method).toBe("GET");
      expect(url.pathname).toBe("/v1/audit/events");
      expect(url.searchParams.has("tenant_id")).toBe(false);
      expect(url.searchParams.has("resource_path")).toBe(false);
      requests.push({ url, signal: init?.signal });
      if (held) return held;
      return new Response(
        JSON.stringify(
          status === 200
            ? {
                data: {
                  events: [
                    {
                      id: url.searchParams.has("cursor") ? "second" : "first",
                      action: url.searchParams.has("cursor")
                        ? "SECOND-FACT"
                        : "FIRST-FACT",
                    },
                  ],
                  next_cursor: url.searchParams.has("cursor") ? "" : cursor,
                },
              }
            : { error: { code: "audit.list_failed", message: "受控查询故障" } },
        ),
        { status },
      );
    },
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-non-jwt-marker",
    fetcher,
  );
  clients.push(client);
  return {
    ...mountCommandTest(AuditPage, {
      client,
      ...(direct
        ? {}
        : {
            navigation: {
              taskPage: "jobs",
              taskID: testReceiptID,
              filter: "request",
              value: requestID,
            },
          }),
    }),
    requests,
    setStatus: (value: number) => (status = value),
    setHeld: (value: Promise<Response> | undefined) => (held = value),
  };
}
function input(root: HTMLElement, label: string): HTMLInputElement {
  const field = [...root.querySelectorAll("label")].find((item) =>
    item.textContent?.startsWith(label),
  );
  const target = field?.querySelector("input");
  expect(target, `exact audit input: ${label}`).not.toBeNull();
  if (!target) throw new Error(`missing exact audit input: ${label}`);
  return target;
}
function edit(root: HTMLElement, label: string, value: string) {
  const target = input(root, label);
  target.value = value;
  target.dispatchEvent(new Event("input"));
}
function exactDraft(root: HTMLElement, actor = actorA, type = typeA) {
  edit(root, "Actor UID（精确匹配）", actor);
  edit(root, "资源类型（精确匹配）", type);
}
async function query(item: ReturnType<typeof setup>) {
  item.root
    .querySelector("form")!
    .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  await flushCommandUI();
}
function applied(root: HTMLElement): string {
  return root.querySelector("[data-applied-audit-filter]")?.textContent ?? "";
}
function expectExact(
  item: ReturnType<typeof setup>,
  index: number,
  actor = actorA,
  type = typeA,
  next?: string,
) {
  const params = item.requests[index].url.searchParams;
  expect(params.getAll("actor_uid")).toEqual([actor]);
  expect(params.getAll("resource_type")).toEqual([type]);
  expect(params.get("request_id")).toBe(requestID);
  expect(params.get("cursor")).toBe(next ?? null);
  expect(params.get("limit")).toBe("50");
}

describe("audit exact conditions are a submitted snapshot, not live draft", () => {
  it("preserves direct entry's original read and labels the two independent exact inputs", async () => {
    const item = setup(true);
    await flushCommandUI();
    expect(item.requests).toHaveLength(1);
    expect([...item.requests[0].url.searchParams.entries()]).toEqual([
      ["limit", "50"],
    ]);
    expect(input(item.root, "Actor UID（精确匹配）").value).toBe("");
    expect(input(item.root, "资源类型（精确匹配）").value).toBe("");
    expect(applied(item.root)).toContain("未限定");
    expect(item.root.textContent).toContain("不证明远端未执行");
  });

  it("keeps A through draft B edits, page failure and original-cursor retry, then replaces it only on explicit submit", async () => {
    const item = setup();
    await flushCommandUI();
    expect(item.requests).toHaveLength(0);
    expect(input(item.root, "Request ID").value).toBe(requestID);
    expect(input(item.root, "Operation ID").value).toBe("");
    exactDraft(item.root);
    edit(item.root, "来源", "aero-id");
    edit(item.root, "动作", "sync.completed");
    edit(item.root, "Account ID", testAccountID);
    await query(item);
    expectExact(item, 0);
    for (const value of [
      actorA,
      typeA,
      requestID,
      "aero-id",
      "sync.completed",
      testAccountID,
    ])
      expect(applied(item.root)).toContain(value);
    exactDraft(item.root, actorB, typeB);
    await flushCommandUI();
    expect(item.requests).toHaveLength(1);
    expect(applied(item.root)).not.toContain(actorB);
    item.setStatus(503);
    commandButton(item.root, "加载更多").click();
    await flushCommandUI();
    expectExact(item, 1, actorA, typeA, cursor);
    expect(item.root.textContent).toContain("FIRST-FACT");
    expect(item.root.textContent).toContain("受控查询故障");
    expect(applied(item.root)).toContain(actorA);
    item.setStatus(200);
    commandButton(item.root, "重试").click();
    await flushCommandUI();
    expectExact(item, 2, actorA, typeA, cursor);
    expect(item.root.textContent).toContain("SECOND-FACT");
    await query(item);
    expectExact(item, 3, actorB, typeB);
    expect(applied(item.root)).toContain(actorB);
    expect(applied(item.root)).not.toContain(actorA);
    expect(item.root.textContent).not.toContain("SECOND-FACT");
    expect(item.requests).toHaveLength(4);
  });

  it("shows the submitted exact conditions on first-page error and retries A rather than the edited B", async () => {
    const item = setup();
    exactDraft(item.root);
    item.setStatus(503);
    await query(item);
    expect(applied(item.root)).toContain(actorA);
    expect(applied(item.root)).toContain(typeA);
    exactDraft(item.root, actorB, typeB);
    item.setStatus(200);
    commandButton(item.root, "重试").click();
    await flushCommandUI();
    expectExact(item, 1);
    expect(applied(item.root)).not.toContain(actorB);
    expect(item.requests).toHaveLength(2);
    expect(
      item.root
        .querySelector("[data-task-audit-context] a")
        ?.getAttribute("href"),
    ).toBe(`#/jobs/${testReceiptID}`);
  });

  it("reset clears every condition and result without reading all facts; a later explicit empty query omits them", async () => {
    const item = setup();
    exactDraft(item.root);
    await query(item);
    commandButton(item.root, "重置").click();
    await flushCommandUI();
    expect(item.requests).toHaveLength(1);
    expect(item.root.querySelector("[data-applied-audit-filter]")).toBeNull();
    expect(item.root.textContent).not.toContain("FIRST-FACT");
    expect(item.root.textContent).toContain("清空条件不会自动读取全部台账");
    expect(
      [...item.root.querySelectorAll("input")].every(
        (target) => target.value === "",
      ),
    ).toBe(true);
    await query(item);
    expect([...item.requests[1].url.searchParams.entries()]).toEqual([
      ["limit", "50"],
    ]);
  });

  it("does not query under unknown current audit.read guidance, and restoring guidance still needs explicit query", async () => {
    const item = setup();
    exactDraft(item.root);
    item.report.value = undefined;
    await flushCommandUI();
    await query(item);
    expect(item.requests).toHaveLength(0);
    expect(commandButton(item.root, "查询").disabled).toBe(true);
    item.report.value = commandTestReport();
    await flushCommandUI();
    expect(item.requests).toHaveLength(0);
    await query(item);
    expectExact(item, 0);
  });
});

describe.each(["first", "page"] as const)("pending %s exact read", (phase) => {
  it.each(["reset", "replace", "unmount"] as const)(
    "%s cancels the original GET and rejects its late result",
    async (change) => {
      const item = setup();
      exactDraft(item.root);
      if (phase === "page") await query(item);
      let release!: (value: Response) => void;
      item.setHeld(new Promise<Response>((resolve) => (release = resolve)));
      let done = false;
      const finish = () => {
        if (done) return;
        done = true;
        release(
          new Response(
            JSON.stringify({
              data: {
                events: [{ id: "late", action: "LATE-EXACT-MUST-NOT-RENDER" }],
              },
            }),
          ),
        );
      };
      releases.push(finish);
      if (phase === "page") {
        commandButton(item.root, "加载更多").click();
        await flushCommandUI();
      } else await query(item);
      const pending = item.requests.at(-1)!;
      expect(pending.signal?.aborted).toBe(false);
      item.setHeld(undefined);
      if (change === "reset") commandButton(item.root, "重置").click();
      else if (change === "replace") {
        exactDraft(item.root, actorB, typeB);
        await query(item);
      } else unmountCommandTests();
      await flushCommandUI();
      expect(pending.signal?.aborted).toBe(true);
      finish();
      await flushCommandUI();
      expect(item.root.textContent).not.toContain("LATE-EXACT-MUST-NOT-RENDER");
      expect(item.requests).toHaveLength(
        (phase === "page" ? 2 : 1) + (change === "replace" ? 1 : 0),
      );
      if (change === "replace") {
        expect(applied(item.root)).toContain(actorB);
        expect(applied(item.root)).not.toContain(actorA);
      }
    },
  );
});
