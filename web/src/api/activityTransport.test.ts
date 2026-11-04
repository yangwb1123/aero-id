import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";

const clients: AeroIdClient[] = [];
const generated = "2026-10-25T22:15:00Z";
const cursor = "original/+opaque?cursor=%&scope=unchanged";
const event = { event_id: "activity-1", event_type: "message.sent" };
function json(data: unknown): Response {
  return new Response(JSON.stringify({ data }), {
    headers: { "Content-Type": "application/json" },
  });
}
function clientFor(fetcher: typeof fetch): AeroIdClient {
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "isolated-fixture-marker",
    fetcher,
  );
  clients.push(client);
  return client;
}
afterEach(() => {
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
});

describe("original local activity transport", () => {
  it("retains exact root metadata without inferring complete or snapshot freshness", async () => {
    const data = {
      events: [event],
      next_cursor: cursor,
      partial: true,
      generated_at: generated,
      source_errors: { "aero-im": "source.unavailable" },
      stale_datasets: ["aero-im.activity_summary"],
      complete: true,
      coverage: ["not-a-contract"],
    };
    const fetcher = vi.fn(async () => json(data));
    const page = await clientFor(fetcher).listActivity();
    expect(page).toEqual({
      items: [event],
      nextCursor: cursor,
      partial: true,
      generated_at: generated,
      source_errors: data.source_errors,
      stale_datasets: data.stale_datasets,
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("keeps the opaque cursor and 50-item GET without tenant, source fan-out or command headers", async () => {
    const fetcher = vi.fn(async () => json({ events: [] }));
    await clientFor(fetcher).listActivity(cursor);
    const [input, init] = fetcher.mock.calls[0] as unknown as [
      RequestInfo | URL,
      RequestInit,
    ];
    const url = new URL(String(input));
    expect(url.pathname).toBe("/v1/me/activity");
    expect([...url.searchParams]).toEqual([
      ["cursor", cursor],
      ["limit", "50"],
    ]);
    expect(init.method).toBe("GET");
    expect(init.body).toBeUndefined();
    expect(new Headers(init.headers).has("Idempotency-Key")).toBe(false);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("does not conceal a bad root events field with a valid legacy snapshot", async () => {
    const client = clientFor(async () =>
      json({
        events: "not-an-array",
        snapshots: [
          { dataset: "aero-im.activity_summary", data: { events: [event] } },
        ],
      }),
    );
    await expect(client.listActivity()).rejects.toMatchObject({
      code: "response.invalid",
    });
  });

  it("treats the actual HTTP nil-slice serialization as an empty local page, not fallback", async () => {
    const client = clientFor(async () =>
      json({
        events: null,
        next_cursor: "",
        partial: false,
        generated_at: generated,
        source_errors: null,
        stale_datasets: null,
        snapshots: [
          { dataset: "aero-im.activity_summary", data: { events: [event] } },
        ],
      }),
    );
    await expect(client.listActivity()).resolves.toMatchObject({
      items: [],
      nextCursor: "",
      partial: false,
      generated_at: generated,
      source_errors: null,
      stale_datasets: null,
    });
  });

  it("forwards a scoped abort during fetch and never automatically retries", async () => {
    const fetcher = vi.fn(
      (_input: RequestInfo | URL, init?: RequestInit) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () =>
            reject(new DOMException("Aborted", "AbortError")),
          );
        }),
    );
    const client = clientFor(fetcher);
    const controller = new AbortController();
    const pending = client.listActivity(cursor, controller.signal);
    const rejected = expect(pending).rejects.toMatchObject({
      code: "request.canceled",
    });
    controller.abort();
    await rejected;
    expect(fetcher.mock.calls[0]?.[1]?.signal?.aborted).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("cancels while the response body is pending, preserving the original transport boundary", async () => {
    let body!: ReadableStreamDefaultController<Uint8Array>;
    const fetcher = vi.fn(
      async (_input: RequestInfo | URL, init?: RequestInit) => {
        const response = new Response(
          new ReadableStream<Uint8Array>({
            start(controller) {
              body = controller;
            },
          }),
        );
        init?.signal?.addEventListener("abort", () =>
          body.error(new DOMException("Aborted", "AbortError")),
        );
        return response;
      },
    );
    const controller = new AbortController();
    const pending = clientFor(fetcher).listActivity(
      undefined,
      controller.signal,
    );
    const rejected = expect(pending).rejects.toMatchObject({
      code: "request.canceled",
    });
    await Promise.resolve();
    controller.abort();
    await rejected;
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("does not fetch with an already aborted original signal", async () => {
    const fetcher = vi.fn(async () => json({ events: [] }));
    const controller = new AbortController();
    controller.abort();
    await expect(
      clientFor(fetcher).listActivity(undefined, controller.signal),
    ).rejects.toMatchObject({ code: "request.canceled" });
    expect(fetcher).not.toHaveBeenCalled();
  });
});
