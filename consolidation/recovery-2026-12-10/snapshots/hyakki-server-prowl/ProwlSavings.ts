import * as Clock from "effect/Clock";
import * as Context from "effect/Context";
import * as Duration from "effect/Duration";
import * as Effect from "effect/Effect";
import * as Exit from "effect/Exit";
import * as Layer from "effect/Layer";
import * as SqlClient from "effect/sql/SqlClient";

import type { ProwlRunIdentity } from "./ProwlRunCapabilities.ts";

import { PersistenceSqlError } from "../persistence/Errors.ts";

export class ProwlSavings extends Context.Service<
  ProwlSavings,
  {
    readonly record: (
      measurement: {
        readonly answer_bytes: number;
        readonly baseline_bytes: number;
      },
      attribution?: ProwlRunIdentity,
    ) => Effect.Effect<void, PersistenceSqlError>;
    readonly read: (
      startMs: number,
      endMs: number,
    ) => Effect.Effect<
      ReadonlyArray<{
        readonly timestampMs: number;
        readonly estimatedTokens: number;
        readonly provider?: "pi" | "codex" | "claude" | "muse" | null;
        readonly model?: string | null;
      }>,
      PersistenceSqlError
    >;
  }
>()("hyakki/prowl/ProwlSavings") {}

export const layer = Layer.effect(
  ProwlSavings,
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    const ensureSchema = yield* Effect.cachedWithTTL(
      Effect.gen(function* () {
        const existing = yield* sql<{ readonly name: string }>`PRAGMA table_info(prowl_savings)`;
        const required = [
          "occurred_at_ms",
          "estimated_tokens",
          "run_id",
          "attempt_id",
          "provider_instance_id",
          "model",
          "provider_kind",
        ];
        if (required.every((name) => existing.some((column) => column.name === name))) return;
        yield* sql.withTransaction(
          Effect.gen(function* () {
            yield* sql`CREATE TABLE IF NOT EXISTS prowl_savings (occurred_at_ms INTEGER NOT NULL, estimated_tokens INTEGER NOT NULL CHECK (estimated_tokens > 0))`;
            yield* sql`CREATE INDEX IF NOT EXISTS prowl_savings_time ON prowl_savings (occurred_at_ms)`;
            const columns = yield* sql<{ readonly name: string }>`PRAGMA table_info(prowl_savings)`;
            if (!columns.some((column) => column.name === "run_id"))
              yield* sql`ALTER TABLE prowl_savings ADD COLUMN run_id TEXT`;
            if (!columns.some((column) => column.name === "attempt_id"))
              yield* sql`ALTER TABLE prowl_savings ADD COLUMN attempt_id TEXT`;
            if (!columns.some((column) => column.name === "provider_instance_id"))
              yield* sql`ALTER TABLE prowl_savings ADD COLUMN provider_instance_id TEXT`;
            if (!columns.some((column) => column.name === "model"))
              yield* sql`ALTER TABLE prowl_savings ADD COLUMN model TEXT`;
            if (!columns.some((column) => column.name === "provider_kind"))
              yield* sql`ALTER TABLE prowl_savings ADD COLUMN provider_kind TEXT`;
          }),
        );
      }).pipe(
        Effect.mapError(
          (cause) => new PersistenceSqlError({ operation: "initializeProwlSavings", cause }),
        ),
      ),
      (exit) => (Exit.isSuccess(exit) ? Duration.infinity : Duration.zero),
    );
    return ProwlSavings.of({
      record: Effect.fn("ProwlSavings.record")(function* (measurement, attribution) {
        // Match Prowl's 70% margin for partial file reads and tokenizer variation.
        const estimatedTokens = Math.floor(
          (Math.max(0, measurement.baseline_bytes - measurement.answer_bytes) * 0.7) / 4,
        );
        if (estimatedTokens === 0) return;
        yield* ensureSchema;
        const now = yield* Clock.currentTimeMillis;
        yield* sql`INSERT INTO prowl_savings (occurred_at_ms, estimated_tokens, run_id, attempt_id, provider_instance_id, model, provider_kind) VALUES (${now}, ${estimatedTokens}, ${attribution?.runId ?? null}, ${attribution?.attemptId ?? null}, ${attribution?.providerInstanceId ?? null}, ${attribution?.model ?? null}, ${attribution?.providerKind ?? null})`.pipe(
          Effect.mapError(
            (cause) => new PersistenceSqlError({ operation: "recordProwlSavings", cause }),
          ),
        );
      }),
      read: Effect.fn("ProwlSavings.read")((startMs, endMs) =>
        ensureSchema.pipe(
          Effect.andThen(sql<{
            readonly timestampMs: number;
            readonly estimatedTokens: number;
            readonly provider: "pi" | "codex" | "claude" | "muse" | null;
            readonly model: string | null;
          }>`
        SELECT occurred_at_ms AS "timestampMs", estimated_tokens AS "estimatedTokens", provider_kind AS "provider", model
        FROM prowl_savings WHERE occurred_at_ms >= ${startMs} AND occurred_at_ms < ${endMs}
      `),

          Effect.mapError(
            (cause) => new PersistenceSqlError({ operation: "readProwlSavings", cause }),
          ),
        ),
      ),
    });
  }),
);
