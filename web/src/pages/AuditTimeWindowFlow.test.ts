import { defineComponent, h, ref } from "vue";
import { afterEach, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import {
  parseAuditNavigation,
  taskAuditHref,
  type AuditNavigation,
} from "../auditNavigation";
import AuditPage from "./AuditPage.vue";
import {
  commandButton,
  commandTestReport,
  flushCommandUI,
  mountCommandTest,
  testReceiptID,
  unmountCommandTests,
} from "../components/commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => ({
  ...(await import("../components/commandTestFixtures")).irisCommandTestStubs(),
  IrisEmptyState: defineComponent({
    props: { title: String, description: String },
    setup: (props) => () => h("div", [props.title, props.description]),
  }),
  IrisFormField: defineComponent({
    props: { label: String },
    setup:
      (props, { slots }) =>
      () =>
        h("label", [props.label, slots.default?.()]),
  }),
}));
const from = "2026-10-21T08:00:00.123456788+08:00";
const to = "2026-10-21T00:00:00.123456789Z";
const requestID = "original/request?part=1&marker=%+";
const clients: AeroIdClient[] = [];
afterEach(() => {
  unmountCommandTests();
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
});
function response(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), { status });
}
function mountWindow(withNavigation = true) {
  const requests: { url: URL; init?: RequestInit }[] = [];
  let read: (url: URL) => Response | Promise<Response> = () =>
    response({ data: { events: [] } });
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input));
      expect(init?.method).toBe("GET");
      expect(url.pathname).toBe("/v1/audit/events");
      requests.push({ url, init });
      return read(url);
    },
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-fixture-marker",
    fetcher as typeof fetch,
  );
  clients.push(client);
  const href = taskAuditHref("jobs", testReceiptID, "request", requestID)!;
  const navigation = ref<AuditNavigation | undefined>(
    withNavigation ? parseAuditNavigation(href.slice(2)) : undefined,
  );
  const host = defineComponent({
    setup: () => () => h(AuditPage, { client, navigation: navigation.value }),
  });
  return {
    ...mountCommandTest(host, {}),
    requests,
    href,
    navigation,
    setRead: (next: typeof read) => {
      read = next;
    },
  };
}
function timeInput(root: HTMLElement, end: "from" | "to"): HTMLInputElement {
  const input = root.querySelector<HTMLInputElement>(
    `input[data-audit-time-${end}]`,
  );
  expect(input, `AuditPage must offer an editable ${end} time`).not.toBeNull();
  return input!;
}
function edit(input: HTMLInputElement, value: string): void {
  input.value = value;
  input.dispatchEvent(new Event("input"));
}
async function submit(root: HTMLElement): Promise<void> {
  root
    .querySelector("form")!
    .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
  await flushCommandUI();
}

it("offers an explicit nanosecond time window on the original task prefill and sends it through the real client without confusing hash from=jobs", async () => {
  const item = mountWindow();
  await flushCommandUI();
  expect(item.requests).toHaveLength(0);
  expect(new URLSearchParams(item.href.split("?")[1]).get("from")).toBe("jobs");
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  expect(item.requests).toHaveLength(1);
  expect(item.requests[0].init?.method).toBe("GET");
  const url = item.requests[0].url;
  expect(url.pathname).toBe("/v1/audit/events");
  expect(url.searchParams.get("from")).toBe(from);
  expect(url.searchParams.get("to")).toBe(to);
  expect(url.searchParams.get("request_id")).toBe(requestID);
  expect(url.searchParams.get("limit")).toBe("50");
  expect(url.searchParams.has("task_id")).toBe(false);
  expect(
    item.root.querySelector("[data-applied-audit-window]")?.textContent,
  ).toContain(from);
  expect(
    item.root.querySelector("[data-applied-audit-window]")?.textContent,
  ).toContain(to);
  expect(
    item.root.querySelector(`[href="#/jobs/${testReceiptID}"]`),
  ).not.toBeNull();
  commandButton(item.root, "重置").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(1);
  expect(timeInput(item.root, "from").value).toBe("");
  expect(timeInput(item.root, "to").value).toBe("");
  expect(item.root.querySelector("[data-applied-audit-window]")).toBeNull();
});

