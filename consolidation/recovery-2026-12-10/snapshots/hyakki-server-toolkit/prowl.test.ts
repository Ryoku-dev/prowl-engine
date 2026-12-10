import { EnvironmentId, ProviderInstanceId, ThreadId } from "@hyakki/contracts";
import { assert, it } from "@effect/vitest";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import { McpSchema, McpServer } from "effect/ai";

import * as ProwlService from "../../../prowl/ProwlService.ts";
import * as McpHttpServer from "../../McpHttpServer.ts";
import * as McpInvocationContext from "../../McpInvocationContext.ts";
import { ProwlToolkit } from "./tools.ts";
import * as Handlers from "./handlers.ts";

it.effect("rejects a direct code tool invocation without trusted filesystem permissions", () => {
  let received: ThreadId | undefined;
  return Effect.gen(function* () {
    const threadId = ThreadId.make("thread:prowl");
    const server = yield* McpServer.McpServer;
    const result = yield* server
      .callTool({ name: "hyakki_code_search", arguments: { operation: "find", query: "Lantern" } })
      .pipe(
        Effect.provideService(McpInvocationContext.McpInvocationContext, {
          environmentId: EnvironmentId.make("environment"),
          requestNamespace: "session",
          issuedAt: 0,
          thread: {
            threadId,
            providerSessionId: "session",
            providerInstanceId: ProviderInstanceId.make("codex"),
          },
          client: undefined,
          capabilities: new Set(["orchestration"] as const),
        }),
        Effect.provideService(
          McpSchema.McpServerClient,
          McpSchema.McpServerClient.of({
            clientId: 1,
            protocolVersion: "2025-06-18",
            clientCapabilities: {},
            clientInfo: { name: "test", version: "1" },
            initializePayload: {
              protocolVersion: "2025-06-18",
              capabilities: {},
              clientInfo: { name: "test", version: "1" },
            },
            getClient: Effect.die("unused"),
          }),
        ),
      );
    assert.equal(result.isError, true);
    assert.isUndefined(received);
  }).pipe(
    Effect.provide(
      McpHttpServer.toolkitRegistration(ProwlToolkit, Handlers.layer).pipe(
        Layer.provideMerge(McpHttpServer.layerInProcessMcpServer),
        Layer.provide(
          Layer.mock(ProwlService.ProwlService)({
            query: (input) => {
              received = input.threadId;
              return Effect.succeed({
                result: [{ name: "Lantern" }],
                measurement: { queries: 1, answer_bytes: 10, baseline_bytes: 100 },
              });
            },
          }),
        ),
      ),
    ),
  );
});
