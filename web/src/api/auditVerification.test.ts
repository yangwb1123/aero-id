import { describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";
import {
  auditVerificationPartition,
  type AuditVerificationEndpoint,
  type AuditVerificationPage,
} from "./auditVerification";

const selection = {
  source: "业务/审计",
  partition: "source:原分区/?&",
  tenantID: "tenant:original",
};
const canonicalPartition = `${selection.tenantID}:${selection.partition}`;
const cursor = "original/opaque?scope=%&cursor=unchanged";

function endpoint(
  sequence: string,
  row: 1 | 2,
  signature_version: 0 | 1 = 1,
): AuditVerificationEndpoint {
  return {
    id: `00000000-0000-0000-0000-00000000000${row}`,
    chain_sequence: sequence,
    record_hash: String(row).repeat(64),
    signature_version,
  };
}

const emptyEndpoint = {
  id: "",
  chain_sequence: "0",
  record_hash: "",
  signature_version: 0,
} as const;

function first(): AuditVerificationPage {
  return {
    source: selection.source,
    partition: canonicalPartition,
    head: endpoint("52", 2),
    last: endpoint("50", 1),
    page_start_sequence: "1",
    page_count: "50",
    verified_count: "50",
    limit: 50,
    next_cursor: cursor,
    complete: false,
    verified: false,
    empty: false,
    status: "in_progress",
  };
}

function terminal(): AuditVerificationPage {
  const initial = first();
  return {
    ...initial,
    last: initial.head,
    page_start_sequence: "51",
    page_count: "2",
    verified_count: "52",
    next_cursor: "",
    complete: true,
    verified: true,
    status: "verified",
  };
}

function json(data: unknown): Response {
  return Response.json({ data }, { headers: { "Cache-Control": "no-store" } });
}

function clientFor(fetcher: typeof fetch): AeroIdClient {
  return new AeroIdClient(
    "https://id.example/v1",
    () => "fixture-access",
    fetcher,
  );
}

describe("audit verification page transport", () => {
  it("sends only the exact selectors, then only the opaque continuation", async () => {
    const fetcher = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(json({ ...first(), extra_payload: "discarded" }))
      .mockResolvedValueOnce(json(terminal()));
    const client = clientFor(fetcher);
    const page = await client.verifyAuditChainPage(selection);
    expect(page).toEqual(first());
    expect(await client.verifyAuditChainPage({ previous: page })).toEqual(
      terminal(),
    );

    const selectors = [
      ["source", selection.source],
      ["partition", selection.partition],
    ];
    const continued = [["cursor", cursor]];
    const requests = [selectors, continued];
    expect(fetcher).toHaveBeenCalledTimes(2);
    fetcher.mock.calls.forEach(([target, options], index) => {
      const url = new URL(String(target));
      expect(url.pathname).toBe("/v1/audit/verify-page");
      expect([...url.searchParams]).toEqual(requests[index]);
      expect(options?.method).toBe("GET");
      expect(options?.body).toBeUndefined();
      const headers = new Headers(options?.headers);
      expect(headers.get("Authorization")).toBe("Bearer fixture-access");
      expect(headers.has("Idempotency-Key")).toBe(false);
    });
  });

  it("keeps int64 evidence exact above JavaScript's safe integer range", async () => {
    const previous = {
      ...first(),
      head: endpoint("9223372036854775807", 2),
      last: endpoint("9223372036854775805", 1),
      page_start_sequence: "9223372036854775756",
      verified_count: "9223372036854775805",
    };
    const finalPage = {
      ...terminal(),
      head: previous.head,
      last: previous.head,
      page_start_sequence: "9223372036854775806",
      verified_count: "9223372036854775807",
    };
    await expect(
      clientFor(async () => json(finalPage)).verifyAuditChainPage({ previous }),
    ).resolves.toEqual(finalPage);
  });

  it("accepts the explicit zero-value empty-chain page without claiming verification", async () => {
    const empty = {
      ...first(),
      limit: 3,
      head: emptyEndpoint,
      last: emptyEndpoint,
      page_start_sequence: "0",
      page_count: "0",
      verified_count: "0",
      next_cursor: "",
      complete: true,
      empty: true,
      status: "empty",
    };
    const fetcher = vi.fn<typeof fetch>().mockResolvedValueOnce(json(empty));
    const client = clientFor(fetcher);
    const result = await client.verifyAuditChainPage({
      ...selection,
      limit: 3,
    });
    expect(result).toEqual(empty);
    expect(
      new URL(String(fetcher.mock.calls[0][0])).searchParams.get("limit"),
    ).toBe("3");
    await expect(
      client.verifyAuditChainPage({ previous: result }),
    ).rejects.toMatchObject({
      code: "audit.verification_input_invalid",
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it.each([
    { source: "unexpected" },
    { partition: selection.partition },
    { partition: `other:${selection.partition}` },
    { head: { ...first().head, record_hash: "not-a-hash" } },
    { head: { ...first().head, id: emptyEndpoint.id } },
    { signature_version: 2, head: { ...first().head, signature_version: 2 } },
    { last: { ...first().last, id: first().head.id } },
    { page_count: 50 },
    { page_count: "050" },
    { page_count: "0" },
    {
      page_count: "49",
      verified_count: "49",
      last: endpoint("49", 1),
    },
    { page_count: "9223372036854775808" },
    { page_start_sequence: "2" },
    { verified_count: "51" },
    { limit: 100 },
    { next_cursor: "" },
    { next_cursor: "x".repeat(8193) },
    { complete: true },
    { verified: true },
    { empty: true },
    { status: "unknown" },
  ])("rejects a mismatched or malformed first page (%#)", async (patch) => {
    const client = clientFor(async () => json({ ...first(), ...patch }));
    await expect(client.verifyAuditChainPage(selection)).rejects.toMatchObject({
      code: "response.invalid",
    });
  });

  it.each([
    { head: { ...terminal().head, id: first().last.id } },
    { head: { ...terminal().head, chain_sequence: "53" } },
    { head: { ...terminal().head, record_hash: "e".repeat(64) } },
    { head: { ...terminal().head, signature_version: 0 } },
    { last: { ...terminal().last, record_hash: "e".repeat(64) } },
    { last: { ...terminal().last, signature_version: 0 } },
    { page_start_sequence: "50", page_count: "3" },
    {
      next_cursor: cursor,
      complete: false,
      verified: false,
      status: "in_progress",
    },
  ])(
    "rejects changed head, discontinuity or invalid completion (%#)",
    async (patch) => {
      const client = clientFor(async () => json({ ...terminal(), ...patch }));
      await expect(
        client.verifyAuditChainPage({ previous: first() }),
      ).rejects.toMatchObject({ code: "response.invalid" });
    },
  );

  it("rejects an unchanged cursor even if other progress fields move forward", async () => {
    const previous = { ...first(), head: endpoint("102", 2) };
    const client = clientFor(async () =>
      json({
        ...previous,
        page_start_sequence: "51",
        verified_count: "100",
        last: {
          ...endpoint("100", 1),
          id: "00000000-0000-0000-0000-000000000003",
        },
      }),
    );
    await expect(
      client.verifyAuditChainPage({ previous }),
    ).rejects.toMatchObject({
      code: "response.invalid",
    });
  });

  it("surfaces the sanitized server error without replaying or substituting the legacy verify endpoint", async () => {
    const fetcher = vi.fn<typeof fetch>().mockResolvedValueOnce(
      Response.json(
        {
          error: {
            code: "audit.verification_cursor_invalid",
            message: "invalid cursor",
            request_id: "request-1",
          },
        },
        { status: 400 },
      ),
    );
    await expect(
      clientFor(fetcher).verifyAuditChainPage({ previous: first() }),
    ).rejects.toMatchObject({
      status: 400,
      code: "audit.verification_cursor_invalid",
      requestId: "request-1",
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("propagates cancellation to the single GET", async () => {
    const controller = new AbortController();
    const fetcher = vi.fn<typeof fetch>(
      async (_target, options) =>
        new Promise((_resolve, reject) => {
          options?.signal?.addEventListener(
            "abort",
            () => reject(new Error("canceled")),
            { once: true },
          );
        }),
    );
    const pending = clientFor(fetcher).verifyAuditChainPage(
      selection,
      controller.signal,
    );
    controller.abort();
    await expect(pending).rejects.toMatchObject({ code: "request.canceled" });
    expect(fetcher.mock.calls[0][1]?.signal?.aborted).toBe(true);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it.each([
    { source: " " },
    { source: "x\n" },
    { source: "x\u0085" },
    { source: "中".repeat(43) },
    { partition: "\uD800" },
    { partition: "x\u00a0" },
    { partition: "" },
    { tenantID: "" },
    { limit: 0 },
    { limit: 101 },
    { limit: 2.5 },
  ])(
    "rejects invalid selectors without making a request (%#)",
    async (patch) => {
      const fetcher = vi.fn<typeof fetch>();
      await expect(
        clientFor(fetcher).verifyAuditChainPage({ ...selection, ...patch }),
      ).rejects.toMatchObject({ code: "audit.verification_input_invalid" });
      expect(fetcher).not.toHaveBeenCalled();
    },
  );
});

describe("tenant-bound audit verification partition", () => {
  it("removes exactly the verified tenant prefix and retains the remainder byte-for-byte", () => {
    expect(
      auditVerificationPartition(canonicalPartition, selection.tenantID),
    ).toBe(selection.partition);
    expect(
      auditVerificationPartition(
        "tenant:original:tenant:original:scope",
        selection.tenantID,
      ),
    ).toBe("tenant:original:scope");
  });

  it.each([
    "other:partition",
    "tenant:original:",
    "tenant:original: trimmed",
    "tenant:original:control\u0000",
  ])("rejects a mismatched prefix or malformed suffix (%#)", (partition) => {
    expect(
      auditVerificationPartition(partition, selection.tenantID),
    ).toBeUndefined();
  });
});
