import type { ProviderInstanceId, RunAttemptId, RunId, ThreadId } from "@hyakki/contracts";
import * as Context from "effect/Context";
import * as Digest from "effect/crypto/Digest";
import * as SecureRandom from "effect/crypto/SecureRandom";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as SynchronizedRef from "effect/SynchronizedRef";

export interface ProwlRunIdentity {
  readonly threadId: ThreadId;
  readonly runId?: RunId;
  readonly attemptId?: RunAttemptId;
  readonly providerInstanceId: ProviderInstanceId;
  readonly providerKind?: "pi" | "codex" | "claude" | "muse";
  readonly model?: string;
}

export class ProwlRunCapabilities extends Context.Service<
  ProwlRunCapabilities,
  {
    readonly issue: (identity: ProwlRunIdentity) => Effect.Effect<string>;
    readonly resolve: (
      token: string,
      threadId: ThreadId,
    ) => Effect.Effect<ProwlRunIdentity | undefined>;
    readonly revoke: (token: string) => Effect.Effect<void>;
  }
>()("hyakki/prowl/ProwlRunCapabilities") {}

export const layer = Layer.effect(
  ProwlRunCapabilities,
  Effect.gen(function* () {
    const random = yield* SecureRandom.SecureRandom;
    const digest = yield* Digest.Digest;
    const records = yield* SynchronizedRef.make(new Map<string, ProwlRunIdentity>());
    const hash = (token: string) =>
      digest.digest(Digest.sha256, new TextEncoder().encode(token)).pipe(
        Effect.map((bytes) => Buffer.from(bytes).toString("hex")),
        Effect.orDie,
      );
    return ProwlRunCapabilities.of({
      issue: Effect.fn("ProwlRunCapabilities.issue")(function* (identity) {
        const token = yield* random.randomBytes(32).pipe(
          Effect.map((bytes) => Buffer.from(bytes).toString("base64url")),
          Effect.orDie,
        );
        const key = yield* hash(token);
        yield* SynchronizedRef.update(records, (previous) => new Map(previous).set(key, identity));
        return token;
      }),
      resolve: Effect.fn("ProwlRunCapabilities.resolve")(function* (token, threadId) {
        if (token.length !== 43) return undefined;
        const key = yield* hash(token);
        const identity = (yield* SynchronizedRef.get(records)).get(key);
        return identity?.threadId === threadId ? identity : undefined;
      }),
      revoke: Effect.fn("ProwlRunCapabilities.revoke")(function* (token) {
        const key = yield* hash(token);
        yield* SynchronizedRef.update(records, (previous) => {
          const next = new Map(previous);
          next.delete(key);
          return next;
        });
      }),
    });
  }),
);

export const provideShared = Layer.provideMerge(layer);
