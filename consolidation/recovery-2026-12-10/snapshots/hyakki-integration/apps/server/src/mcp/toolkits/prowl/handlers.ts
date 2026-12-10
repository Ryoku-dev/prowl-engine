import * as Effect from "effect/Effect";

import * as McpInvocationContext from "../../McpInvocationContext.ts";
import * as McpToolAccess from "../../McpToolAccess.ts";
import { unavailable } from "../../threadAccess.ts";
import { ProwlToolkit } from "./tools.ts";

export const layer = McpToolAccess.toLayer(ProwlToolkit, {
  hyakki_code_search: McpToolAccess.readsAsCaller(() =>
    Effect.gen(function* () {
      yield* McpInvocationContext.McpInvocationContext.pipe(
        Effect.flatMap((scope) =>
          McpInvocationContext.requireThreadScope(scope, "hyakki_code_search"),
        ),
      );
      return yield* unavailable();
    }),
  ),
});
