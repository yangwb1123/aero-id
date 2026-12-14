import { describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "./aeroId";
import type {
  TaskException,
  TaskExceptionClass,
  TaskExceptionKind,
} from "./taskExceptions";

const window = {
  from: "2026-10-21T08:00:00.999999999+08:00",
  to: "2026-10-22T00:00:00.999999999Z",
};

function row(
  number: number,
  kind: TaskExceptionKind = "operation",
): TaskException {
  return {
    id: `01900000-0000-7000-8000-${number.toString().padStart(12, "0")}`,
    kind,
    status: "unknown",
    created_at: "2026-10-21T00:00:00.999999999Z",
    updated_at: "2026-10-25T00:00:01.123456789Z",
  };
}

function fixture(...replies: Response[]) {
  const fetcher = vi.fn<typeof fetch>();
  replies.forEach((response) => fetcher.mockResolvedValueOnce(response));
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "token",
    fetcher,
  );
  return { client, fetcher };
}

function blockedRow(number: number): TaskException {
  return {
    ...row(number),
    kind: "operation",
    status: number % 2 === 0 ? "requested" : "waiting",
    error_code:
      number % 2 === 0
        ? "operation.authorization_denied"
        : "operation.authorization_unavailable",
  };
}

describe("task exceptions transport", () => {
  it("sends a bounded GET and preserves exact zoned timestamps and its original cursor", async () => {
    const first = Array.from({ length: 50 }, (_, index) => row(100 - index));
    const next = first[49].id;
    const { client, fetcher } = fixture(
      Response.json({ data: { items: first, next_cursor: next } }),
      Response.json({ data: { items: [row(50)], next_cursor: "" } }),
    );
    const result = await client.listTaskExceptions("operation", window);
    expect(result).toEqual({ items: first, nextCursor: next });
    expect(
      await client.listTaskExceptions("operation", window, result.nextCursor),
    ).toEqual({
      items: [row(50)],
      nextCursor: undefined,
    });
    fetcher.mock.calls.forEach(([input, init], index) => {
      const url = new URL(String(input));
      expect(url.pathname).toBe("/v1/task-exceptions");
      expect(Object.fromEntries(url.searchParams)).toEqual({
        kind: "operation",
        ...window,
        limit: "50",
        ...(index === 1 ? { cursor: next } : {}),
      });
      expect(init?.method).toBe("GET");
      expect(init?.body).toBeUndefined();
    });
  });

  it.each([
    { from: "" },
    { from: "2026-10-21T24:00:00Z" },
    { to: "2026-10-22T00:00:01.000000000Z" },
    { to: "2026-10-21T00:00:00.999999999Z" },
  ])(
    "rejects an invalid or overlong window (%#) without sending a request",
    async (patch) => {
      const { client, fetcher } = fixture();
      await expect(
        client.listTaskExceptions("operation", { ...window, ...patch }),
      ).rejects.toMatchObject({ code: "task_exceptions.query_invalid" });
      expect(fetcher).not.toHaveBeenCalled();
    },
  );

  it.each([
    { items: [row(80, "sync_job")], next_cursor: "" },
    { items: [{ ...row(80), status: "completed" }], next_cursor: "" },
    { items: [{ ...row(80), diagnostics: "never render" }], next_cursor: "" },
    {
      items: [{ ...row(80), updated_at: "2026-10-25T00:00:00+00:00" }],
      next_cursor: "",
    },
    { items: [{ ...row(80), created_at: window.to }], next_cursor: "" },
    {
      items: [{ ...row(80), created_at: "2026-10-21T00:00:00.999999998Z" }],
      next_cursor: "",
    },
    {
      items: [{ ...row(80), id: "00000000-0000-0000-0000-000000000000" }],
      next_cursor: "",
    },
    { items: [row(80), row(81)], next_cursor: "" },
    { items: [row(80), row(80)], next_cursor: "" },
    { items: [row(80)], next_cursor: row(80).id },
    { items: [row(80)], next_cursor: null },
    { items: [row(80)] },
  ])(
    "rejects malformed evidence or a mismatched selection (%#)",
    async (data) => {
      const { client } = fixture(Response.json({ data }));
      await expect(
        client.listTaskExceptions("operation", window),
      ).rejects.toMatchObject({ code: "response.invalid" });
    },
  );

  it("rejects a continuation returning an ID equal to its cursor", async () => {
    const { client } = fixture(
      Response.json({ data: { items: [row(60)], next_cursor: "" } }),
    );
    await expect(
      client.listTaskExceptions("operation", window, row(60).id),
    ).rejects.toMatchObject({ code: "response.invalid" });
  });

  it("leaves dense-window failure explicit without using any accompanying data", async () => {
    const { client, fetcher } = fixture(
      Response.json(
        {
          data: { items: [row(99, "sync_job")], next_cursor: "" },
          error: { code: "task_exceptions.window_too_dense", message: "dense" },
        },
        { status: 400 },
      ),
    );
    await expect(
      client.listTaskExceptions("sync_job", window),
    ).rejects.toMatchObject({
      status: 400,
      code: "task_exceptions.window_too_dense",
    });
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("reads authorization-blocked Operation rows and keeps the original class-prefixed cursor", async () => {
    const first = Array.from({ length: 50 }, (_, index) =>
      blockedRow(100 - index),
    );
    const cursor = `authorization_blocked:${first[49].id}`;
    const { client, fetcher } = fixture(
      Response.json({ data: { items: first, next_cursor: cursor } }),
      Response.json({ data: { items: [blockedRow(50)], next_cursor: "" } }),
    );
    const result = await client.listTaskExceptions(
      "operation",
      window,
      undefined,
      undefined,
      "authorization_blocked",
    );
    expect(result).toEqual({ items: first, nextCursor: cursor });
    await expect(
      client.listTaskExceptions(
        "operation",
        window,
        result.nextCursor,
        undefined,
        "authorization_blocked",
      ),
    ).resolves.toEqual({
      items: [blockedRow(50)],
      nextCursor: undefined,
    });
    expect(fetcher).toHaveBeenCalledTimes(2);
    fetcher.mock.calls.forEach(([input, init], index) => {
      const url = new URL(String(input));
      expect(url.pathname).toBe("/v1/task-exceptions");
      expect(Object.fromEntries(url.searchParams)).toEqual({
        kind: "operation",
        class: "authorization_blocked",
        ...window,
        limit: "50",
        ...(index === 1 ? { cursor } : {}),
      });
      expect(init?.method).toBe("GET");
      expect(init?.body).toBeUndefined();
    });
  });

  it.each<{
    kind?: TaskExceptionKind;
    classification?: TaskExceptionClass;
    cursor?: string;
  }>([
    { kind: "sync_job" },
    { cursor: row(60).id },
    { cursor: "authorization_blocked:" },
    { cursor: "authorization_blocked:00000000-0000-0000-0000-000000000000" },
    { cursor: `unknown:${row(60).id}` },
    {
      classification: "unknown",
      cursor: `authorization_blocked:${row(60).id}`,
    },
  ])(
    "rejects an invalid class or cursor scope (%#) before transport",
    async ({
      kind = "operation",
      classification = "authorization_blocked",
      cursor,
    }) => {
      const { client, fetcher } = fixture();
      await expect(
        client.listTaskExceptions(
          kind,
          window,
          cursor,
          undefined,
          classification,
        ),
      ).rejects.toMatchObject({ code: "task_exceptions.query_invalid" });
      expect(fetcher).not.toHaveBeenCalled();
    },
  );

  it.each([
    row(60),
    { ...blockedRow(60), kind: "sync_job" },
    { ...blockedRow(60), status: "running" },
    { ...blockedRow(60), error_code: undefined },
    { ...blockedRow(60), error_code: "auth.forbidden" },
    { ...blockedRow(60), error_code: "operation.authorization_denied\n" },
    { ...blockedRow(60), detail: "never render" },
  ])(
    "rejects mismatched or unapproved blocked row metadata (%#)",
    async (item) => {
      const { client } = fixture(
        Response.json({ data: { items: [item], next_cursor: "" } }),
      );
      await expect(
        client.listTaskExceptions(
          "operation",
          window,
          undefined,
          undefined,
          "authorization_blocked",
        ),
      ).rejects.toMatchObject({ code: "response.invalid" });
    },
  );

  it("rejects the other class, a substituted final ID and a non-descending continuation", async () => {
    const first = Array.from({ length: 50 }, (_, index) =>
      blockedRow(100 - index),
    );
    const last = first[49].id;
    const { client } = fixture(
      Response.json({ data: { items: [blockedRow(60)], next_cursor: "" } }),
      Response.json({ data: { items: first, next_cursor: last } }),
      Response.json({
        data: {
          items: first,
          next_cursor: `authorization_blocked:${row(50).id}`,
        },
      }),
      Response.json({ data: { items: [blockedRow(60)], next_cursor: "" } }),
    );
    await expect(
      client.listTaskExceptions("operation", window),
    ).rejects.toMatchObject({ code: "response.invalid" });
    for (const cursor of [
      undefined,
      undefined,
      `authorization_blocked:${row(60).id}`,
    ]) {
      await expect(
        client.listTaskExceptions(
          "operation",
          window,
          cursor,
          undefined,
          "authorization_blocked",
        ),
      ).rejects.toMatchObject({ code: "response.invalid" });
    }
  });
});