it.each([
  { from, to: "" },
  { from: "", to },
  { from: "", to: "" },
])(
  "submits independently optional bounds only on explicit query: %j",
  async (window) => {
    const item = mountWindow();
    await flushCommandUI();
    edit(timeInput(item.root, "from"), window.from);
    edit(timeInput(item.root, "to"), window.to);
    await flushCommandUI();
    expect(item.requests).toHaveLength(0);
    await submit(item.root);
    expect(item.requests).toHaveLength(1);
    expect(item.requests[0].url.searchParams.get("from")).toBe(
      window.from || null,
    );
    expect(item.requests[0].url.searchParams.get("to")).toBe(window.to || null);
    const applied = item.root.querySelector(
      "[data-applied-audit-window]",
    )?.textContent;
    expect(applied).toContain(window.from || "未限定");
    expect(applied).toContain(window.to || "未限定");
  },
);

it.each([
  ["2026-10-21T00:00:00", to],
  ["2026-02-29T00:00:00Z", to],
  ["2026-10-21T00:00:00+24:00", to],
  [from, "2026-10-21T00:00:00+00:60"],
  [from, "2026-10-21T00:00:00.1234567890Z"],
  [to, to],
  [to, from],
])(
  "does not GET or show an empty success for invalid input %s / %s",
  async (start, end) => {
    const item = mountWindow();
    await flushCommandUI();
    edit(timeInput(item.root, "from"), start);
    edit(timeInput(item.root, "to"), end);
    await submit(item.root);
    expect(item.requests).toHaveLength(0);
    expect(
      item.root.querySelector("[data-audit-time-error]")?.textContent,
    ).toContain("未发送查询");
    expect(item.root.textContent).not.toContain("没有符合条件的审计事实");
    expect(item.root.querySelector("[data-applied-audit-window]")).toBeNull();
    expect(timeInput(item.root, "from").value).toBe(start);
    expect(timeInput(item.root, "to").value).toBe(end);
    expect(
      item.root.querySelector(`[href="#/jobs/${testReceiptID}"]`),
    ).not.toBeNull();
    edit(timeInput(item.root, "from"), from);
    edit(timeInput(item.root, "to"), to);
    await flushCommandUI();
    expect(item.requests).toHaveLength(0);
    await submit(item.root);
    expect(item.requests).toHaveLength(1);
    expect(item.root.querySelector("[data-audit-time-error]")).toBeNull();
  },
);

it("keeps submitted bounds and identity filters for the next page and its failed original-cursor retry while drafts change", async () => {
  const item = mountWindow();
  let pages = 0;
  item.setRead((url) => {
    if (!url.searchParams.has("cursor"))
      return response({
        data: {
          events: [{ id: testReceiptID, action: "first.visible.fact" }],
          next_cursor: "opaque/original?part=1&+%",
        },
      });
    pages += 1;
    return pages === 1
      ? response(
          { error: { code: "audit.list_failed", message: "受控后续页失败" } },
          503,
        )
      : response({
          data: {
            events: [{ id: "next-event", action: "second.visible.fact" }],
          },
        });
  });
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  edit(timeInput(item.root, "from"), "2027-01-01T00:00:00Z");
  edit(timeInput(item.root, "to"), "invalid-draft");
  const request = [...item.root.querySelectorAll("label")]
    .find((field) => field.textContent?.includes("Request ID"))!
    .querySelector("input")!;
  edit(request, "unsubmitted-request");
  await flushCommandUI();
  expect(item.requests).toHaveLength(1);
  commandButton(item.root, "加载更多").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(2);
  expect(item.root.textContent).toContain("受控后续页失败");
  expect(item.root.textContent).toContain("first.visible.fact");
  expect(item.root.textContent).not.toContain("没有符合条件的审计事实");
  commandButton(item.root, "重试").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(3);
  for (const { url } of item.requests.slice(1)) {
    expect(url.searchParams.get("from")).toBe(from);
    expect(url.searchParams.get("to")).toBe(to);
    expect(url.searchParams.get("request_id")).toBe(requestID);
    expect(url.searchParams.get("cursor")).toBe("opaque/original?part=1&+%");
    expect(url.searchParams.get("limit")).toBe("50");
  }
  expect(item.root.textContent).toContain("first.visible.fact");
  expect(item.root.textContent).toContain("second.visible.fact");
  const applied = item.root.querySelector(
    "[data-applied-audit-window]",
  )?.textContent;
  expect(applied).toContain(from);
  expect(applied).toContain(to);
  expect(applied).not.toContain("invalid-draft");
});

