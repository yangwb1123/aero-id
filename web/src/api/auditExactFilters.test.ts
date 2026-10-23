import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient, type AuditEventFilters } from "./aeroId";

const actorUID = " Actor:操作者/part?x=1&tenant_id=other+%#@EXAMPLE,e\u0301 ";
const resourceType = "Sync_Job.+%";
const cursor = "opaque:original/part?value=%+&next=1";
const clients: AeroIdClient[] = [];
function setup(status = 200) {
  const fetcher = vi.fn(
    async (_input: RequestInfo | URL, _init?: RequestInit) =>
      new Response(
        JSON.stringify(
          status === 200
            ? { data: { events: [], next_cursor: "next:opaque" } }
            : { error: { code: "audit.list_failed", message: "受控查询故障" } },
        ),
        { status },
      ),
  );
  const client = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "non-jwt-fixture-marker",
    fetcher,
  );
  clients.push(client);
  return { client, fetcher };
}
afterEach(() => {
  clients.splice(0).forEach((client) => client.cancelPendingReads());
  vi.restoreAllMocks();
});

describe("audit exact filter transport", () => {
  it("encodes each opaque value once on the original GET without splitting, trimming, normalizing or adding a tenant/resource path", async () => {
    const { client, fetcher } = setup();
    const filters: AuditEventFilters = {
      actorUID,
      resourceType,
      source: "aero-id",
      action: "sync.completed",
      operationID: "01800000-0000-7000-8000-000000000003",
      accountID: "01800000-0000-7000-8000-000000000002",
      requestID: "request:original?part=%+&value=1",
    };
    const controller = new AbortController();
    await expect(
      client.listAuditEvents(filters, cursor, controller.signal),
    ).resolves.toEqual({ items: [], nextCursor: "next:opaque" });
    expect(fetcher).toHaveBeenCalledTimes(1);
    const [input, init] = fetcher.mock.calls[0];
    const url = new URL(String(input));
    expect(url.pathname).toBe("/v1/audit/events");
    expect([...url.searchParams.entries()]).toEqual([
      ["source", filters.source],
      ["action", filters.action],
      ["actor_uid", actorUID],
      ["resource_type", resourceType],
      ["operation_id", filters.operationID],
      ["account_id", filters.accountID],
      ["request_id", filters.requestID],
      ["cursor", cursor],
      ["limit", "50"],
    ]);
    expect(url.hash).toBe("");
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
    expect(init?.credentials).toBe("omit");
    expect(new Headers(init?.headers).get("Idempotency-Key")).toBeNull();
  });

  it.each([{}, { actorUID: "", resourceType: "" }])(
    "omits empty and absent exact conditions: %j",
    async (filters) => {
      const { client, fetcher } = setup();
      await client.listAuditEvents(filters);
      const url = new URL(String(fetcher.mock.calls[0][0]));
      expect([...url.searchParams.entries()]).toEqual([["limit", "50"]]);
    },
  );

  it.each([
    { actorUID, resourceType: "" },
    { actorUID: "", resourceType },
  ])("keeps independent conditions independent: %j", async (filters) => {
    const { client, fetcher } = setup();
    await client.listAuditEvents(filters);
    const query = new URL(String(fetcher.mock.calls[0][0])).searchParams;
    expect(query.getAll("actor_uid")).toEqual(
      filters.actorUID ? [actorUID] : [],
    );
    expect(query.getAll("resource_type")).toEqual(
      filters.resourceType ? [resourceType] : [],
    );
    expect([...query.keys()].sort()).toEqual(
      ["limit", filters.actorUID ? "actor_uid" : "resource_type"].sort(),
    );
  });

  it("propagates query failure without automatic retries; an explicit retry keeps the exact conditions and cursor", async () => {
    const { client, fetcher } = setup(503);
    const filters = { actorUID, resourceType };
    for (let attempt = 0; attempt < 2; attempt++) {
      await expect(
        client.listAuditEvents(filters, cursor),
      ).rejects.toMatchObject({
        status: 503,
        code: "audit.list_failed",
      });
      expect(fetcher).toHaveBeenCalledTimes(attempt + 1);
      const url = new URL(String(fetcher.mock.calls[attempt][0]));
      expect([...url.searchParams.entries()]).toEqual([
        ["actor_uid", actorUID],
        ["resource_type", resourceType],
        ["cursor", cursor],
        ["limit", "50"],
      ]);
    }
  });

  it("retains the original signal cancellation without issuing a new read", async () => {
    const { client, fetcher } = setup();
    const controller = new AbortController();
    controller.abort();
    await expect(
      client.listAuditEvents(
        { actorUID, resourceType },
        cursor,
        controller.signal,
      ),
    ).rejects.toMatchObject({ code: "request.canceled" });
    expect(fetcher).not.toHaveBeenCalled();
  });
});
