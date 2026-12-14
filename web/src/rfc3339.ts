function validCalendarDate(year: number, month: number, day: number): boolean {
  const leap = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
  const days = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
  return month >= 1 && month <= 12 && day >= 1 && day <= days[month - 1];
}

// Keep fractional seconds outside Date: its millisecond precision cannot order
// two RFC3339Nano bounds that differ by only one nanosecond.
export function rfc3339Nanoseconds(value: string): bigint | undefined {
  const match =
    /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|([+-])(\d{2}):(\d{2}))$/.exec(
      value,
    );
  if (!match || match[0] !== value) return undefined;
  const [year, month, day, hour, minute, second, offsetHour, offsetMinute] = [
    match[1],
    match[2],
    match[3],
    match[4],
    match[5],
    match[6],
    match[10] ?? "0",
    match[11] ?? "0",
  ].map(Number);
  if (
    !validCalendarDate(year, month, day) ||
    hour > 23 ||
    minute > 59 ||
    second > 59 ||
    offsetHour > 23 ||
    offsetMinute > 59
  )
    return undefined;
  const date = new Date(0);
  // setUTCFullYear, unlike Date.UTC, does not reinterpret years 0000–0099.
  date.setUTCFullYear(year, month - 1, day);
  date.setUTCHours(hour, minute, second, 0);
  const offset = (offsetHour * 60 + offsetMinute) * (match[9] === "-" ? -1 : 1);
  return (
    BigInt(date.getTime()) * 1_000_000n +
    BigInt((match[7] ?? "").padEnd(9, "0")) -
    BigInt(offset) * 60_000_000_000n
  );
}
