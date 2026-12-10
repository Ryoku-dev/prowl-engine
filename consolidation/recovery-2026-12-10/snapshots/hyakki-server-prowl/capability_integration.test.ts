/* oxlint-disable hyakki/no-global-process-runtime -- These integration tests exercise actual host-specific filesystem and subprocess behavior. */
import * as NodeOS from "node:os";
import { assert, it } from "@effect/vitest";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeHttpPlatform from "@effect/platform-node/NodeHttpPlatform";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as ProviderHost from "@hyakki/provider-core/server/ProviderHost";
import * as HostProcess from "@hyakki/shared/HostProcess";
import * as NetService from "@hyakki/shared/Net";
import {
  AuthFilesystemReadScope,
  AuthSessionId,
  EnvironmentAuthenticatedAuth,
  EnvironmentAuthenticatedPrincipal,
  EnvironmentHttpApi,
  ThreadId,
  RunId,
  RunAttemptId,
  ProviderInstanceId,
} from "@hyakki/contracts";
import * as Effect from "effect/Effect";
import * as ConfigProvider from "effect/ConfigProvider";
import * as DateTime from "effect/DateTime";
import * as Layer from "effect/Layer";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";
import { Command } from "effect/cli";
import { vi } from "vite-plus/test";
import { Etag, HttpRouter } from "effect/http";
import * as HttpApi from "effect/http-api/HttpApi";
import * as HttpApiBuilder from "effect/http-api/HttpApiBuilder";
import * as BackgroundPolicy from "../background/BackgroundPolicy.ts";
import * as ServerSecretStore from "../auth/ServerSecretStore.ts";
import * as ServerConfig from "../config.ts";
import * as ServerSettings from "../serverSettings.ts";
import { providerHostLayer } from "../provider/ProviderInstanceRegistryHydration.ts";
import * as ServerHttp from "../http.ts";
import * as ProwlService from "./ProwlService.ts";
import * as ProwlRunCapabilities from "./ProwlRunCapabilities.ts";
import * as CodeHttp from "./http.ts";
import { codeCommand } from "../cli/code.ts";
import {
  makePersistedServerRuntimeState,
  persistServerRuntimeState,
} from "../serverRuntimeState.ts";

vi.mock("../auth/EnvironmentAuth.ts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../auth/EnvironmentAuth.ts")>();
  return {
    ...actual,
    layerRuntime: Layer.mock(actual.EnvironmentAuth)({
      issueSession: () =>
        Effect.map(DateTime.now, (expiresAt) => ({
          sessionId: AuthSessionId.make("test-session"),
          token: "synthetic-token",
          method: "bearer-access-token" as const,
          scopes: [AuthFilesystemReadScope],
          subject: "test",
          client: { deviceType: "bot" as const },
          expiresAt,
        })),
      revokeSession: () => Effect.succeed(true),
    }),
  };
});

class CodeApi extends HttpApi.make("environment").add(EnvironmentHttpApi.groups.code) {}

