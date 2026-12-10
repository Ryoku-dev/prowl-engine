import { assert, it } from "@effect/vitest";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeHttpPlatform from "@effect/platform-node/NodeHttpPlatform";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as ProviderHost from "@hyakki/provider-core/server/ProviderHost";
import {
  AuthFilesystemReadScope,
  AuthSessionId,
  EnvironmentAuthenticatedAuth,
  EnvironmentAuthenticatedPrincipal,
  EnvironmentHttpApi,
  ProviderInstanceId,
  ThreadId,
} from "@hyakki/contracts";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Layer from "effect/Layer";
import { Etag, HttpRouter } from "effect/http";
import * as HttpApi from "effect/http-api/HttpApi";
import * as HttpApiBuilder from "effect/http-api/HttpApiBuilder";
import * as BackgroundPolicy from "../background/BackgroundPolicy.ts";
import * as ServerSecretStore from "../auth/ServerSecretStore.ts";
import * as ServerConfig from "../config.ts";
import * as ServerSettings from "../serverSettings.ts";
import * as ServerHttp from "../http.ts";
import { providerHostLayer } from "../provider/ProviderInstanceRegistryHydration.ts";
import * as ProwlRunCapabilities from "./ProwlRunCapabilities.ts";
import * as ProwlService from "./ProwlService.ts";
import * as CodeHttp from "./http.ts";

class CodeApi extends HttpApi.make("environment").add(EnvironmentHttpApi.groups.code) {}

it.effect(
  "shares production-provided capabilities across independently built host and route layers",
  () =>
    Effect.gen(function* () {
      const fs = yield* FileSystem.FileSystem;
      const baseDir = yield* fs.makeTempDirectoryScoped({ prefix: "prowl-composition-" });
      const identity = {
        threadId: ThreadId.make("thread:composition"),
        providerInstanceId: ProviderInstanceId.make("pi"),
      };
      let token: string | undefined;
      let revoke: Effect.Effect<void> | undefined;
      let attribution: unknown;

      const issuer = Layer.effectDiscard(
        Effect.gen(function* () {
          const host = yield* ProviderHost.ProviderHost;
          assert.isDefined(host.issueProwlRunCapability);
          const issued = yield* host.issueProwlRunCapability!(identity);
          assert.isDefined(issued);
          token = yield* fs.readFileString(issued!.path);
          revoke = issued!.revoke;
        }),
      ).pipe(
        Layer.provide(providerHostLayer),
        Layer.provide(ServerSettings.layerTest()),
        Layer.provide(Layer.mock(BackgroundPolicy.BackgroundPolicy)({})),
        Layer.provide(Layer.mock(ServerSecretStore.ServerSecretStore)({})),
        Layer.provide(ServerConfig.layerTest(process.cwd(), baseDir)),
      );
      const route = HttpApiBuilder.layer(CodeApi).pipe(
        Layer.provide(CodeHttp.layer),
        Layer.provide(
          Layer.succeed(ProwlService.ProwlService, {
            query: (input) => {
              attribution = input.attribution;
              return Effect.succeed({
                result: {},
                measurement: { queries: 1, answer_bytes: 1, baseline_bytes: 10 },
              });
            },
          }),
        ),
        Layer.provide(
          Layer.succeed(EnvironmentAuthenticatedAuth, (effect) =>
            effect.pipe(
              Effect.provideService(EnvironmentAuthenticatedPrincipal, {
                sessionId: AuthSessionId.make("composition"),
                subject: "test",
                method: "bearer-access-token",
                scopes: new Set([AuthFilesystemReadScope]),
              }),
            ),
          ),
        ),
        Layer.provide(ServerHttp.layerApiBodyLimit),
        Layer.provide(NodeHttpPlatform.layer),
        Layer.provide(Etag.layerWeak),
      );
      const app = Layer.mergeAll(route, issuer).pipe(
        ProwlRunCapabilities.provideShared,
        Layer.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer)),
      );
      yield* Effect.acquireUseRelease(
        Effect.sync(() => HttpRouter.toWebHandler(app, { disableLogger: true })),
        ({ handler }) =>
          Effect.gen(function* () {
            const request = () =>
              new Request("http://hyakki.test/api/code/query", {
                method: "POST",
                headers: {
                  "content-type": "application/json",
                  ...(token ? { "hyakki-prowl-run-token": token } : {}),
                },
                body: JSON.stringify({
                  threadId: identity.threadId,
                  operation: "find",
                  query: "x",
                }),
              });
            // The first request initializes the graph, including the host's capability issuer.
            assert.equal((yield* Effect.promise(() => handler(request()))).status, 200);
            assert.isDefined(token);
            assert.equal((yield* Effect.promise(() => handler(request()))).status, 200);
            assert.deepEqual(attribution, identity);
            yield* revoke!;
            assert.equal((yield* Effect.promise(() => handler(request()))).status, 200);
            assert.isUndefined(attribution);
          }),
        ({ dispose }) => Effect.promise(() => dispose()),
      );
    }).pipe(Effect.scoped, Effect.provide(NodeServices.layer)),
);
