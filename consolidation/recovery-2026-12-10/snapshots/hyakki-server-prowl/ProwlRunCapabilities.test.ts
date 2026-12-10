import { ProviderInstanceId, RunAttemptId, RunId, ThreadId } from "@hyakki/contracts";
import { assert, it } from "@effect/vitest";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as ProwlRunCapabilities from "./ProwlRunCapabilities.ts";

it.effect("binds an unguessable capability to its issuing run and thread and revokes it", () =>
  Effect.gen(function* () {
    const capabilities = yield* ProwlRunCapabilities.ProwlRunCapabilities;
    const identity = {
      threadId: ThreadId.make("thread:one"),
      runId: RunId.make("run:one"),
      attemptId: RunAttemptId.make("attempt:one"),
      providerInstanceId: ProviderInstanceId.make("pi"),
      model: "model-one",
    };
    const token = yield* capabilities.issue(identity);
    const second = yield* capabilities.issue(identity);
    assert.notEqual(token, second);
    assert.deepEqual(yield* capabilities.resolve(token, identity.threadId), identity);
    assert.isUndefined(yield* capabilities.resolve(token, ThreadId.make("thread:other")));
    assert.isUndefined(yield* capabilities.resolve("not-a-token", identity.threadId));
    yield* capabilities.revoke(token);
    assert.isUndefined(yield* capabilities.resolve(token, identity.threadId));
    assert.deepEqual(yield* capabilities.resolve(second, identity.threadId), identity);
  }).pipe(
    Effect.provide(
      ProwlRunCapabilities.layer.pipe(
        Layer.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer)),
      ),
    ),
  ),
);

it.effect("isolates provider-only capabilities for different Codex threads", () =>
  Effect.gen(function* () {
    const capabilities = yield* ProwlRunCapabilities.ProwlRunCapabilities;
    const first = {
      threadId: ThreadId.make("thread:first"),
      providerInstanceId: ProviderInstanceId.make("codex-a"),
      providerKind: "codex" as const,
    };
    const second = {
      threadId: ThreadId.make("thread:second"),
      providerInstanceId: ProviderInstanceId.make("codex-b"),
      providerKind: "codex" as const,
    };
    const a = yield* capabilities.issue(first);
    const b = yield* capabilities.issue(second);
    assert.deepEqual(yield* capabilities.resolve(a, first.threadId), first);
    assert.isUndefined(yield* capabilities.resolve(a, second.threadId));
    assert.deepEqual(yield* capabilities.resolve(b, second.threadId), second);
    yield* capabilities.revoke(a);
    assert.isUndefined(yield* capabilities.resolve(a, first.threadId));
    assert.deepEqual(yield* capabilities.resolve(b, second.threadId), second);
  }).pipe(
    Effect.provide(
      ProwlRunCapabilities.layer.pipe(
        Layer.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer)),
      ),
    ),
  ),
);
