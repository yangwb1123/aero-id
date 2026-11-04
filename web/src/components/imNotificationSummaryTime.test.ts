import { describe, expect, it } from "vitest";
import { notificationTime } from "./imNotificationSummaryTime";

const tuple = [2026, 303, 12, 34, 56, 123456789, 5, 30, 0];
describe("pinned IM summary builder time tuples (not Notification RFC3339)", () => {
  it("preserves all nanoseconds and the source offset from the actual probe", () => {
    expect(notificationTime(tuple)).toEqual({
      state: "valid",
      text: "2026-10-30T12:34:56.123456789+05:30",
    });
    expect(tuple).toEqual([2026, 303, 12, 34, 56, 123456789, 5, 30, 0]);
  });
  it.each([
    [
      [2024, 60, 0, 0, 0, 1, 0, -30, -4],
      "2024-02-29T00:00:00.000000001-00:30:04",
    ],
    [
      [2000, 366, 23, 59, 59, 999999999, -23, -59, -59],
      "2000-12-31T23:59:59.999999999-23:59:59",
    ],
    [[99, 1, 0, 0, 0, 0, 0, 0, 0], "0099-01-01T00:00:00.000000000+00:00"],
    [[0, 60, 0, 0, 0, 0, 0, 0, 0], "0000-02-29T00:00:00.000000000+00:00"],
    [[-1, 365, 0, 0, 0, 0, 0, 0, 0], "-0001-12-31T00:00:00.000000000+00:00"],
  ])(
    "renders Gregorian ordinal without Date alias/normalization: %j",
    (value, text) => {
      expect(notificationTime(value)).toEqual({ state: "valid", text });
    },
  );
  it.each([
    [],
    tuple.slice(0, 8),
    [...tuple, 0],
    null,
    {},
    true,
    123,
    [2023, 366, 0, 0, 0, 0, 0, 0, 0],
    [1900, 366, 0, 0, 0, 0, 0, 0, 0],
    [2024, 0, 0, 0, 0, 0, 0, 0, 0],
    [2024, 367, 0, 0, 0, 0, 0, 0, 0],
    [10000, 1, 0, 0, 0, 0, 0, 0, 0],
    [-10000, 1, 0, 0, 0, 0, 0, 0, 0],
    [2026, 303, 24, 0, 0, 0, 0, 0, 0],
    [2026, 303, -1, 0, 0, 0, 0, 0, 0],
    [2026, 303, 0, 60, 0, 0, 0, 0, 0],
    [2026, 303, 0, 0, 60, 0, 0, 0, 0],
    [2026, 303, 0, 0, -1, 0, 0, 0, 0],
    [2026, 303, 0, 0, 0, -1, 0, 0, 0],
    [2026, 303, 0, 0, 0, 1000000000, 0, 0, 0],
    [2026, 303, 0, 0, 0, 0, 24, 0, 0],
    [2026, 303, 0, 0, 0, 0, 0, -60, 0],
    [2026, 303, 0, 0, 0, 0, 0, 0, 60],
    [2026, 303, 0, 0, 0, 0, 5, -30, 0],
    [2026, 303, 0, 0, 0, 0, 0, -30, 1],
    [2026, "303", 0, 0, 0, 0, 0, 0, 0],
    [2026, 303, 0, 0, 0, 0.5, 0, 0, 0],
    [2026, 303, 0, 0, 0, Infinity, 0, 0, 0],
    [NaN, 303, 0, 0, 0, 0, 0, 0, 0],
  ])(
    "rejects malformed/range/sign-invalid tuples without normalization %j",
    (value) => {
      expect(notificationTime(value)).toEqual({
        state: "invalid",
        text: "时间字段无效（未展示）",
      });
    },
  );
  it("distinguishes missing and unsupported shapes and never echoes arbitrary text", () => {
    expect(notificationTime(undefined)).toEqual({
      state: "missing",
      text: "来源未提供时间",
    });
    for (const value of ["2026-10-30T12:34:56.123456789+05:30", "SECRET"])
      expect(notificationTime(value)).toEqual({
        state: "unsupported",
        text: "不支持的时间格式（未展示）",
      });
  });
});
