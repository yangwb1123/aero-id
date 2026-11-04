import { describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";
const parent = "01800000-0000-7000-8000-0000000000aa";
const child = "01800000-0000-7000-8000-0000000000ab";
const key = `audit-export-continuation:${parent}`;
function setup(data: unknown) {
  const fetcher = vi.fn(
    async () => new Response(JSON.stringify({ data }), { status: 201 }),
  );
  return {
    fetcher,
    client: new AeroIdClient(
      "https://id.example/v1",
      () => "in-memory-fixture",
      fetcher as typeof fetch,
    ),
  };
}
describe("existing audit export continuation HTTP contract", () => {
  it("sends only the original parent and durable derived body/header key; ignores response URL", async () => {
    const { client, fetcher } = setup({
      job_id: child,
      status: "pending",
      download_url: "https://untrusted.invalid/secret",
    });
    expect(
      await client.compliance.createAuditExportContinuation(parent),
    ).toEqual({ job_id: child, status: "pending" });
    const [url, init] = fetcher.mock.calls[0] as unknown as [URL, RequestInit];
    expect(url.href).toBe("https://id.example/v1/audit/export");
    expect(init.method).toBe("POST");
    expect(init.credentials).toBe("omit");
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(key);
    expect(JSON.parse(String(init.body))).toEqual({
      idempotency_key: key,
      continuation_job_id: parent,
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
  it("keeps initial export signature/body unchanged", async () => {
    const { client, fetcher } = setup({ job_id: child });
    await client.compliance.createAuditExport("initial-key");
    const [, init] = fetcher.mock.calls[0] as unknown as [URL, RequestInit];
    expect(JSON.parse(String(init.body))).toEqual({
      idempotency_key: "initial-key",
    });
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(
      "initial-key",
    );
  });
  it.each([
    "",
    " ",
    parent.toUpperCase(),
    ` ${parent}`,
    `${parent} `,
    "00000000-0000-0000-0000-000000000000",
    "alias",
  ])("rejects noncanonical parent %s before transport", async (id) => {
    const { client, fetcher } = setup({ job_id: child, status: "pending" });
    await expect(
      client.compliance.createAuditExportContinuation(id),
    ).rejects.toMatchObject({ code: "request.invalid" });
    expect(fetcher).not.toHaveBeenCalled();
  });
  it.each([
    {},
    { id: child, status: "pending" },
    { operation_id: child, status: "pending" },
    { job_id: null, status: "pending" },
    { job_id: [child], status: "pending" },
    { job_id: "00000000-0000-0000-0000-000000000000", status: "pending" },
    { job_id: parent, status: "pending" },
    { job_id: child.toUpperCase(), status: "pending" },
    { job_id: ` ${child}`, status: "pending" },
    { job_id: child },
    { job_id: child, status: ["pending"] },
    { job_id: child, status: "requested" },
    { job_id: child, status: "canceled" },
    { job_id: child, status: " pending" },
    { job_id: child, data: { status: "pending" } },
  ])("rejects bad receipt without retry or raw content %#", async (data) => {
    const { client, fetcher } = setup({
      ...data,
      secret: "private-error-do-not-display",
    });
    await expect(
      client.compliance.createAuditExportContinuation(parent),
    ).rejects.toMatchObject({ code: "response.invalid" });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
  it.each([
    "pending",
    "running",
    "completed",
    "partially_completed",
    "failed",
    "unknown",
  ])("accepts the exact Job family status %s", async (status) => {
    const { client } = setup({ job_id: child, status });
    expect(
      await client.compliance.createAuditExportContinuation(parent),
    ).toEqual({ job_id: child, status });
  });
});
