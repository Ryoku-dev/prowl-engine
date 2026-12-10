import { assert, it } from "@effect/vitest";
import { ThreadId, RunId, RunAttemptId, ProviderInstanceId } from "@hyakki/contracts";
import * as SqlClient from "effect/sql/SqlClient";
import * as NodeSqliteClient from "@hyakki/shared/nodeSqliteClient";
import * as Effect from "effect/Effect";
import * as Exit from "effect/Exit";
import * as Layer from "effect/Layer";
import * as TestClock from "effect/testing/TestClock";

import createTable from "./legacy-migrations/121_ProwlSavings.ts";
import addAttribution from "./legacy-migrations/123_ProwlSavingsAttribution.ts";
import addProvider from "./legacy-migrations/124_ProwlSavingsProvider.ts";
import { runMigrations } from "../persistence/Migrations.ts";
import * as ProwlSavings from "./ProwlSavings.ts";

it.effect("records nonnegative whole-file savings and selects only the requested time window", () =>
  Effect.gen(function* () {
    yield* createTable;
    yield* addAttribution;
    yield* addProvider;
    const savings = yield* ProwlSavings.ProwlSavings;
    yield* TestClock.setTime(1_000);
    yield* savings.record({ baseline_bytes: 100, answer_bytes: 20 });
    yield* savings.record({ baseline_bytes: 5, answer_bytes: 30 });
    yield* TestClock.setTime(2_000);
    yield* savings.record({ baseline_bytes: 40, answer_bytes: 20 });
    assert.deepEqual(yield* savings.read(0, 2_000), [
      { timestampMs: 1_000, estimatedTokens: 14, provider: null, model: null },
    ]);
    assert.deepEqual(yield* savings.read(2_000, 3_000), [
      { timestampMs: 2_000, estimatedTokens: 3, provider: null, model: null },
    ]);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);

it.effect("preserves older estimates and records only verified attribution", () =>
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    yield* createTable;
    yield* sql`INSERT INTO prowl_savings (occurred_at_ms, estimated_tokens) VALUES (1, 4)`;
    yield* addAttribution;
    yield* addProvider;
    const savings = yield* ProwlSavings.ProwlSavings;
    yield* TestClock.setTime(2);
    yield* savings.record(
      { baseline_bytes: 100, answer_bytes: 20 },
      {
        threadId: ThreadId.make("thread:one"),
        runId: RunId.make("run:one"),
        attemptId: RunAttemptId.make("attempt:one"),
        providerInstanceId: ProviderInstanceId.make("pi"),
        providerKind: "pi",
        model: "provider/model",
      },
    );
    yield* TestClock.setTime(3);
    yield* savings.record(
      { baseline_bytes: 100, answer_bytes: 20 },
      {
        threadId: ThreadId.make("thread:codex"),
        providerInstanceId: ProviderInstanceId.make("custom-codex"),
        providerKind: "codex",
      },
    );
    yield* TestClock.setTime(4);
    yield* savings.record(
      { baseline_bytes: 100, answer_bytes: 20 },
      {
        threadId: ThreadId.make("thread:muse"),
        providerInstanceId: ProviderInstanceId.make("custom-muse"),
        providerKind: "muse",
      },
    );
    const rows = yield* sql<{
      readonly run: string | null;
      readonly provider: string | null;
      readonly model: string | null;
      readonly kind: string | null;
    }>`SELECT run_id AS run, provider_instance_id AS provider, model, provider_kind AS kind FROM prowl_savings ORDER BY occurred_at_ms`;
    assert.deepEqual(rows, [
      { run: null, provider: null, model: null, kind: null },
      { run: "run:one", provider: "pi", model: "provider/model", kind: "pi" },
      { run: null, provider: "custom-codex", model: null, kind: "codex" },
      { run: null, provider: "custom-muse", model: null, kind: "muse" },
    ]);
    assert.deepEqual(yield* savings.read(0, 3), [
      { timestampMs: 1, estimatedTokens: 4, provider: null, model: null },
      { timestampMs: 2, estimatedTokens: 14, provider: "pi", model: "provider/model" },
    ]);
    assert.deepEqual(yield* savings.read(3, 4), [
      { timestampMs: 3, estimatedTokens: 14, provider: "codex", model: null },
    ]);
    assert.deepEqual(yield* savings.read(4, 5), [
      { timestampMs: 4, estimatedTokens: 14, provider: "muse", model: null },
    ]);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);

it.effect("creates the savings schema without advancing the application migration ledger", () =>
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    const savings = yield* ProwlSavings.ProwlSavings;
    yield* savings.record({ baseline_bytes: 100, answer_bytes: 20 });
    assert.lengthOf(yield* savings.read(0, Number.MAX_SAFE_INTEGER), 1);
    const ledger =
      yield* sql`SELECT name FROM sqlite_master WHERE type='table' AND name='effect_sql_migrations'`;
    assert.lengthOf(ledger, 0);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);

it.effect("retries schema initialization after a transient database error", () =>
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    const savings = yield* ProwlSavings.ProwlSavings;
    yield* sql`CREATE VIEW prowl_savings AS SELECT 1 AS incompatible`;
    assert.isTrue(Exit.isFailure(yield* Effect.exit(savings.read(0, 10))));
    yield* sql`DROP VIEW prowl_savings`;
    yield* savings.record({ baseline_bytes: 100, answer_bytes: 20 });
    assert.lengthOf(yield* savings.read(0, Number.MAX_SAFE_INTEGER), 1);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);

it.effect("preserves savings rows and a 120 through 124 ledger", () =>
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    yield* runMigrations();
    yield* sql`INSERT OR IGNORE INTO effect_sql_migrations (migration_id, name) VALUES (120, 'YokaiMemories'), (122, 'WorkflowStepThreadIndex')`;
    yield* sql`INSERT INTO effect_sql_migrations (migration_id, name) VALUES (121, 'ProwlSavings'), (123, 'ProwlSavingsAttribution'), (124, 'ProwlSavingsProvider')`;
    const legacy =
      yield* sql`SELECT migration_id, name FROM effect_sql_migrations WHERE migration_id BETWEEN 120 AND 124 ORDER BY migration_id`;
    assert.deepEqual(legacy, [
      { migration_id: 120, name: "YokaiMemories" },
      { migration_id: 121, name: "ProwlSavings" },
      { migration_id: 122, name: "WorkflowStepThreadIndex" },
      { migration_id: 123, name: "ProwlSavingsAttribution" },
      { migration_id: 124, name: "ProwlSavingsProvider" },
    ]);
    yield* createTable;
    yield* addAttribution;
    yield* addProvider;
    yield* sql`INSERT INTO prowl_savings (occurred_at_ms, estimated_tokens) VALUES (1, 4)`;
    const before =
      yield* sql`SELECT migration_id, name FROM effect_sql_migrations ORDER BY migration_id`;
    yield* runMigrations();
    const savings = yield* ProwlSavings.ProwlSavings;
    assert.deepEqual(yield* savings.read(0, 2), [
      { timestampMs: 1, estimatedTokens: 4, provider: null, model: null },
    ]);
    const after =
      yield* sql`SELECT migration_id, name FROM effect_sql_migrations ORDER BY migration_id`;
    assert.deepEqual(after, before);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);

it.effect("upgrades a 121-era savings table without losing rows", () =>
  Effect.gen(function* () {
    const sql = yield* SqlClient.SqlClient;
    yield* createTable;
    yield* sql`INSERT INTO prowl_savings (occurred_at_ms, estimated_tokens) VALUES (1, 4)`;
    const savings = yield* ProwlSavings.ProwlSavings;
    assert.deepEqual(yield* savings.read(0, 2), [
      { timestampMs: 1, estimatedTokens: 4, provider: null, model: null },
    ]);
  }).pipe(
    Effect.provide(
      ProwlSavings.layer.pipe(Layer.provideMerge(NodeSqliteClient.layer({ filename: ":memory:" }))),
    ),
  ),
);
