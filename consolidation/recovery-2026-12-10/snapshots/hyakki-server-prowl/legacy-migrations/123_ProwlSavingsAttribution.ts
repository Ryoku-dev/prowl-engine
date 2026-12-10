import * as Effect from "effect/Effect";
import * as SqlClient from "effect/sql/SqlClient";

export default Effect.gen(function* () {
  const sql = yield* SqlClient.SqlClient;
  yield* sql`ALTER TABLE prowl_savings ADD COLUMN run_id TEXT`;
  yield* sql`ALTER TABLE prowl_savings ADD COLUMN attempt_id TEXT`;
  yield* sql`ALTER TABLE prowl_savings ADD COLUMN provider_instance_id TEXT`;
  yield* sql`ALTER TABLE prowl_savings ADD COLUMN model TEXT`;
});
