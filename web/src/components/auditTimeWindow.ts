import { rfc3339Nanoseconds } from "../rfc3339";

export interface AuditTimeWindow {
  from?: string;
  to?: string;
}

export function auditTimeWindowError(
  window: AuditTimeWindow,
): string | undefined {
  const from = window.from ? rfc3339Nanoseconds(window.from) : undefined;
  const to = window.to ? rfc3339Nanoseconds(window.to) : undefined;
  if (window.from && from === undefined)
    return "开始时间无效：请使用合法日期及带 Z 或 ±HH:MM 时区的 RFC3339Nano，最多9位小数秒";
  if (window.to && to === undefined)
    return "结束时间无效：请使用合法日期及带 Z 或 ±HH:MM 时区的 RFC3339Nano，最多9位小数秒";
  if (from !== undefined && to !== undefined && from >= to)
    return "开始时间必须严格早于结束时间（开始包含，结束不包含）";
  return undefined;
}
