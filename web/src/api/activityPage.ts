import type { JsonRecord, PageData } from "../types";
import { AeroIdError, requireDataEnvelope } from "./transport";

// Optional means unreported, never false, fresh or complete. Null collections
// are the existing Go nil map/slice serialization, not missing metadata.
export interface ActivityPageData extends PageData<JsonRecord> {
  partial?: boolean;
  generated_at?: string;
  source_errors?: Record<string, string> | null;
  stale_datasets?: string[] | null;
}

function invalid(): never {
  throw new AeroIdError(
    0,
    "response.invalid",
    "活动响应或元数据无效；请显式重读原本地页，不会同步来源",
  );
}
function isRecord(value: unknown): value is JsonRecord {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}
function text(value: unknown, limit = 512): value is string {
  return (
    typeof value === "string" &&
    value.length <= limit &&
    ![...value].some(
      (char) => char.charCodeAt(0) < 0x20 || char.charCodeAt(0) === 0x7f,
    )
  );
}
function identifier(value: unknown): value is string {
  return text(value, 128) && /^[a-zA-Z0-9_.:-]+$/u.test(value);
}
function timestamp(value: unknown): value is string {
  if (
    !text(value, 64) ||
    // Date.parse normalizes 24:00 into tomorrow; RFC3339 hours stop at 23.
    !/^\d{4}-\d{2}-\d{2}T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d{1,9})?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$/u.test(
      value,
    ) ||
    !Number.isFinite(Date.parse(value))
  )
    return false;
  const day = value.slice(0, 10);
  const calendarDay = new Date(`${day}T00:00:00Z`);
  return calendarDay.toISOString().slice(0, 10) === day;
}
function cursorOf(data: JsonRecord): string | undefined {
  if (data.next_cursor === undefined) return undefined;
  // Opaque: preserve bytes, including whitespace/punctuation, without trim or
  // parsing. The existing 2 MiB transport cap also bounds this string.
  if (typeof data.next_cursor !== "string") invalid();
  return data.next_cursor;
}
function metadataOf(data: JsonRecord): Omit<ActivityPageData, "items"> {
  const result: Omit<ActivityPageData, "items"> = {};
  if (Object.hasOwn(data, "partial")) {
    if (typeof data.partial !== "boolean") invalid();
    result.partial = data.partial;
  }
  if (Object.hasOwn(data, "generated_at")) {
    if (!timestamp(data.generated_at)) invalid();
    result.generated_at = data.generated_at;
  }
  if (Object.hasOwn(data, "source_errors")) {
    const errors = data.source_errors;
    if (
      errors !== null &&
      (!isRecord(errors) ||
        Object.keys(errors).length > 16 ||
        !Object.entries(errors).every(
          ([source, code]) => identifier(source) && identifier(code),
        ))
    )
      invalid();
    result.source_errors = errors as Record<string, string> | null;
  }
  if (Object.hasOwn(data, "stale_datasets")) {
    const stale = data.stale_datasets;
    if (
      stale !== null &&
      (!Array.isArray(stale) || stale.length > 64 || !stale.every(identifier))
    )
      invalid();
    result.stale_datasets = stale as string[] | null;
  }
  return result;
}
function eventOf(value: unknown): JsonRecord {
  if (!isRecord(value) || !text(value.event_id) || !value.event_id) invalid();
  const result: JsonRecord = { event_id: value.event_id };
  // Only the original published activity columns; never arbitrary data, body,
  // source aliases or snapshot-generated time in place of occurred_at.
  for (const field of ["source", "event_type", "status", "operation_id"]) {
    if (Object.hasOwn(value, field))
      result[field] = text(value[field]) ? value[field] : "字段无效";
  }
  if (Object.hasOwn(value, "occurred_at"))
    result.occurred_at = timestamp(value.occurred_at)
      ? value.occurred_at
      : "事件时间无效";
  return result;
}
function legacyPage(data: JsonRecord): JsonRecord {
  if (
    !Array.isArray(data.snapshots) ||
    data.snapshots.length > 64 ||
    !data.snapshots.every(isRecord)
  )
    invalid();
  const snapshots = data.snapshots.filter(
    (snapshot) => snapshot.dataset === "aero-im.activity_summary",
  );
  const snapshot = snapshots[0];
  if (
    snapshots.length !== 1 ||
    !snapshot ||
    (snapshot.source !== undefined && snapshot.source !== "aero-im") ||
    !isRecord(snapshot.data)
  )
    invalid();
  const projected = snapshot.data;
  return {
    events: Object.hasOwn(projected, "events")
      ? projected.events
      : projected.items,
    next_cursor: projected.next_cursor,
  };
}

export function activityPage(value: unknown): ActivityPageData {
  const data = requireDataEnvelope(value);
  // A present bad root field must not be hidden by a legacy projection.
  const page = Object.hasOwn(data, "events") ? data : legacyPage(data);
  const events = page.events;
  if (events !== null && (!Array.isArray(events) || events.length > 50))
    invalid();
  return {
    items: events === null ? [] : (events as unknown[]).map(eventOf),
    nextCursor: cursorOf(page),
    ...metadataOf(data),
  };
}
