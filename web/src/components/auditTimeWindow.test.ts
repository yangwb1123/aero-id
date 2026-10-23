import { describe, expect, it } from "vitest";
import { auditTimeWindowError, type AuditTimeWindow } from "./auditTimeWindow";

describe("audit RFC3339Nano time windows", () => {
  it.each<AuditTimeWindow>([
    {},
    { from: "", to: "" },
    { from: "2026-10-21T00:00:00Z" },
    { to: "2026-10-21T08:00:00.1+08:00" },
    { from: "2000-02-29T23:59:59.123456789-03:30" },
    { from: "2024-02-29T00:00:00+00:00" },
    { to: "0000-02-29T00:00:00-00:00" },
    { from: "0099-12-31T23:59:59.999999999Z", to: "0100-01-01T00:00:00Z" },
    {
      from: "2026-10-21T08:00:00.123456788+08:00",
      to: "2026-10-21T00:00:00.123456789Z",
    },
    {
      from: "1969-12-31T23:59:59.999999998Z",
      to: "1969-12-31T23:59:59.999999999Z",
    },
    {
      from: "2026-10-21T00:00:00.000000001Z",
      to: "2026-10-21T00:00:00.000000002Z",
    },
    { from: "2026-10-20T23:59:59.999999999-00:01", to: "2026-10-21T00:01:00Z" },
  ])("accepts optional, valid and strictly ordered bounds: %j", (window) => {
    expect(auditTimeWindowError(window)).toBeUndefined();
  });

  it.each([
    "not-a-date",
    "2026-10-21",
    "2026-10-21T00:00",
    "2026-10-21T00:00:00",
    "2026-02-29T00:00:00Z",
    "1900-02-29T00:00:00Z",
    "2026-04-31T00:00:00Z",
    "2026-00-01T00:00:00Z",
    "2026-13-01T00:00:00Z",
    "2026-01-00T00:00:00Z",
    "2026-10-21T24:00:00Z",
    "2026-10-21T00:60:00Z",
    "2026-10-21T00:00:60Z",
    "2026-10-21T00:00:00+24:00",
    "2026-10-21T00:00:00+00:60",
    "2026-10-21T00:00:00+0800",
    "2026-10-21T00:00:00+8:00",
    "2026-10-21T00:00:00.1234567890Z",
    "2026-10-21T00:00:00.Z",
    "2026-10-21T00:00:00,1Z",
    "2026-10-21t00:00:00z",
    "2026-10-21T00:00:00Zsuffix",
    "2026-10-21T00:00:00Z\n",
  ])("rejects invalid dates, zones or precision on either end: %s", (value) => {
    expect(auditTimeWindowError({ from: value })).toContain("开始时间无效");
    expect(auditTimeWindowError({ to: value })).toContain("结束时间无效");
  });

  it.each<AuditTimeWindow>([
    { from: "2026-10-21T00:00:00Z", to: "2026-10-21T00:00:00.000000000Z" },
    {
      from: "2026-10-21T08:00:00.123456789+08:00",
      to: "2026-10-21T00:00:00.123456789Z",
    },
    {
      from: "2026-10-21T00:00:00.123456789Z",
      to: "2026-10-21T00:00:00.123456788Z",
    },
    { from: "2026-10-21T00:00:00+00:00", to: "2026-10-21T00:00:00+00:01" },
    { from: "2026-10-21T00:00:00-00:01", to: "2026-10-21T00:00:00Z" },
    { from: "0100-01-01T00:00:00Z", to: "0099-12-31T23:59:59.999999999Z" },
  ])(
    "rejects equal or reversed instants without millisecond truncation: %j",
    (window) => {
      expect(auditTimeWindowError(window)).toContain("必须严格早于");
    },
  );
});
