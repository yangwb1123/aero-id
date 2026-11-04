import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import ActivityPage from "./ActivityPage.vue";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  unmountCommandTests,
} from "../components/commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () => {
  const { defineComponent, h } = await import("vue");
  return {
    ...(
      await import("../components/commandTestFixtures")
    ).irisCommandTestStubs(),
    IrisAlert: defineComponent({
      props: { title: String },
      setup:
        (props, { slots }) =>
        () =>
          h("aside", [h("strong", props.title), slots.default?.()]),
    }),
  };
});
const cursor = "original/+opaque?cursor=%&scope=unchanged";
const event = {
  event_id: "activity-original",
  source: "aero-im",
  occurred_at: "2026-10-24T10:00:00Z",
  event_type: "message.sent",
  status: "recorded",
};
const data = {
  events: [event],
  next_cursor: cursor,
  partial: true,
  generated_at: "2026-10-25T22:15:00Z",
  source_errors: { "aero-im": "source.unavailable" },
  stale_datasets: ["aero-im.activity_summary"],
};
const clients: AeroIdClient[] = [];
const cleanup: Array<() => void> = [];
function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status });
}
function page(id: string, next = "") {
  return {
    ...data,
    events: [{ ...event, event_id: id }],
    next_cursor: next,
    partial: false,
    source_errors: {},
    stale_datasets: [],
  };
}
function failure(): Response {
  return json(
    {
      error: { code: "activity.unavailable", message: "受控本地活动读取故障" },
    },
    503,
  );
}
function mountFlow(
  reply: (
    url: URL,
    index: number,
    signal?: AbortSignal | null,
  ) => Promise<Response> | Response = () => json({ data }),
) {
  const requests: { url: URL; signal?: AbortSignal | null }[] = [];
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "isolated-fixture-marker",
    async (input, init) => {
      expect(init?.method).toBe("GET");
      expect(init?.body).toBeUndefined();
      expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
      const url = new URL(String(input));
      expect(url.pathname).toBe("/v1/me/activity");
      expect(url.searchParams.get("limit")).toBe("50");
      expect(
        [...url.searchParams.keys()].every((key) =>
          ["cursor", "limit"].includes(key),
        ),
      ).toBe(true);
      requests.push({ url, signal: init?.signal });
      return reply(url, requests.length - 1, init?.signal);
    },
  );
  clients.push(client);
  return { ...mountCommandTest(ActivityPage, { client }), requests };
}
function heldRead(stage: "fetch" | "body") {
  let resolve!: (response: Response) => void;
  const pending = new Promise<Response>((accept) => {
    resolve = accept;
  });
  let stream!: ReadableStreamDefaultController<Uint8Array>;
  const response = new Response(
    new ReadableStream<Uint8Array>({
      start: (controller) => (stream = controller),
    }),
  );
  let finished = false;
  const release = (id: string) => {
    if (finished) return;
    finished = true;
    const payload = { data: page(id) };
    if (stage === "fetch") resolve(json(payload));
    else {
      stream.enqueue(new TextEncoder().encode(JSON.stringify(payload)));
      stream.close();
    }
  };
  cleanup.push(() => release("late-cleanup"));
  // Intentionally ignores AbortSignal: adoption still needs a generation guard.
  return { read: () => (stage === "fetch" ? pending : response), release };
}
afterEach(async () => {
  unmountCommandTests();
  cleanup.splice(0).forEach((release) => release());
  await flushCommandUI();
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
});

