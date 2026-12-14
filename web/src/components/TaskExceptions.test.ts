import { afterEach, describe, expect, it, vi } from "vitest";
import { AeroIdClient } from "../api/aeroId";
import type {
  TaskException,
  TaskExceptionClass,
  TaskExceptionKind,
} from "../api/taskExceptions";
import TaskExceptions from "./TaskExceptions.vue";
import {
  commandButton,
  flushCommandUI,
  mountCommandTest,
  testAccountID,
  testOtherAccountID,
  testScope,
  unmountCommandTests,
} from "./commandTestFixtures";

vi.mock("@iris-ui-kit/vue", async () =>
  (await import("./commandTestFixtures")).irisCommandTestStubs(),
);
afterEach(unmountCommandTests);

const initialFrom = "2026-10-21T08:00:00.000000001+08:00";
const initialTo = "2026-10-22T00:00:00.000000001Z";

function row(
  number: number,
  kind: TaskExceptionKind = "sync_job",
): TaskException {
  return {
    id: `01900000-0000-7000-8000-${number.toString().padStart(12, "0")}`,
    kind,
    status: "unknown",
    created_at: "2026-10-21T00:00:00.000000001Z",
    updated_at: "2026-10-25T00:00:01Z",
  };
}

function page(items: TaskException[], nextCursor = ""): Response {
  return Response.json({ data: { items, next_cursor: nextCursor } });
}

function blockedRow(number: number): TaskException {
  return {
    ...row(number, "operation"),
    kind: "operation",
    status: "waiting",
    error_code: "operation.authorization_unavailable",
  };
}

function fixture(kind: TaskExceptionKind = "sync_job") {
  const fetcher = vi.fn<typeof fetch>();
  const client = new AeroIdClient(
    "https://id.example/v1",
    () => "token",
    fetcher,
  );
  const onOpen = vi.fn();
  const mounted = mountCommandTest(TaskExceptions, { client, kind, onOpen });
  return { ...mounted, fetcher, onOpen };
}

function expand(root: HTMLElement, open = true): void {
  const details = root.querySelector<HTMLDetailsElement>(
    "[data-task-exceptions]",
  )!;
  details.open = open;
  details.dispatchEvent(new Event("toggle"));
}

function edit(root: HTMLElement, field: "from" | "to", value: string): void {
  const input = root.querySelector<HTMLInputElement>(
    `[data-task-exceptions-${field}]`,
  )!;
  input.value = value;
  input.dispatchEvent(new Event("input"));
}

function submit(root: HTMLElement): void {
  root.querySelector("form")!.dispatchEvent(
    new Event("submit", {
      bubbles: true,
      cancelable: true,
    }),
  );
}

function chooseClass(root: HTMLElement, value: TaskExceptionClass): void {
  const select = root.querySelector<HTMLSelectElement>(
    "[data-task-exceptions-class]",
  )!;
  select.value = value;
  select.dispatchEvent(new Event("change"));
}

async function editWindow(root: HTMLElement) {
  expand(root);
  await flushCommandUI();
  edit(root, "from", initialFrom);
  edit(root, "to", initialTo);
}

