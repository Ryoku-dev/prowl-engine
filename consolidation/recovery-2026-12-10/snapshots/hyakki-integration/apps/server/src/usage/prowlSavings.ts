import {
  UsageDay,
  type UsageModelFilter,
  type UsageModelSelector,
  type UsageProwlSavingsBucket,
  type UsageProviderKind,
} from "@hyakki/contracts";
import * as DateTime from "effect/DateTime";

import { keepsUsageRecord, makeDayFormatter, usageTimestampFilter } from "./usageAggregation.ts";

function partialFilterMatch(
  filter: UsageModelFilter,
  row: { readonly provider?: UsageProviderKind | null; readonly model?: string | null },
): boolean | undefined {
  const model = row.model?.trim() || undefined;
  const matches = (selector: UsageModelSelector) => {
    if (model !== undefined && selector.model !== model) return false;
    if (
      row.provider != null &&
      selector.provider !== undefined &&
      selector.provider !== row.provider
    )
      return false;
    return model === undefined || (selector.provider !== undefined && row.provider == null)
      ? undefined
      : true;
  };
  const anyMatch = (selectors: readonly UsageModelSelector[]) => {
    const results = selectors.map(matches);
    return results.includes(true) ? true : results.includes(undefined) ? undefined : false;
  };
  const included = filter.include === undefined ? true : anyMatch(filter.include);
  const excluded = filter.exclude === undefined ? false : anyMatch(filter.exclude);
  if (included === false || excluded === true) return false;
  if (included === true && excluded === false) return true;
  return undefined;
}

export function aggregateProwlSavings(
  rows: ReadonlyArray<{
    readonly timestampMs: number;
    readonly estimatedTokens: number;
    readonly provider?: UsageProviderKind | null;
    readonly model?: string | null;
  }>,
  input: {
    readonly timeZone: string;
    readonly sinceDay: string;
    readonly untilDay: string;
    readonly modelFilter?: UsageModelFilter | undefined;
  },
  hourlyWindow: { readonly sinceTimeMs: number; readonly untilTimeMs: number } | null,
): readonly UsageProwlSavingsBucket[] | undefined {
  const buckets = new Map<string, UsageProwlSavingsBucket>();
  const toDay = makeDayFormatter(input.timeZone);
  const inWindow = usageTimestampFilter({ ...input, ...hourlyWindow });
  for (const row of rows) {
    if (!inWindow(row.timestampMs)) continue;
    if (input.modelFilter !== undefined) {
      const kept =
        row.provider != null && row.model?.trim()
          ? keepsUsageRecord(input.modelFilter, { provider: row.provider, model: row.model })
          : partialFilterMatch(input.modelFilter, row);
      if (kept === undefined) return undefined;
      if (!kept) continue;
    }
    const hourStartMs =
      hourlyWindow === null
        ? undefined
        : hourlyWindow.sinceTimeMs +
          Math.floor((row.timestampMs - hourlyWindow.sinceTimeMs) / 3_600_000) * 3_600_000;
    const day = UsageDay.make(toDay(hourStartMs ?? row.timestampMs));
    const hourStart =
      hourStartMs === undefined ? undefined : DateTime.formatIso(DateTime.makeUnsafe(hourStartMs));
    const key = `${day}\0${hourStart ?? ""}\0${row.provider ?? ""}`;
    const previous = buckets.get(key);
    buckets.set(key, {
      day,
      ...(hourStart === undefined ? {} : { hourStart }),
      ...(row.provider == null ? {} : { provider: row.provider }),
      estimatedTokens: (previous?.estimatedTokens ?? 0) + row.estimatedTokens,
    });
  }
  return [...buckets.values()];
}
