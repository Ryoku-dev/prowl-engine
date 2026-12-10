import * as Effect from "effect/Effect";
import * as SqlClient from "effect/sql/SqlClient";

export default Effect.gen(function* () {
  const sql = yield* SqlClient.SqlClient;
  yield* sql`CREATE TABLE prowl_savings (
    occurred_at_ms INTEGER NOT NULL,
    estimated_tokens INTEGER NOT NULL CHECK (estimated_tokens > 0)
  )`;
  yield* sql`CREATE INDEX prowl_savings_time ON prowl_savings (occurred_at_ms)`;
});