describe("recent activity original-local-read flow", () => {
  it("shows actual partial/stale/failure metadata and keeps event time distinct without rendering unapproved JSON", async () => {
    const flow = mountFlow(() =>
      json({
        data: {
          ...data,
          events: [
            {
              ...event,
              body: "UNAPPROVED-BODY",
              bytes: "UNAPPROVED-BYTES",
              extra: { token: "UNAPPROVED-JSON" },
            },
          ],
          complete: true,
        },
      }),
    );
    await flushCommandUI();
    expect(flow.root.textContent).toContain("partial=true");
    expect(flow.root.textContent).toContain("source.unavailable");
    expect(flow.root.textContent).toContain("aero-im.activity_summary");
    expect(flow.root.querySelector("time")?.dateTime).toBe(data.generated_at);
    const table = flow.root.querySelector("table")!;
    expect(table.textContent).toContain(event.occurred_at);
    expect(table.textContent).not.toContain(data.generated_at);
    expect(flow.root.innerHTML).not.toContain("UNAPPROVED");
    expect(flow.root.textContent).toContain(
      "不是事件发生时间、来源版本或新鲜度/因果水位",
    );
    expect(flow.requests).toHaveLength(1);
  });

  it.each([[], null])(
    "describes a successful empty local page without claiming source completeness: %j",
    async (events) => {
      const flow = mountFlow(() =>
        json({ data: { events, next_cursor: "", partial: false } }),
      );
      await flushCommandUI();
      expect(flow.root.textContent).toContain("本次成功读取的页未返回活动");
      expect(flow.root.textContent).toContain("不证明来源全量为空");
      expect(flow.root.textContent).toContain("不代表完整覆盖");
      expect(flow.root.textContent).toContain("来源故障状态未知");
      expect(flow.root.querySelector("table")).toBeNull();
      expect(flow.requests).toHaveLength(1);
    },
  );

  it("rejects invalid metadata without an empty-state claim, then explicitly retries the original first page", async () => {
    const flow = mountFlow((_url, index) =>
      json({
        data: index ? page("recovered-first") : { ...data, partial: "false" },
      }),
    );
    await flushCommandUI();
    expect(flow.root.textContent).toContain("活动响应或元数据无效");
    expect(flow.root.querySelector("[data-activity-summary]")).toBeNull();
    expect(flow.root.querySelector("[data-activity-empty]")).toBeNull();
    expect(flow.requests).toHaveLength(1);
    commandButton(flow.root, "重试").click();
    await flushCommandUI();
    expect(flow.root.textContent).toContain("recovered-first");
    expect(
      flow.requests.map(({ url }) => url.searchParams.get("cursor")),
    ).toEqual([null, null]);
  });

  it("keeps prior rows, per-page warning metadata and the original cursor across a bad next page and explicit retry", async () => {
    const flow = mountFlow((_url, index) => {
      if (!index) return json({ data });
      if (index === 1)
        return json({ data: { ...page("REJECTED-NEXT"), source_errors: [] } });
      return json({ data: page("activity-next") });
    });
    await flushCommandUI();
    commandButton(flow.root, "加载更多").click();
    await flushCommandUI();
    expect(flow.root.textContent).toContain("activity-original");
    expect(flow.root.textContent).not.toContain("REJECTED-NEXT");
    expect(flow.root.textContent).toContain("保留上次已查看的页面与原游标");
    const query = flow.requests.at(-1)!.url.search;
    commandButton(flow.root, "重试").click();
    await flushCommandUI();
    expect(flow.requests.at(-1)!.url.search).toBe(query);
    expect(flow.requests.at(-1)!.url.searchParams.get("cursor")).toBe(cursor);
    expect(flow.root.textContent).toContain("activity-original");
    expect(flow.root.textContent).toContain("activity-next");
    const summaries = flow.root.querySelectorAll("[data-activity-summary]");
    expect(summaries).toHaveLength(2);
    expect(summaries[0].textContent).toContain("partial=true");
    expect(summaries[1].textContent).toContain("partial=false");
    expect(summaries[0].textContent).toContain("source.unavailable");
    expect(flow.requests).toHaveLength(3);
  });

  it.each(["2026-10-25T24:00:00Z", "2026-10-25T24:00:00+08:00"])(
    "rejects normalized 24:00 metadata and retries the exact viewed cursor: %s",
    async (invalidTime) => {
      const flow = mountFlow((_url, index) => {
        if (!index) return json({ data });
        if (index === 1)
          return json({
            data: {
              ...page("REJECTED-NORMALIZED-TIME"),
              generated_at: invalidTime,
            },
          });
        return json({ data: page("recovered-time-next") });
      });
      await flushCommandUI();
      commandButton(flow.root, "加载更多").click();
      await flushCommandUI();
      expect(flow.root.textContent).toContain("活动响应或元数据无效");
      expect(flow.root.textContent).toContain("activity-original");
      expect(flow.root.textContent).not.toContain("REJECTED-NORMALIZED-TIME");
      expect(flow.root.querySelector("time")?.dateTime).toBe(data.generated_at);
      expect(
        flow.root.querySelectorAll("[data-activity-summary]"),
      ).toHaveLength(1);
      const failedQuery = flow.requests.at(-1)!.url.search;
      expect(flow.requests.at(-1)!.url.searchParams.get("cursor")).toBe(cursor);
      commandButton(flow.root, "重试").click();
      await flushCommandUI();
      expect(flow.requests.at(-1)!.url.search).toBe(failedQuery);
      expect(flow.root.textContent).toContain("activity-original");
      expect(flow.root.textContent).toContain("recovered-time-next");
      expect(flow.requests).toHaveLength(3);
    },
  );

  it("keeps viewed rows on failed refresh, retries no cursor, and replaces them only on successful explicit local refresh", async () => {
    const flow = mountFlow((_url, index) =>
      index === 1
        ? failure()
        : json({ data: index ? page("refreshed-first") : data }),
    );
    await flushCommandUI();
    commandButton(flow.root, "刷新本地活动").click();
    await flushCommandUI();
    expect(flow.root.textContent).toContain("activity-original");
    expect(flow.root.textContent).toContain("受控本地活动读取故障");
    commandButton(flow.root, "重试").click();
    await flushCommandUI();
    expect(
      flow.requests.map(({ url }) => url.searchParams.get("cursor")),
    ).toEqual([null, null, null]);
    expect(flow.root.textContent).not.toContain("activity-original");
    expect(flow.root.textContent).toContain("refreshed-first");
    expect(flow.root.querySelectorAll("[data-activity-summary]")).toHaveLength(
      1,
    );
  });

  it("rejects cursor cycles without consuming the original next cursor or losing viewed rows", async () => {
    const flow = mountFlow((_url, index) =>
      json({ data: index ? page("CYCLIC-NEXT", cursor) : data }),
    );
    await flushCommandUI();
    commandButton(flow.root, "加载更多").click();
    await flushCommandUI();
    expect(flow.root.textContent).toContain("分页游标出现循环");
    expect(flow.root.textContent).not.toContain("CYCLIC-NEXT");
    expect(flow.root.textContent).toContain("activity-original");
    commandButton(flow.root, "重试").click();
    await flushCommandUI();
    expect(flow.requests.at(-1)!.url.searchParams.get("cursor")).toBe(cursor);
  });

  for (const stage of ["fetch", "body"] as const) {
    it(`cancels a pending ${stage} page on explicit refresh and rejects its late response`, async () => {
      const held = heldRead(stage);
      const flow = mountFlow((_url, index) =>
        index === 1
          ? held.read()
          : json({ data: index ? page("refreshed-current") : data }),
      );
      await flushCommandUI();
      commandButton(flow.root, "加载更多").click();
      await flushCommandUI();
      expect(flow.requests[1].signal?.aborted).toBe(false);
      commandButton(flow.root, "刷新本地活动").click();
      await flushCommandUI();
      expect(flow.requests[1].signal?.aborted).toBe(true);
      held.release("LATE-PAGE");
      await flushCommandUI();
      expect(flow.root.textContent).toContain("refreshed-current");
      expect(flow.root.textContent).not.toMatch(/LATE-PAGE|activity-original/);
      expect(flow.requests).toHaveLength(3);
    });

    it(`clears the old scope, aborts ${stage} and refuses late content without an automatic replacement read`, async () => {
      const held = heldRead(stage);
      const flow = mountFlow((_url, index) =>
        index === 0 ? held.read() : json({ data: page("current-scope") }),
      );
      await flushCommandUI();
      flow.scope.value = "different-authenticated-scope";
      await flushCommandUI();
      expect(flow.requests[0].signal?.aborted).toBe(true);
      held.release("LATE-OTHER-SCOPE");
      await flushCommandUI();
      expect(flow.root.textContent).toContain("读取范围已变化");
      expect(flow.root.textContent).not.toContain("LATE-OTHER-SCOPE");
      expect(flow.requests).toHaveLength(1);
      commandButton(flow.root, "刷新本地活动").click();
      await flushCommandUI();
      expect(flow.root.textContent).toContain("current-scope");
      expect(flow.requests).toHaveLength(2);
    });

    it(`aborts ${stage} on unmount and never adopts or reissues through an old refresh listener`, async () => {
      const held = heldRead(stage);
      const flow = mountFlow(() => held.read());
      await flushCommandUI();
      const refresh = commandButton(flow.root, "刷新本地活动");
      unmountCommandTests();
      expect(flow.requests[0].signal?.aborted).toBe(true);
      refresh.click();
      held.release("LATE-UNMOUNT");
      await flushCommandUI();
      expect(flow.root.textContent).not.toContain("LATE-UNMOUNT");
      expect(flow.requests).toHaveLength(1);
    });
  }

  it("does not use a previous visible activity record as permission after the current hint becomes unknown", async () => {
    const flow = mountFlow();
    await flushCommandUI();
    expect(flow.root.textContent).toContain("activity-original");
    flow.report.value = undefined;
    await flushCommandUI();
    expect(flow.root.textContent).toContain("当前读取资格未确认");
    expect(flow.root.textContent).not.toContain("activity-original");
    expect(commandButton(flow.root, "刷新本地活动").disabled).toBe(true);
    expect(flow.requests).toHaveLength(1);
  });
});