it("shows the submitted window even on first-page denial and retries only that snapshot, not edited invalid bounds", async () => {
  const item = mountWindow();
  item.setRead(() =>
    response(
      { error: { code: "auth.forbidden", message: "受控首屏拒绝" } },
      403,
    ),
  );
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  expect(item.requests).toHaveLength(1);
  expect(item.root.textContent).toContain("受控首屏拒绝");
  expect(item.root.textContent).not.toContain("没有符合条件的审计事实");
  expect(
    item.root.querySelector("[data-applied-audit-window]")?.textContent,
  ).toContain(from);
  edit(timeInput(item.root, "from"), "invalid-draft");
  edit(timeInput(item.root, "to"), "2027-01-01T00:00:00Z");
  item.setRead(() => response({ data: { events: [] } }));
  commandButton(item.root, "重试").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(2);
  expect(item.requests[1].url.search).toBe(item.requests[0].url.search);
  expect(item.root.textContent).toContain("没有符合条件的审计事实");
  expect(timeInput(item.root, "from").value).toBe("invalid-draft");
});

it("rejects an invalid replacement without changing the last successful window or claiming an empty result", async () => {
  const item = mountWindow();
  item.setRead(() =>
    response({ data: { events: [{ action: "original.visible.fact" }] } }),
  );
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  edit(timeInput(item.root, "from"), to);
  await submit(item.root);
  expect(item.requests).toHaveLength(1);
  expect(
    item.root.querySelector("[data-audit-time-error]")?.textContent,
  ).toContain("严格早于");
  expect(item.root.textContent).toContain("original.visible.fact");
  expect(item.root.textContent).not.toContain("没有符合条件的审计事实");
  expect(
    item.root.querySelector("[data-applied-audit-window]")?.textContent,
  ).toContain(from);
});

it("never uses time inputs or the task link as read permission and waits for explicit query after guidance returns", async () => {
  const item = mountWindow();
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  item.report.value = undefined;
  await flushCommandUI();
  expect(commandButton(item.root, "查询").disabled).toBe(true);
  await submit(item.root);
  expect(item.requests).toHaveLength(0);
  item.report.value = commandTestReport();
  await flushCommandUI();
  expect(item.requests).toHaveLength(0);
  await submit(item.root);
  expect(item.requests).toHaveLength(1);
});

