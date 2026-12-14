import { describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";

const jobID = "01800000-0000-7000-8000-000000000003";
const item = {
  source: "aero-vault",
  dataset: "aero-vault.usage",
  execution_attempt: 2,
  state: "current",
};
const observation = {
  job_id: jobID,
  observed_at: "2026-10-16T09:04:00.123456789Z",
  status: "observed",
  items: [item],
};

function transportFixture(data: unknown) {
  const fetcher = vi.fn(
    async (_input: RequestInfo | URL, _init?: RequestInit) =>
      Response.json({ data }),
  );
  return {
    fetcher,
    client: new AeroIdClient(
      "https://accounts.example.test/v1",
      () => "projection-fixture",
      fetcher,
    ),
  };
}

describe("sync projection visibility transport", () => {
  it.each([observation, { ...observation, status: "unverified", items: [] }])(
    "reads the bound job's $status observation",
    async (value) => {
      const { client, fetcher } = transportFixture(value);
      const result = await client.getSyncProjectionVisibility(jobID);
      expect(result).toEqual(value);
      expect(fetcher).toHaveBeenCalledOnce();
      const [input, init] = fetcher.mock.calls[0];
      expect(String(input)).toBe(
        `https://accounts.example.test/v1/sync/jobs/${jobID}/projection-visibility`,
      );
      expect(init).toMatchObject({ method: "GET", credentials: "omit" });
      expect(init?.body).toBeUndefined();
    },
  );

  it.each([
    { job_id: "01800000-0000-7000-8000-000000000004" },
    { observed_at: "2026-10-16T09:04:00+00:00" },
    { observed_at: "2026-02-30T09:04:00Z" },
    { observed_at: "2026-10-16T09:04:00.1234567890Z" },
    { status: "unverified" },
    { status: "fresh" },
    { items: [] },
    { items: null },
    { items: Array(12).fill(item) },
    { items: [item, item] },
    { items: [{ ...item, source: "snaplink" }] },
    { items: [{ ...item, dataset: "aero-vault.objects" }] },
    { items: [{ ...item, state: "fresh" }] },
    { items: [{ ...item, execution_attempt: 0 }] },
    { items: [{ ...item, execution_attempt: 1.25 }] },
    { items: [{ ...item, execution_attempt: "2" }] },
    { items: [{ ...item, execution_attempt: Number.MAX_SAFE_INTEGER + 1 }] },
    { items: [{ ...item, revision: "private-field" }] },
    { snapshot: "private-field" },
  ])("rejects an invalid observation %j", async (patch) => {
    const { client } = transportFixture({ ...observation, ...patch });
    await expect(
      client.getSyncProjectionVisibility(jobID),
    ).rejects.toMatchObject({
      code: "response.invalid",
    });
  });

  it.each(["../turn", "00000000-0000-0000-0000-000000000000"])(
    "refuses an invalid job ID before requesting %s",
    async (id) => {
      const { client, fetcher } = transportFixture(observation);
      await expect(
        client.getSyncProjectionVisibility(id),
      ).rejects.toMatchObject({
        code: "request.invalid",
      });
      expect(fetcher).not.toHaveBeenCalled();
    },
  );
});
