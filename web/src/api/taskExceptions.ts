import { rfc3339Nanoseconds } from "../rfc3339";
import type { JsonRecord, PageData } from "../types";
import { isCanonicalTaskID as taskExceptionID } from "./taskStatus";
import {
  AeroIdError,
  requireDataEnvelope,
  type AeroIdTransport,
} from "./transport";

export type TaskExceptionKind = "operation" | "sync_job";
export type TaskExceptionClass = "unknown" | "authorization_blocked";

export interface TaskExceptionWindow {
  from: string;
  to: string;
}

type TaskExceptionIdentity = {
  id: string;
} & (
  | { kind: TaskExceptionKind; status: "unknown" }
  | {
      kind: "operation";
      status: "requested" | "waiting";
      error_code:
        | "operation.authorization_denied"
        | "operation.authorization_unavailable";
    }
);

export type TaskException = JsonRecord &
  TaskExceptionIdentity & {
    created_at: string;
    updated_at: string;
  };

const pageSize = 50;
const dayNanoseconds = 86_400_000_000_000n;
const authorizationCursorPrefix = "authorization_blocked:";

export { taskExceptionID };

export function taskExceptionBounds(window: TaskExceptionWindow) {
  if (!window.from || !window.to) return "请填写开始时间和结束时间。";
  const from = rfc3339Nanoseconds(window.from);
  const to = rfc3339Nanoseconds(window.to);
  if (from === undefined || to === undefined)
    return "请输入包含秒和时区的 RFC3339 时间，可保留最多 9 位小数秒。";
  if (from >= to) return "开始时间必须严格早于结束时间。";
  if (to - from > dayNanoseconds) return "查询时段最多为 24 小时。";
  return { from, to };
}

function invalidPage(): never {
  throw new AeroIdError(0, "response.invalid", "待对账任务响应无效。");
}

function readDate(value: unknown) {
  if (typeof value !== "string" || !value.endsWith("Z")) invalidPage();
  const nanoseconds = rfc3339Nanoseconds(value);
  if (nanoseconds === undefined) invalidPage();
  return { value, nanoseconds };
}

export function taskExceptionMatches(
  item: JsonRecord,
  kind: TaskExceptionKind,
  exceptionClass: TaskExceptionClass,
): item is JsonRecord & TaskExceptionIdentity {
  if (item.kind !== kind || !taskExceptionID(item.id)) return false;
  if (exceptionClass === "unknown")
    return item.status === "unknown" && !Object.hasOwn(item, "error_code");
  return (
    kind === "operation" &&
    (item.status === "requested" || item.status === "waiting") &&
    (item.error_code === "operation.authorization_denied" ||
      item.error_code === "operation.authorization_unavailable")
  );
}

function readTaskException(
  value: unknown,
  kind: TaskExceptionKind,
  exceptionClass: TaskExceptionClass,
  bounds: { from: bigint; to: bigint },
): TaskException {
  if (!value || typeof value !== "object" || Array.isArray(value))
    invalidPage();
  const row = value as JsonRecord;
  if (
    Object.keys(row).length !== (exceptionClass === "unknown" ? 5 : 6) ||
    !taskExceptionMatches(row, kind, exceptionClass)
  )
    invalidPage();
  const created = readDate(row.created_at);
  if (created.nanoseconds < bounds.from || created.nanoseconds >= bounds.to)
    invalidPage();
  return {
    ...row,
    created_at: created.value,
    updated_at: readDate(row.updated_at).value,
  };
}

function cursorID(
  cursor: unknown,
  exceptionClass: TaskExceptionClass,
): string | undefined {
  if (typeof cursor !== "string") return undefined;
  if (exceptionClass === "authorization_blocked") {
    if (!cursor.startsWith(authorizationCursorPrefix)) return undefined;
    cursor = cursor.slice(authorizationCursorPrefix.length);
  }
  return taskExceptionID(cursor) ? cursor : undefined;
}

function readTaskExceptionPage(
  response: unknown,
  kind: TaskExceptionKind,
  exceptionClass: TaskExceptionClass,
  bounds: { from: bigint; to: bigint },
  previousID?: string,
): PageData<TaskException> {
  const data = requireDataEnvelope(response);
  const { items, next_cursor } = data;
  if (
    Object.keys(response as JsonRecord).length !== 1 ||
    Object.keys(data).length !== 2 ||
    !Array.isArray(items) ||
    items.length > pageSize ||
    typeof next_cursor !== "string"
  )
    invalidPage();
  const rows = items.map((value: unknown) =>
    readTaskException(value, kind, exceptionClass, bounds),
  );
  let previous = previousID;
  for (const item of rows) {
    if (previous && item.id >= previous) invalidPage();
    previous = item.id;
  }
  if (
    next_cursor !== "" &&
    (rows.length !== pageSize ||
      cursorID(next_cursor, exceptionClass) !== previous)
  )
    invalidPage();
  return { items: rows, nextCursor: next_cursor || undefined };
}

export async function readTaskExceptions(
  transport: AeroIdTransport,
  kind: TaskExceptionKind,
  window: TaskExceptionWindow,
  cursor?: string,
  signal?: AbortSignal,
  exceptionClass: TaskExceptionClass = "unknown",
): Promise<PageData<TaskException>> {
  const bounds = taskExceptionBounds(window);
  const previousID = cursorID(cursor, exceptionClass);
  if (
    typeof bounds === "string" ||
    (kind !== "operation" && kind !== "sync_job") ||
    (exceptionClass !== "unknown" &&
      (exceptionClass !== "authorization_blocked" || kind !== "operation")) ||
    (cursor !== undefined && !previousID)
  )
    throw new AeroIdError(
      0,
      "task_exceptions.query_invalid",
      "待对账任务查询范围无效。",
    );
  const response = await transport.request("GET", "/task-exceptions", {
    query: {
      kind,
      class: exceptionClass === "unknown" ? undefined : exceptionClass,
      from: window.from,
      to: window.to,
      limit: pageSize,
      cursor,
    },
    signal,
  });
  return readTaskExceptionPage(
    response,
    kind,
    exceptionClass,
    bounds,
    previousID,
  );
}
