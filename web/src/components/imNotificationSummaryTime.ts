export interface NotificationTime {
  state: "valid" | "missing" | "unsupported" | "invalid";
  text: string;
}
const invalidTime: NotificationTime = {
  state: "invalid",
  text: "时间字段无效（未展示）",
};
function leapYear(year: number): boolean {
  return year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
}
function inRange(value: number, min: number, max: number): boolean {
  return value >= min && value <= max;
}
function validTuple(values: number[]): boolean {
  const [year, ordinal, hour, minute, second, nano, oh, om, os] = values;
  const ranges = [
    inRange(year, -9999, 9999),
    inRange(ordinal, 1, leapYear(year) ? 366 : 365),
    inRange(hour, 0, 23),
    inRange(minute, 0, 59),
    inRange(second, 0, 59),
    inRange(nano, 0, 999999999),
    inRange(oh, -23, 23),
    inRange(om, -59, 59),
    inRange(os, -59, 59),
  ];
  const signs = new Set([oh, om, os].filter((n) => n !== 0).map(Math.sign));
  return ranges.every(Boolean) && signs.size <= 1;
}
function pad(value: number, length = 2): string {
  return String(Math.abs(value)).padStart(length, "0");
}
function calendarDate(year: number, ordinal: number): string {
  const months = [
    31,
    leapYear(year) ? 29 : 28,
    31,
    30,
    31,
    30,
    31,
    31,
    30,
    31,
    30,
    31,
  ];
  let month = 0;
  let day = ordinal;
  while (day > months[month]) {
    day -= months[month];
    month += 1;
  }
  return `${year < 0 ? "-" : ""}${pad(year, 4)}-${pad(month + 1)}-${pad(day)}`;
}
function renderTuple(values: number[]): string {
  const [year, ordinal, hour, minute, second, nano, oh, om, os] = values;
  const sign = [oh, om, os].some((n) => n < 0) ? "-" : "+";
  const offset = `${sign}${pad(oh)}:${pad(om)}${os === 0 ? "" : `:${pad(os)}`}`;
  return `${calendarDate(year, ordinal)}T${pad(hour)}:${pad(minute)}:${pad(second)}.${pad(nano, 9)}${offset}`;
}
// Pinned aero-im f6857f2 summary builder json!(OffsetDateTime), time serde without
// serde-human-readable. This deliberately does NOT parse Notification's field-level
// RFC3339 serialization, coerce arrays, use JS Date, or reduce nanoseconds to ms.
export function notificationTime(value: unknown): NotificationTime {
  if (value === undefined) return { state: "missing", text: "来源未提供时间" };
  if (typeof value === "string")
    return { state: "unsupported", text: "不支持的时间格式（未展示）" };
  if (
    !Array.isArray(value) ||
    value.length !== 9 ||
    !value.every((n) => typeof n === "number" && Number.isSafeInteger(n))
  )
    return invalidTime;
  if (!validTuple(value)) return invalidTime;
  return { state: "valid", text: renderTuple(value) };
}
