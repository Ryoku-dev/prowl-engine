import { assert, it } from "@effect/vitest";
import * as NodeHttpPlatform from "@effect/platform-node/NodeHttpPlatform";
import * as NodeServices from "@effect/platform-node/NodeServices";
import {
  AuthFilesystemReadScope,
  AuthFilesystemWriteScope,
  AuthSessionId,
  EnvironmentAuthenticatedAuth,
  EnvironmentAuthenticatedPrincipal,
  EnvironmentHttpApi,
  ThreadId,
  RunId,
  RunAttemptId,
  ProviderInstanceId,
  type AuthEnvironmentScope,
} from "@hyakki/contracts";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import { Etag, HttpRouter } from "effect/http";
import * as HttpApi from "effect/http-api/HttpApi";
import * as HttpApiBuilder from "effect/http-api/HttpApiBuilder";

import * as ProwlService from "./ProwlService.ts";
import * as ProwlRunCapabilities from "./ProwlRunCapabilities.ts";
import * as ProwlEngine from "./ProwlEngine.ts";
import * as CodeHttp from "./http.ts";
import * as ServerHttp from "../http.ts";

class CodeApi extends HttpApi.make("environment").add(EnvironmentHttpApi.groups.code) {}

it.effect("only lets clients with filesystem access query the thread's code", () =>
  Effect.gen(function* () {
    let calls = 0;
    let lastOperation: unknown;
    let scopes = new Set<AuthEnvironmentScope>();
    const auth = Layer.succeed(EnvironmentAuthenticatedAuth, (effect) =>
      Effect.suspend(() =>
        effect.pipe(
          Effect.provideService(EnvironmentAuthenticatedPrincipal, {
            sessionId: AuthSessionId.make("prowl-http-test"),
            subject: "test",
            method: "bearer-access-token",
            scopes,
          }),
        ),
      ),
    );
    const service = Layer.succeed(ProwlService.ProwlService, {
      query: (input) => {
        calls += 1;
        lastOperation = input;
        if (input.query === "bad-cursor")
          return Effect.fail(
            new ProwlEngine.ProwlRequestError({ detail: "invalid reference cursor" }),
          );
        if (input.query === "denied")
          return Effect.fail(
            new ProwlEngine.ProwlRequestError({
              detail:
                "Code intelligence could not read required files because access was denied. No results were returned.",
            }),
          );
        return Effect.succeed({
          result: { thread: input.threadId },
          measurement: { queries: 1, answer_bytes: 1, baseline_bytes: 10 },
        });
      },
    });
    const identity = {
      threadId: ThreadId.make("thread:one"),
      runId: RunId.make("run:one"),
      attemptId: RunAttemptId.make("attempt:one"),
      providerInstanceId: ProviderInstanceId.make("pi"),
    };
    const app = HttpApiBuilder.layer(CodeApi).pipe(
      Layer.provide(CodeHttp.layer),
      Layer.provide(
        Layer.mock(ProwlRunCapabilities.ProwlRunCapabilities)({
          resolve: (token, threadId) =>
            Effect.succeed(
              token === "valid" && threadId === identity.threadId ? identity : undefined,
            ),
        }),
      ),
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
        Effect.promise(async () => {
          const request = () =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({ threadId: "thread:one", operation: "find", query: "Lantern" }),
            });
          assert.equal((await handler(request())).status, 403);
          assert.equal(calls, 0);
          const checkReport = (notes: string) =>
            new Request("http://hyakki.test/api/code/review-check", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                reviewId: "rvw_test",
                report: { notes },
              }),
            });
          assert.equal((await handler(checkReport(""))).status, 403);
          assert.equal(calls, 0);
          scopes = new Set([AuthFilesystemReadScope]);
          const allowed = await handler(request());
          assert.equal(allowed.status, 200);
          assert.deepEqual(await allowed.json(), { result: { thread: "thread:one" } });
          assert.equal(calls, 1);
          const withCapability = (token: string, threadId: string) =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json", "hyakki-prowl-run-token": token },
              body: JSON.stringify({ threadId, operation: "find", query: "Lantern" }),
            });
          assert.equal((await handler(withCapability("invalid", "thread:one"))).status, 200);
          assert.notProperty(lastOperation as object, "attribution");
          assert.equal((await handler(withCapability("valid", "thread:other"))).status, 200);
          assert.notProperty(lastOperation as object, "attribution");
          assert.equal((await handler(withCapability("valid", "thread:one"))).status, 200);
          assert.deepEqual((lastOperation as { attribution?: unknown }).attribution, identity);
          calls -= 3;
          const bad = await handler(
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                operation: "references",
                query: "bad-cursor",
              }),
            }),
          );
          const denied = await handler(
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({ threadId: "thread:one", operation: "find", query: "denied" }),
            }),
          );
          assert.equal(denied.status, 400);
          assert.deepEqual(await denied.json(), {
            _tag: "EnvironmentCodeRequestError",
            detail:
              "Code intelligence could not read required files because access was denied. No results were returned.",
          });
          calls -= 1;
          assert.equal(bad.status, 400);
          assert.deepEqual(await bad.json(), {
            _tag: "EnvironmentCodeRequestError",
            detail: "invalid reference cursor",
          });
          calls -= 1;
          const page = (operation: string, reference_offset: number, reference_limit: number) =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                operation,
                query: "Lantern",
                reference_offset,
                reference_limit,
                reference_generation: "generation-1",
              }),
            });
          assert.equal((await handler(page("references", 40, 20))).status, 200);
          assert.deepEqual(lastOperation, {
            threadId: "thread:one",
            operation: "references",
            query: "Lantern",
            reference_offset: 40,
            reference_limit: 20,
            reference_generation: "generation-1",
          });
          assert.equal((await handler(page("references", 1_000_001, 20))).status, 200);
          assert.equal(
            (await handler(page("references", Number.MAX_SAFE_INTEGER - 200, 20))).status,
            200,
          );
          assert.equal(
            (await handler(page("references", Number.MAX_SAFE_INTEGER - 199, 20))).status,
            400,
          );
          assert.equal((await handler(page("references", -1, 20))).status, 400);
          assert.equal((await handler(page("references", 0, 201))).status, 400);
          assert.equal((await handler(page("find", 40, 20))).status, 400);
          const missingGeneration = new Request("http://hyakki.test/api/code/query", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({
              threadId: "thread:one",
              operation: "references",
              query: "Lantern",
              reference_offset: 40,
            }),
          });
          const missingGenerationResponse = await handler(missingGeneration);
          assert.equal(missingGenerationResponse.status, 400);
          assert.deepEqual(await missingGenerationResponse.json(), {
            _tag: "EnvironmentCodeRequestError",
            detail:
              "reference continuation requires the generation returned by the previous page; restart at offset 0",
          });
          const cursorPage = (extra: object = {}) =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                operation: "references",
                query: "Lantern",
                reference_cursor: "cursor-1",
                ...extra,
              }),
            });
          assert.equal((await handler(cursorPage())).status, 200);
          assert.equal(
            (await handler(cursorPage({ rust_cfg: ["unix", 'target_os="linux"'] }))).status,
            200,
          );
          assert.deepEqual((lastOperation as { rust_cfg?: string[] }).rust_cfg, [
            "unix",
            'target_os="linux"',
          ]);
          const invalidCfgOperation = new Request("http://hyakki.test/api/code/query", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({
              threadId: "thread:one",
              operation: "find",
              query: "Lantern",
              rust_cfg: [],
            }),
          });
          assert.equal((await handler(invalidCfgOperation)).status, 400);
          assert.equal(
            (await handler(cursorPage({ reference_offset: 1, reference_generation: "g" }))).status,
            400,
          );
          for (const operation of ["review-plan", "review-unit", "changed", "wip", "doctor"]) {
            const review = new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                operation,
                query: operation === "review-unit" ? "rvw_test/unit_test" : "",
              }),
            });
            assert.equal((await handler(review)).status, 200);
          }
          const scoped = (operation: string) =>
            new Request("http://hyakki.test/api/code/query", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                operation,
                query: "",
                review: { base: "main", head: "HEAD" },
              }),
            });
          assert.equal((await handler(scoped("find"))).status, 400);
          assert.equal((await handler(scoped("review-plan"))).status, 200);
          assert.deepEqual(lastOperation, {
            threadId: "thread:one",
            operation: "review-plan",
            query: "",
            review: { base: "main", head: "HEAD" },
          });
          assert.equal((await handler(checkReport("x".repeat(1_100_000)))).status, 200);
          assert.equal((await handler(checkReport("x".repeat(16 * 1024 * 1024 + 1)))).status, 400);
          const propose = () =>
            new Request("http://hyakki.test/api/code/knowledge-propose", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                target: "decision.md",
                candidate: "# Note",
              }),
            });
          assert.equal((await handler(propose())).status, 403);
          const decide = () =>
            new Request("http://hyakki.test/api/code/knowledge-decide", {
              method: "POST",
              headers: { "content-type": "application/json" },
              body: JSON.stringify({
                threadId: "thread:one",
                id: "p1",
                action: "accept",
                version: "v1",
                idempotencyKey: "key1",
              }),
            });
          assert.equal((await handler(decide())).status, 403);
          scopes = new Set([AuthFilesystemReadScope, AuthFilesystemWriteScope]);
          assert.equal((await handler(propose())).status, 200);
          assert.deepEqual(lastOperation, {
            threadId: "thread:one",
            folder: undefined,
            operation: "knowledge-propose",
            query: "",
            proposal: { target: "decision.md", candidate: "# Note" },
          });
          assert.equal((await handler(decide())).status, 200);
          assert.deepEqual(lastOperation, {
            threadId: "thread:one",
            folder: undefined,
            operation: "knowledge-decide",
            query: "",
            decision: { id: "p1", action: "accept", version: "v1", idempotency_key: "key1" },
          });
          const mutation = new Request("http://hyakki.test/api/code/query", {
            method: "POST",
            headers: { "content-type": "application/json" },
            body: JSON.stringify({
              threadId: "thread:one",
              operation: "knowledge-decide",
              query: "",
            }),
          });
          assert.equal((await handler(mutation)).status, 400);
          assert.equal(calls, 15);
        }),
      ({ dispose }) => Effect.promise(() => dispose()),
    );
  }),
);
