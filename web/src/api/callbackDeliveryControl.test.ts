import { describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";

const id = "01800000-0000-7000-8000-0000000000a1";
const path = `https://accounts.example.test/v1/admin/callback-subscriptions/${id}/delivery-state`;
const original = {
  subscription_id: id,
  paused: false,
  revision: "9007199254740993",
};
const updated = { ...original, paused: true, revision: "9007199254740994" };

function clientFor(data: unknown) {
  const fetcher = vi.fn(
    async (_input: RequestInfo | URL, _init?: RequestInit) =>
      Response.json({ data }),
  );
  const { callbacks } = new AeroIdClient(
    "https://accounts.example.test/v1",
    () => "callback-fixture-marker",
    fetcher,
  );
  return { callbacks, fetcher };
}

describe("exact subscription delivery state transport", () => {
  it("GETs only the original subscription and reads the full int64 range", async () => {
    const value = { ...original, revision: "9223372036854775807" };
    const { callbacks, fetcher } = clientFor(value);
    await expect(callbacks.getSubscriptionDeliveryState(id)).resolves.toEqual(
      value,
    );
    expect(fetcher).toHaveBeenCalledOnce();
    const [input, init] = fetcher.mock.calls[0];
    expect(String(input)).toBe(path);
    expect(init?.method).toBe("GET");
    expect(init?.body).toBeUndefined();
  });

  it("sends the original precision-preserving revision for one opposite-state PATCH", async () => {
    const { callbacks, fetcher } = clientFor(updated);
    await expect(
      callbacks.updateSubscriptionDeliveryState(original, true),
    ).resolves.toEqual(updated);
    expect(fetcher).toHaveBeenCalledOnce();
    const [input, init] = fetcher.mock.calls[0];
    expect(String(input)).toBe(path);
    expect(init?.method).toBe("PATCH");
    expect(JSON.parse(String(init?.body))).toEqual({
      paused: true,
      expected_revision: original.revision,
    });
    expect(new Headers(init?.headers).has("Idempotency-Key")).toBe(false);
  });

  it.each([
    { subscription_id: id.replace("0a1", "0a2") },
    { subscription_id: id.toUpperCase() },
    { paused: "false" },
    { revision: 1 },
    { revision: "0" },
    { revision: "01" },
    { revision: "1\n" },
    { revision: "9223372036854775808" },
    { secret: "private-should-never-render" },
  ])("rejects an invalid state %j", async (patch) => {
    const { callbacks } = clientFor({ ...original, ...patch });
    await expect(
      callbacks.getSubscriptionDeliveryState(id),
    ).rejects.toMatchObject({ code: "response.invalid" });
  });

  it.each([
    { subscription_id: id.replace("0a1", "0a2") },
    { paused: false },
    { revision: original.revision },
    { revision: "9007199254740995" },
  ])("rejects a mismatched PATCH receipt %j", async (patch) => {
    const { callbacks, fetcher } = clientFor({ ...updated, ...patch });
    await expect(
      callbacks.updateSubscriptionDeliveryState(original, true),
    ).rejects.toMatchObject({ code: "response.invalid" });
    expect(fetcher).toHaveBeenCalledOnce();
  });

  it("does not send a noncanonical target, no-op, or unrepresentable revision transition", async () => {
    const { callbacks, fetcher } = clientFor(updated);
    await expect(
      callbacks.getSubscriptionDeliveryState(id.toUpperCase()),
    ).rejects.toMatchObject({ code: "request.invalid" });
    await expect(
      callbacks.updateSubscriptionDeliveryState(original, original.paused),
    ).rejects.toMatchObject({ code: "request.invalid" });
    await expect(
      callbacks.updateSubscriptionDeliveryState(
        { ...original, revision: "9223372036854775807" },
        true,
      ),
    ).rejects.toMatchObject({ code: "request.invalid" });
    expect(fetcher).not.toHaveBeenCalled();
  });
});
