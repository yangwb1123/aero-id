import { afterEach, expect, it, vi } from "vitest";
import { AeroIdClient, type AuditEventFilters } from "./aeroId";

const clients: AeroIdClient[] = [];
afterEach(() => {
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it("encodes exact RFC3339Nano bounds alongside the original identity filters, 50-item budget and opaque cursor", async () => {
  const fetcher = vi.fn(
    async () =>
      new Response(
        JSON.stringify({
          data: { events: [], next_cursor: "next/original+%" },
        }),
      ),
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-fixture-marker",
    fetcher as typeof fetch,
  );
  clients.push(client);
  const filters = {
    from: "2026-10-21T08:00:00.123456788+08:00",
    to: "2026-10-21T00:00:00.123456789Z",
    source: "aero-vault",
    action: "audit.viewed",
    operationID: "01800000-0000-7000-8000-000000000003",
    accountID: "01800000-0000-7000-8000-000000000002",
    requestID: "original/request?part=1&marker=%+",
  };
  const controller = new AbortController();
  const page = await client.listAuditEvents(
    filters,
    "opaque/original?part=1&+%",
    controller.signal,
  );
  const [input, init] = (
    fetcher.mock.calls as unknown as [URL, RequestInit][]
  )[0];
  const url = new URL(String(input));
  expect(init.method).toBe("GET");
  expect(url.pathname).toBe("/v1/audit/events");
  expect(Object.fromEntries(url.searchParams)).toEqual({
    from: filters.from,
    to: filters.to,
    source: filters.source,
    action: filters.action,
    operation_id: filters.operationID,
    account_id: filters.accountID,
    request_id: filters.requestID,
    cursor: "opaque/original?part=1&+%",
    limit: "50",
  });
  expect(url.search).toContain("%2B08%3A00");
  expect(init.signal?.aborted).toBe(false);
  expect(page).toEqual({ items: [], nextCursor: "next/original+%" });
});

it.each<AuditEventFilters>([
  {},
  { from: "2026-10-21T00:00:00.000000001Z" },
  { to: "2026-10-21T08:00:00.000000002+08:00" },
])(
  "omits absent bounds independently without adding navigation or tenant parameters: %j",
  async (filters) => {
    const seen: URL[] = [];
    const client = new AeroIdClient(
      "https://accounts.example.test/v1",
      () => "component-fixture-marker",
      (async (input) => {
        seen.push(new URL(String(input)));
        return new Response('{"data":{"events":[]}}');
      }) as typeof fetch,
    );
    clients.push(client);
    await client.listAuditEvents(filters);
    expect(seen).toHaveLength(1);
    expect(Object.fromEntries(seen[0].searchParams)).toEqual({
      ...filters,
      limit: "50",
    });
  },
);

it("propagates external cancellation through the time-window response body without a second request", async () => {
  const seen: { url: URL; signal?: AbortSignal | null }[] = [];
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-fixture-marker",
    (async (input, init) => {
      seen.push({ url: new URL(String(input)), signal: init?.signal });
      return new Response(
        new ReadableStream<Uint8Array>({
          start(stream) {
            init?.signal?.addEventListener(
              "abort",
              () => stream.error(new DOMException("aborted", "AbortError")),
              { once: true },
            );
          },
        }),
      );
    }) as typeof fetch,
  );
  clients.push(client);
  const controller = new AbortController();
  const pending = client.listAuditEvents(
    { from: "2026-10-21T00:00:00.123456789Z" },
    "original-cursor",
    controller.signal,
  );
  controller.abort();
  await expect(pending).rejects.toMatchObject({ code: "request.canceled" });
  expect(seen).toHaveLength(1);
  expect(seen[0].signal?.aborted).toBe(true);
  expect(seen[0].url.searchParams.get("cursor")).toBe("original-cursor");
  expect(seen[0].url.searchParams.get("from")).toBe(
    "2026-10-21T00:00:00.123456789Z",
  );
});

it("retains the original 15-second GET deadline for a window and never retries automatically", async () => {
  vi.useFakeTimers();
  const fetcher = vi.fn(
    (_input: RequestInfo | URL, init?: RequestInit) =>
      new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener(
          "abort",
          () => reject(new DOMException("aborted", "AbortError")),
          { once: true },
        );
      }),
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-fixture-marker",
    fetcher as typeof fetch,
  );
  clients.push(client);
  const pending = client.listAuditEvents({ to: "2026-10-21T00:00:00Z" });
  const rejected = expect(pending).rejects.toMatchObject({
    code: "network.timeout",
  });
  await vi.advanceTimersByTimeAsync(15_000);
  await rejected;
  expect(fetcher).toHaveBeenCalledTimes(1);
});

it("retains the original 2MiB JSON body budget for the time-window read", async () => {
  const fetcher = vi.fn(
    async () =>
      new Response('{"data":{"events":[]}}', {
        headers: { "Content-Length": String(2 * 1024 * 1024 + 1) },
      }),
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "component-fixture-marker",
    fetcher as typeof fetch,
  );
  clients.push(client);
  await expect(
    client.listAuditEvents({ from: "2026-10-21T00:00:00Z" }),
  ).rejects.toMatchObject({ code: "response.too_large" });
  expect(fetcher).toHaveBeenCalledTimes(1);
});
