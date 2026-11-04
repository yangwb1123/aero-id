import { describe, expect, it } from "vitest";
import { activityPage } from "./activityPage";

const event = {
  event_id: "opaque-event",
  occurred_at: "2026-10-25T22:15:00.123456789+00:00",
  source: "aero-im",
  event_type: "message.sent",
  status: "recorded",
  operation_id: "opaque-operation",
};
const snapshot = {
  dataset: "aero-im.activity_summary",
  data: { events: [event], next_cursor: "legacy/+cursor" },
  generated_at: "2020-01-01T00:00:00Z",
};
const parse = (data: unknown) => activityPage({ data });

describe("bounded activity page adoption", () => {
  it("keeps exact root metadata, false and empty reports without adding complete or source freshness", () => {
    expect(
      parse({
        events: [event],
        next_cursor: "  opaque/+?cursor=%&  ",
        partial: false,
        generated_at: "2026-10-25T22:15:00Z",
        source_errors: {},
        stale_datasets: [],
        complete: true,
        version: 88,
        snapshots: [snapshot],
      }),
    ).toEqual({
      items: [event],
      nextCursor: "  opaque/+?cursor=%&  ",
      partial: false,
      generated_at: "2026-10-25T22:15:00Z",
      source_errors: {},
      stale_datasets: [],
    });
  });

  it("leaves unreported metadata absent and accepts explicit HTTP null collections", () => {
    expect(parse({ events: [] })).toEqual({ items: [], nextCursor: undefined });
    expect(
      parse({ events: null, source_errors: null, stale_datasets: null }),
    ).toEqual({
      items: [],
      nextCursor: undefined,
      source_errors: null,
      stale_datasets: null,
    });
  });

  it.each([
    { events: "bad" },
    { events: {} },
    { events: [null] },
    { events: [event, []] },
    { events: [{ event_type: "message.sent" }] },
    { events: [{ event_id: 7 }] },
    { events: [{ event_id: "" }] },
    { events: [{ event_id: "a".repeat(513) }] },
    { events: Array.from({ length: 51 }, () => event) },
    { events: [], next_cursor: null },
    { events: [], next_cursor: 7 },
    { events: [], next_cursor: { cursor: "bad" } },
    { events: [], partial: "false" },
    { events: [], partial: null },
    { events: [], generated_at: 0 },
    { events: [], generated_at: null },
    { events: [], generated_at: "2026-02-30T10:00:00Z" },
    { events: [], generated_at: "2026-10-25T10:00:00" },
    { events: [], generated_at: "not-a-date" },
    { events: [], generated_at: "2026-10-25T24:00:00Z" },
    { events: [], generated_at: "2026-10-25T24:00:00.000000000Z" },
    { events: [], generated_at: "2026-10-25T24:00:00+08:00" },
    { events: [], generated_at: "2026-12-31T24:00:00-08:00" },
    { events: [], generated_at: "2026-10-25T99:00:00Z" },
    { events: [], generated_at: "2026-10-25T00:60:00Z" },
    { events: [], generated_at: "2026-10-25T00:00:60Z" },
    { events: [], generated_at: "2026-10-25T00:00:00+24:00" },
    { events: [], generated_at: "2026-10-25T00:00:00-24:00" },
    { events: [], generated_at: "2026-10-25T00:00:00+00:60" },
    { events: [], source_errors: [] },
    { events: [], source_errors: { "aero-im": { message: "secret" } } },
    {
      events: [],
      source_errors: { "aero-im": "https://private.example/secret" },
    },
    { events: [], source_errors: { "aero-im": "a".repeat(129) } },
    {
      events: [],
      source_errors: Object.fromEntries(
        Array.from({ length: 17 }, (_, index) => [`source-${index}`, "error"]),
      ),
    },
    { events: [], stale_datasets: "aero-im.activity_summary" },
    { events: [], stale_datasets: [null] },
    { events: [], stale_datasets: [{ dataset: "aero-im.activity_summary" }] },
    { events: [], stale_datasets: ["aero-im.activity_summary\nsecret"] },
    { events: [], stale_datasets: ["a".repeat(129)] },
    { events: [], stale_datasets: Array(65).fill("aero-im.activity_summary") },
  ])("rejects a malformed page instead of adopting empty/fresh: %j", (data) => {
    expect(() => parse({ snapshots: [snapshot], ...data })).toThrow(
      expect.objectContaining({ code: "response.invalid" }),
    );
  });

  it.each([
    "2026-10-25T23:59:59.999999999Z",
    "2026-10-25T00:00:00.000000001Z",
    "2026-10-25T23:59:59.123456789+23:59",
    "2026-10-25T00:00:00.123456789-23:59",
  ])(
    "retains valid RFC3339 time boundaries and exact nanoseconds: %s",
    (time) => {
      expect(parse({ events: [], generated_at: time }).generated_at).toBe(time);
      expect(
        parse({ events: [{ ...event, occurred_at: time }] }).items[0]
          ?.occurred_at,
      ).toBe(time);
    },
  );

  it("does not render normalized 24:00 as a valid event time", () => {
    const invalidTime = "2026-10-25T24:00:00Z";
    expect(
      parse({ events: [{ ...event, occurred_at: invalidTime }] }).items[0]
        ?.occurred_at,
    ).toBe("事件时间无效");
  });

  it("accepts the 50-row boundary and ignores unknown body/bytes/JSON and aliases", () => {
    const rows = Array.from({ length: 50 }, (_, index) => ({
      ...event,
      event_id: `event-${index}`,
      body: "UNAPPROVED-BODY",
      bytes: [1, 2, 3],
      data: { token: "UNAPPROVED-JSON" },
      source_version: 99,
    }));
    const page = parse({ events: rows });
    expect(page.items).toHaveLength(50);
    expect(JSON.stringify(page)).not.toMatch(/UNAPPROVED|source_version/);
    expect(page.items[0]).toEqual({ ...event, event_id: "event-0" });
    expect(
      parse({
        events: [
          {
            event_id: "event-bad-fields",
            source: {},
            event_type: ["not-text"],
            status: 0,
            operation_id: "a".repeat(513),
            occurred_at: "bad-time",
            created_at: event.occurred_at,
            source_system: "invented-source",
            action: "invented-event-type",
          },
        ],
      }).items,
    ).toEqual([
      {
        event_id: "event-bad-fields",
        source: "字段无效",
        event_type: "字段无效",
        status: "字段无效",
        operation_id: "字段无效",
        occurred_at: "事件时间无效",
      },
    ]);
  });

  it("uses only the established legacy snapshot when root events is absent, never snapshot time as root metadata", () => {
    expect(parse({ snapshots: [snapshot] })).toEqual({
      items: [event],
      nextCursor: "legacy/+cursor",
    });
    expect(
      parse({
        snapshots: [
          {
            ...snapshot,
            data: { items: [event], next_cursor: "legacy-items" },
          },
        ],
        partial: true,
      }),
    ).toEqual({ items: [event], nextCursor: "legacy-items", partial: true });
    expect(parse({ events: [], snapshots: [snapshot] }).items).toEqual([]);
    expect(parse({ events: null, snapshots: [snapshot] }).items).toEqual([]);
  });

  it.each([
    {},
    { snapshots: [] },
    { snapshots: [snapshot, snapshot] },
    { snapshots: [null, snapshot] },
    { snapshots: [{ ...snapshot, source: "aero-vault" }] },
    { snapshots: [{ ...snapshot, data: { events: "bad", items: [event] } }] },
    { snapshots: [{ ...snapshot, data: {} }] },
    { snapshots: Array(65).fill(snapshot) },
  ])(
    "does not turn missing or invalid legacy payload into a successful empty page: %j",
    (data) => {
      expect(() => parse(data)).toThrow(
        expect.objectContaining({ code: "response.invalid" }),
      );
    },
  );

  it.each([undefined, null, [], { data: [] }, { data: null }])(
    "requires the actual data envelope: %j",
    (value) => {
      expect(() => activityPage(value)).toThrow(
        expect.objectContaining({ code: "response.invalid" }),
      );
    },
  );
});
