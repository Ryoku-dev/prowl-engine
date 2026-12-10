import { assert, it } from "@effect/vitest";
import { UsageDay } from "@hyakki/contracts";
import { aggregateProwlSavings } from "./prowlSavings.ts";

it("marks a filtered result unavailable when in-window savings have unknown model attribution", () => {
  const timestampMs = Date.parse("2026-01-01T12:00:00Z");
  const input = {
    timeZone: "UTC",
    sinceDay: "2026-01-01",
    untilDay: "2026-01-01",
    modelFilter: { include: [{ model: "one", provider: "pi" }] },
  };
  const known = { timestampMs, estimatedTokens: 20, provider: "pi" as const, model: "one" };
  assert.isUndefined(
    aggregateProwlSavings([known, { timestampMs, estimatedTokens: 10 }], input, null),
  );
  assert.deepEqual(
    aggregateProwlSavings(
      [known, { timestampMs: timestampMs - 86_400_000, estimatedTokens: 10 }],
      input,
      null,
    ),
    [{ day: UsageDay.make("2026-01-01"), estimatedTokens: 20, provider: "pi" }],
  );
  assert.deepEqual(aggregateProwlSavings([], input, null), []);
});

it("uses known attribution when a model filter does not depend on missing fields", () => {
  const timestampMs = Date.parse("2026-01-01T12:00:00Z");
  const window = { timeZone: "UTC", sinceDay: "2026-01-01", untilDay: "2026-01-01" };
  const row = { timestampMs, estimatedTokens: 20, provider: "pi" as const };
  assert.deepEqual(
    aggregateProwlSavings(
      [row],
      { ...window, modelFilter: { exclude: [{ provider: "codex", model: "one" }] } },
      null,
    ),
    [{ day: UsageDay.make("2026-01-01"), provider: "pi", estimatedTokens: 20 }],
  );
  assert.deepEqual(
    aggregateProwlSavings(
      [row],
      { ...window, modelFilter: { include: [{ provider: "codex", model: "one" }] } },
      null,
    ),
    [],
  );
  assert.deepEqual(
    aggregateProwlSavings(
      [{ timestampMs, estimatedTokens: 10, model: "one" }],
      { ...window, modelFilter: { include: [{ model: "one" }] } },
      null,
    ),
    [{ day: UsageDay.make("2026-01-01"), estimatedTokens: 10 }],
  );
  assert.isUndefined(
    aggregateProwlSavings(
      [row],
      { ...window, modelFilter: { exclude: [{ provider: "pi", model: "one" }] } },
      null,
    ),
  );
});

it("keeps verified providers separate from unattributed historical estimates", () => {
  const timestampMs = Date.parse("2026-01-01T12:00:00Z");
  assert.deepEqual(
    aggregateProwlSavings(
      [
        { timestampMs, estimatedTokens: 10, provider: null },
        { timestampMs, estimatedTokens: 20, provider: "pi" },
        { timestampMs, estimatedTokens: 30, provider: "pi" },
      ],
      { timeZone: "UTC", sinceDay: "2026-01-01", untilDay: "2026-01-01" },
      null,
    ),
    [
      { day: UsageDay.make("2026-01-01"), estimatedTokens: 10 },
      { day: UsageDay.make("2026-01-01"), estimatedTokens: 50, provider: "pi" },
    ],
  );
});

it("buckets estimates in the requested timezone and excludes adjacent days", () => {
  const rows = [
    { timestampMs: Date.parse("2026-01-01T04:59:00Z"), estimatedTokens: 10 },
    { timestampMs: Date.parse("2026-01-01T05:01:00Z"), estimatedTokens: 20 },
    { timestampMs: Date.parse("2026-01-02T04:59:00Z"), estimatedTokens: 30 },
    { timestampMs: Date.parse("2026-01-02T05:00:00Z"), estimatedTokens: 40 },
  ];
  assert.deepEqual(
    aggregateProwlSavings(
      rows,
      {
        timeZone: "America/New_York",
        sinceDay: "2026-01-01",
        untilDay: "2026-01-01",
      },
      null,
    ),
    [{ day: UsageDay.make("2026-01-01"), estimatedTokens: 50 }],
  );
});

it("uses the same fixed hour windows as processed-token usage", () => {
  const start = Date.parse("2026-01-01T05:30:00Z");
  assert.deepEqual(
    aggregateProwlSavings(
      [
        { timestampMs: start + 1000, estimatedTokens: 10 },
        { timestampMs: start + 3_600_000, estimatedTokens: 20 },
        { timestampMs: start + 7_200_000, estimatedTokens: 40 },
      ],
      { timeZone: "America/New_York", sinceDay: "2026-01-01", untilDay: "2026-01-01" },
      {
        sinceTimeMs: start,
        untilTimeMs: start + 7_200_000,
      },
    ),
    [
      {
        day: UsageDay.make("2026-01-01"),
        hourStart: "2026-01-01T05:30:00.000Z",
        estimatedTokens: 10,
      },
      {
        day: UsageDay.make("2026-01-01"),
        hourStart: "2026-01-01T06:30:00.000Z",
        estimatedTokens: 20,
      },
    ],
  );
});

it("keeps one hourly bucket when the hour crosses local midnight", () => {
  const start = Date.parse("2026-01-02T04:30:00Z");
  assert.deepEqual(
    aggregateProwlSavings(
      [
        { timestampMs: start + 10 * 60_000, estimatedTokens: 10 },
        { timestampMs: start + 40 * 60_000, estimatedTokens: 20 },
      ],
      { timeZone: "America/New_York", sinceDay: "2026-01-01", untilDay: "2026-01-02" },
      { sinceTimeMs: start, untilTimeMs: start + 3_600_000 },
    ),
    [
      {
        day: UsageDay.make("2026-01-01"),
        hourStart: "2026-01-02T04:30:00.000Z",
        estimatedTokens: 30,
      },
    ],
  );
});

it("keeps the two repeated DST hours separate and excludes the end boundary", () => {
  const start = Date.parse("2026-11-01T05:00:00Z");
  assert.deepEqual(
    aggregateProwlSavings(
      [
        { timestampMs: start, estimatedTokens: 10 },
        { timestampMs: start + 3_600_000, estimatedTokens: 20 },
        { timestampMs: start + 7_200_000, estimatedTokens: 40 },
      ],
      { timeZone: "America/New_York", sinceDay: "2026-11-01", untilDay: "2026-11-01" },
      { sinceTimeMs: start, untilTimeMs: start + 7_200_000 },
    ),
    [
      {
        day: UsageDay.make("2026-11-01"),
        hourStart: "2026-11-01T05:00:00.000Z",
        estimatedTokens: 10,
      },
      {
        day: UsageDay.make("2026-11-01"),
        hourStart: "2026-11-01T06:00:00.000Z",
        estimatedTokens: 20,
      },
    ],
  );
});