describe("task exceptions worklist", () => {
  it("reads only after a valid explicit submission and keeps the original range for continuation and retry", async () => {
    const { root, fetcher, onOpen } = fixture();
    const firstRows = Array.from({ length: 50 }, (_, index) =>
      row(100 - index),
    );
    const cursor = firstRows[49].id;
    const later = row(50);
    fetcher.mockResolvedValueOnce(page(firstRows, cursor));
    fetcher.mockResolvedValueOnce(
      Response.json(
        {
          error: {
            code: "task_exceptions.read_failed",
            message: "SYNTHETIC_RAW_SOURCE",
          },
        },
        { status: 503 },
      ),
    );
    fetcher.mockResolvedValueOnce(page([later]));
    await flushCommandUI();
    expect(fetcher).not.toHaveBeenCalled();
    expect(root.querySelector("form")).toBeNull();
    await editWindow(root);
    await flushCommandUI();
    expect(fetcher).not.toHaveBeenCalled();
    expect(root.querySelector("[data-task-exceptions-class]")).toBeNull();

    submit(root);
    await flushCommandUI();
    expect(fetcher).toHaveBeenCalledTimes(1);
    edit(root, "from", "2026-10-20T00:00:00Z");
    edit(root, "to", "2026-10-20T12:00:00Z");
    commandButton(root, "加载更多").click();
    await flushCommandUI();
    expect(root.textContent).not.toContain("SYNTHETIC_RAW_SOURCE");
    expect(
      root.querySelector("[data-task-exceptions-applied]")?.textContent,
    ).toContain(initialFrom);
    commandButton(root, "重试").click();
    await flushCommandUI();

    expect(fetcher).toHaveBeenCalledTimes(3);
    for (const [input, options] of fetcher.mock.calls.slice(1)) {
      expect(Object.fromEntries(new URL(String(input)).searchParams)).toEqual({
        kind: "sync_job",
        from: initialFrom,
        to: initialTo,
        limit: "50",
        cursor,
      });
      expect(options?.method).toBe("GET");
    }
    [...root.querySelectorAll("button")]
      .filter((button) => button.textContent?.includes("查看原任务"))
      .at(-1)
      ?.click();
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(later.id);
    expect(fetcher).toHaveBeenCalledTimes(3);
  });

  it("rejects missing and overlong draft ranges without fetching", async () => {
    const { root, fetcher } = fixture();
    expand(root);
    await flushCommandUI();
    submit(root);
    await flushCommandUI();
    expect(
      root.querySelector("[data-task-exceptions-invalid]")?.textContent,
    ).toContain("请填写开始时间和结束时间");
    edit(root, "from", initialFrom);
    edit(root, "to", "2026-10-22T00:00:00.000000002Z");
    submit(root);
    await flushCommandUI();
    expect(
      root.querySelector("[data-task-exceptions-invalid]")?.textContent,
    ).toContain("最多为 24 小时");
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("discards earlier rows when the applied range becomes too dense", async () => {
    const { root, fetcher } = fixture();
    const firstRows = Array.from({ length: 50 }, (_, index) =>
      row(100 - index),
    );
    fetcher.mockResolvedValueOnce(page(firstRows, firstRows[49].id));
    fetcher.mockResolvedValueOnce(
      Response.json(
        {
          error: { code: "task_exceptions.window_too_dense", message: "dense" },
        },
        { status: 400 },
      ),
    );
    await editWindow(root);
    submit(root);
    await flushCommandUI();
    expect(root.textContent).toContain(firstRows[0].id);
    commandButton(root, "加载更多").click();
    await flushCommandUI();
    expect(
      root.querySelector("[data-task-exceptions-dense]")?.textContent,
    ).toContain("请缩小时段");
    expect(root.textContent).not.toContain(firstRows[0].id);
    expect(root.textContent).not.toContain("没有可见");
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("aborts a late response on capability loss and does not resume automatically", async () => {
    const { root, fetcher, report } = fixture();
    let resolve!: (response: Response) => void;
    fetcher.mockReturnValueOnce(
      new Promise((done) => {
        resolve = done;
      }),
    );
    await editWindow(root);
    submit(root);
    await flushCommandUI();
    const originalReport = report.value;
    report.value = undefined;
    expect(fetcher.mock.calls[0][1]?.signal?.aborted).toBe(true);
    resolve(page([row(1)]));
    report.value = originalReport;
    await flushCommandUI();
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(root.textContent).not.toContain(row(1).id);
    expect(root.querySelector("[data-task-exceptions-applied]")).toBeNull();
  });

  it("uses only original operation IDs and never adopts wrong-family rows", async () => {
    const { root, fetcher, onOpen } = fixture("operation");
    fetcher.mockResolvedValueOnce(page([row(5)]));
    fetcher.mockResolvedValueOnce(page([row(6, "operation")]));
    await editWindow(root);
    submit(root);
    await flushCommandUI();
    expect(root.textContent).not.toContain(row(5).id);
    expect(root.textContent).not.toContain("查看原操作");
    commandButton(root, "重试").click();
    await flushCommandUI();
    commandButton(root, "查看原操作").click();
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(row(6).id);
    expect(
      fetcher.mock.calls.every(
        ([input]) =>
          new URL(String(input)).searchParams.get("kind") === "operation",
      ),
    ).toBe(true);
  });

  it("selects blocked Operations explicitly, pages the submitted window, and opens only the original ID", async () => {
    const { root, fetcher, onOpen } = fixture("operation");
    const firstRows = Array.from({ length: 50 }, (_, index) =>
      blockedRow(100 - index),
    );
    const cursor = `authorization_blocked:${firstRows[49].id}`;
    fetcher.mockResolvedValueOnce(page(firstRows, cursor));
    fetcher.mockResolvedValueOnce(page([blockedRow(50)]));
    await editWindow(root);
    expect(
      root.querySelector<HTMLSelectElement>("[data-task-exceptions-class]")
        ?.value,
    ).toBe("unknown");
    chooseClass(root, "authorization_blocked");
    await flushCommandUI();
    expect(fetcher).not.toHaveBeenCalled();
    submit(root);
    await flushCommandUI();
    expect(
      root.querySelector(
        "[data-task-exceptions-applied-class='authorization_blocked']",
      )?.textContent,
    ).toContain("授权阻断");
    expect(root.textContent).toContain("operation.authorization_unavailable");

    edit(root, "from", "2026-10-20T00:00:00Z");
    commandButton(root, "加载更多").click();
    await flushCommandUI();
    expect(fetcher).toHaveBeenCalledTimes(2);
    fetcher.mock.calls.forEach(([input, options], index) => {
      expect(Object.fromEntries(new URL(String(input)).searchParams)).toEqual({
        kind: "operation",
        class: "authorization_blocked",
        from: initialFrom,
        to: initialTo,
        limit: "50",
        ...(index === 1 ? { cursor } : {}),
      });
      expect(options?.method).toBe("GET");
    });
    [...root.querySelectorAll("button")]
      .filter((button) => button.textContent?.includes("查看原操作"))
      .at(-1)
      ?.click();
    expect(onOpen).toHaveBeenCalledExactlyOnceWith(blockedRow(50).id);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it("clears the prior class and cursor on a change while ignoring a late continuation", async () => {
    const { root, fetcher, onOpen } = fixture("operation");
    const unknownRows = Array.from({ length: 50 }, (_, index) =>
      row(100 - index, "operation"),
    );
    fetcher.mockResolvedValueOnce(page(unknownRows, unknownRows[49].id));
    let resolve!: (response: Response) => void;
    fetcher.mockReturnValueOnce(
      new Promise((done) => {
        resolve = done;
      }),
    );
    fetcher.mockResolvedValueOnce(page([blockedRow(32)]));
    await editWindow(root);
    submit(root);
    await flushCommandUI();
    const priorAction = commandButton(root, "查看原操作");
    commandButton(root, "加载更多").click();
    await flushCommandUI();
    expect(
      new URL(String(fetcher.mock.calls[1][0])).searchParams.get("class"),
    ).toBeNull();
    const signal = fetcher.mock.calls[1][1]?.signal;
    chooseClass(root, "authorization_blocked");
    await flushCommandUI();
    expect(signal?.aborted).toBe(true);
    expect(root.querySelector("[data-task-exceptions-applied]")).toBeNull();

    resolve(page([row(50, "operation")]));
    priorAction.click();
    await flushCommandUI();
    expect(onOpen).not.toHaveBeenCalled();
    expect(root.textContent).not.toContain(row(50).id);
    expect(fetcher).toHaveBeenCalledTimes(2);
    submit(root);
    await flushCommandUI();
    expect(
      Object.fromEntries(
        new URL(String(fetcher.mock.calls[2][0])).searchParams,
      ),
    ).toEqual({
      kind: "operation",
      class: "authorization_blocked",
      from: initialFrom,
      to: initialTo,
      limit: "50",
    });
    expect(root.textContent).toContain(blockedRow(32).id);
  });

  it("resets the draft class and aborts a blocked read when the verified account changes", async () => {
    const { root, fetcher, scope, report } = fixture("operation");
    let resolve!: (response: Response) => void;
    fetcher.mockReturnValueOnce(
      new Promise((done) => {
        resolve = done;
      }),
    );
    await editWindow(root);
    chooseClass(root, "authorization_blocked");
    submit(root);
    await flushCommandUI();
    scope.value = testScope.replace(testAccountID, testOtherAccountID);
    report.value = { ...report.value!, account_id: testOtherAccountID };
    expect(fetcher.mock.calls[0][1]?.signal?.aborted).toBe(true);
    resolve(page([blockedRow(21)]));
    await flushCommandUI();
    expect(
      root.querySelector<HTMLSelectElement>("[data-task-exceptions-class]")
        ?.value,
    ).toBe("unknown");
    expect(
      root.querySelector<HTMLInputElement>("[data-task-exceptions-from]")
        ?.value,
    ).toBe("");
    expect(root.querySelector("[data-task-exceptions-applied]")).toBeNull();
    expect(root.textContent).not.toContain(blockedRow(21).id);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });
});