it.effect("shares the issued Pi run capability with the actual code HTTP handler", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const baseDir = yield* fs.makeTempDirectoryScoped({ prefix: "prowl-host-integration-" });
    const capabilities = yield* ProwlRunCapabilities.ProwlRunCapabilities;
    const shared = Layer.succeed(ProwlRunCapabilities.ProwlRunCapabilities, capabilities);
    const host = yield* ProviderHost.ProviderHost.pipe(
      Effect.provide(
        providerHostLayer.pipe(
          Layer.provide(shared),
          Layer.provide(ServerSettings.layerTest()),
          Layer.provide(Layer.mock(BackgroundPolicy.BackgroundPolicy)({})),
          Layer.provide(Layer.mock(ServerSecretStore.ServerSecretStore)({})),
          Layer.provide(ServerConfig.layerTest(process.cwd(), baseDir)),
          Layer.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer)),
        ),
      ),
    );
    assert.isDefined(host.issueProwlRunCapability);
    const identity = {
      threadId: ThreadId.make("thread:one"),
      runId: RunId.make("run:one"),
      attemptId: RunAttemptId.make("attempt:one"),
      providerInstanceId: ProviderInstanceId.make("pi"),
      model: "pi/model",
    };
    const issued = yield* host.issueProwlRunCapability!(identity);
    assert.isDefined(issued);
    if (NodeOS.platform() !== "win32") {
      assert.equal((yield* fs.stat(issued!.path)).mode & 0o777, 0o600);
    }
    const token = yield* fs.readFileString(issued!.path);
    let lastAttribution: unknown;
    let lastQuery: unknown;
    const service = Layer.succeed(ProwlService.ProwlService, {
      query: (input) => {
        lastAttribution = input.attribution;
        lastQuery = { threadId: input.threadId, operation: input.operation, query: input.query };
        return Effect.succeed({
          result: { thread: input.threadId },
          measurement: { queries: 1, answer_bytes: 1, baseline_bytes: 10 },
        });
      },
    });
    const auth = Layer.succeed(EnvironmentAuthenticatedAuth, (effect) =>
      effect.pipe(
        Effect.provideService(EnvironmentAuthenticatedPrincipal, {
          sessionId: AuthSessionId.make("prowl-integration"),
          subject: "test",
          method: "bearer-access-token",
          scopes: new Set([AuthFilesystemReadScope]),
        }),
      ),
    );
    const app = HttpApiBuilder.layer(CodeApi).pipe(
      Layer.provide(CodeHttp.layer),
      Layer.provide(shared),
      Layer.provide(service),
      Layer.provide(auth),
      Layer.provide(ServerHttp.layerApiBodyLimit),
      Layer.provide(NodeHttpPlatform.layer),
      Layer.provide(Etag.layerWeak),
      Layer.provide(NodeServices.layer),
    );
    yield* Effect.acquireUseRelease(
      Effect.sync(() => HttpRouter.toWebHandler(app, { disableLogger: true })),
      ({ handler }) =>
        Effect.gen(function* () {
          const path = yield* Path.Path;
          yield* persistServerRuntimeState({
            path: path.join(baseDir, "userdata", "server-runtime.json"),
            state: yield* makePersistedServerRuntimeState({
              config: { host: "127.0.0.1", devUrl: undefined },
              port: 3773,
            }),
          });
          using _fetch = vi
            .spyOn(globalThis, "fetch")
            .mockImplementation((input, init) => handler(new Request(input, init)));
          const runCli = (thread?: string) =>
            Command.runWith(codeCommand, { version: "0.0.0" })([
              "find",
              "Lantern",
              "--base-dir",
              baseDir,
              ...(thread ? ["--thread", thread] : []),
            ]).pipe(
              Effect.provideService(HostProcess.Environment, {
                HYAKKI_THREAD_ID: "thread:one",
                HYAKKI_PROWL_RUN_CAPABILITY_FILE: issued!.path,
              }),
              Effect.provide(
                Layer.mergeAll(
                  NodeServices.layer,
                  NodeCrypto.layer,
                  NetService.layer,
                  ConfigProvider.layer(ConfigProvider.fromEnv({ env: { HYAKKI_PORT: "3773" } })),
                ),
              ),
            );
          yield* runCli();
          assert.deepEqual(lastAttribution, identity);
          assert.deepEqual(lastQuery, {
            threadId: "thread:one",
            operation: "find",
            query: "Lantern",
          });
          yield* runCli("thread:other");
          assert.deepEqual(lastQuery, {
            threadId: "thread:other",
            operation: "find",
            query: "Lantern",
          });
          assert.isUndefined(lastAttribution);
          const request = (threadId = "thread:one") =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json", "hyakki-prowl-run-token": token },
              body: JSON.stringify({ threadId, operation: "find", query: "Lantern" }),
            });
          assert.equal((yield* Effect.promise(() => handler(request()))).status, 200);
          assert.deepEqual(lastAttribution, identity);
          assert.equal((yield* Effect.promise(() => handler(request("thread:other")))).status, 200);
          assert.isUndefined(lastAttribution);
          yield* issued!.revoke;
          assert.isFalse(yield* fs.exists(issued!.path));
          yield* runCli();
          assert.isUndefined(lastAttribution);
          assert.equal((yield* Effect.promise(() => handler(request()))).status, 200);
          assert.isUndefined(lastAttribution);
        }),
      ({ dispose }) => Effect.promise(() => dispose()),
    );
  }).pipe(
    Effect.scoped,
    Effect.provide(
      ProwlRunCapabilities.layer.pipe(
        Layer.provideMerge(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer)),
      ),
    ),
  ),
);