it("cancels an in-progress response body on navigation replacement, clears its time drafts and rejects late facts", async () => {
  const item = mountWindow();
  let finish!: () => void;
  item.setRead(
    () =>
      new Response(
        new ReadableStream<Uint8Array>({
          start(stream) {
            finish = () => {
              stream.enqueue(
                new TextEncoder().encode(
                  JSON.stringify({
                    data: { events: [{ action: "LATE-OLD-WINDOW" }] },
                  }),
                ),
              );
              stream.close();
            };
          },
        }),
      ),
  );
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  expect(item.requests).toHaveLength(1);
  const signal = item.requests[0].init?.signal;
  expect(signal?.aborted).toBe(false);
  item.navigation.value = {
    taskPage: "operations",
    taskID: testReceiptID,
    filter: "operation",
    value: testReceiptID,
  };
  await flushCommandUI();
  expect(signal?.aborted).toBe(true);
  expect(timeInput(item.root, "from").value).toBe("");
  expect(timeInput(item.root, "to").value).toBe("");
  expect(item.root.querySelector("[data-applied-audit-window]")).toBeNull();
  finish();
  await flushCommandUI();
  expect(item.root.textContent).not.toContain("LATE-OLD-WINDOW");
  expect(item.requests).toHaveLength(1);
  expect(
    item.root.querySelector(`[href="#/operations/${testReceiptID}"]`),
  ).not.toBeNull();
  item.setRead(() => response({ data: { events: [] } }));
  edit(timeInput(item.root, "to"), to);
  await submit(item.root);
  expect(item.requests[1].url.searchParams.get("operation_id")).toBe(
    testReceiptID,
  );
  expect(item.requests[1].url.searchParams.has("request_id")).toBe(false);
  expect(item.requests[1].url.searchParams.has("from")).toBe(false);
  expect(item.requests[1].url.searchParams.get("to")).toBe(to);
});

it("reset cancels a pending subsequent page without adopting its late result or reading all facts", async () => {
  const item = mountWindow();
  item.setRead(() =>
    response({
      data: {
        events: [{ action: "first.visible.fact" }],
        next_cursor: "original-cursor",
      },
    }),
  );
  await flushCommandUI();
  edit(timeInput(item.root, "from"), from);
  await submit(item.root);
  let finish!: (value: Response) => void;
  item.setRead(
    () =>
      new Promise<Response>((resolve) => {
        finish = resolve;
      }),
  );
  commandButton(item.root, "加载更多").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(2);
  const signal = item.requests[1].init?.signal;
  expect(signal?.aborted).toBe(false);
  commandButton(item.root, "重置").click();
  await flushCommandUI();
  expect(signal?.aborted).toBe(true);
  finish(
    response({ data: { events: [{ action: "LATE-PAGE-MUST-NOT-RENDER" }] } }),
  );
  await flushCommandUI();
  expect(item.requests).toHaveLength(2);
  expect(item.root.textContent).not.toContain("LATE-PAGE-MUST-NOT-RENDER");
  expect(item.root.textContent).not.toContain("first.visible.fact");
  expect(item.root.querySelector("[data-applied-audit-window]")).toBeNull();
  expect(item.root.textContent).toContain("尚未查询");
});

it("unmount cancels the time-window GET and a late response cannot populate another mount", async () => {
  const old = mountWindow();
  let finish!: (value: Response) => void;
  old.setRead(
    () =>
      new Promise<Response>((resolve) => {
        finish = resolve;
      }),
  );
  await flushCommandUI();
  edit(timeInput(old.root, "from"), from);
  await submit(old.root);
  expect(old.requests).toHaveLength(1);
  unmountCommandTests();
  expect(old.requests[0].init?.signal?.aborted).toBe(true);
  const current = mountWindow();
  finish(response({ data: { events: [{ action: "OLD-UNMOUNTED-WINDOW" }] } }));
  await flushCommandUI();
  expect(current.requests).toHaveLength(0);
  expect(current.root.textContent).not.toContain("OLD-UNMOUNTED-WINDOW");
  expect(current.root.querySelector("[data-applied-audit-window]")).toBeNull();
});

it("preserves the ordinary audit entry's initial unbounded read but reset does not repeat it", async () => {
  const item = mountWindow(false);
  await flushCommandUI();
  expect(item.requests).toHaveLength(1);
  expect(item.requests[0].url.searchParams.has("from")).toBe(false);
  expect(item.requests[0].url.searchParams.has("to")).toBe(false);
  edit(timeInput(item.root, "from"), from);
  await flushCommandUI();
  expect(item.requests).toHaveLength(1);
  expect(
    item.root.querySelector("[data-applied-audit-window]")?.textContent,
  ).not.toContain(from);
  commandButton(item.root, "重置").click();
  await flushCommandUI();
  expect(item.requests).toHaveLength(1);
  expect(item.root.querySelector("[data-applied-audit-window]")).toBeNull();
});
