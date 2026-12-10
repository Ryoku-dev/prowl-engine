import { assert, it } from "@effect/vitest";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Digest from "effect/crypto/Digest";

import * as ProwlEngine from "./ProwlEngine.ts";
import * as ProwlWorker from "./ProwlWorker.ts";
import * as ProwlBinary from "./ProwlBinary.ts";

it.effect("reports how to start a missing development engine", () =>
  Effect.gen(function* () {
    const service = yield* ProwlEngine.make("/state").pipe(
      Effect.provide(ProwlWorker.layer),
      Effect.provideService(ProwlBinary.ProwlBinary, {
        resolve: Effect.fail(new ProwlBinary.ProwlBinaryNotFound({ development: true })),
      }),
    );
    const error = yield* Effect.flip(
      service.query({ root: "/repo", operation: "find", query: "x" }),
    );
    assert.instanceOf(error, ProwlEngine.ProwlRequestError);
    assert.include((error as ProwlEngine.ProwlRequestError).detail, "vp run dev");
  }).pipe(Effect.scoped, Effect.provide(Layer.merge(Digest.layerWebCrypto, NodeServices.layer))),
);

it.effect("runs only the configured engine and uses separate state for each worktree", () =>
  Effect.gen(function* () {
    const requests: Array<{
      state: string;
      reference_offset?: number;
      reference_limit?: number;
      reference_generation?: string;
      reference_cursor?: string;
      cargo_features?: string[];
      cargo_package_features?: Record<string, string[]>;
      rust_cfg?: string[];
    }> = [];
    const worker = ProwlWorker.ProwlWorker.of({
      request: (input) => {
        const request = JSON.parse(input) as {
          state: string;
          reference_offset?: number;
          reference_limit?: number;
          reference_generation?: string;
          reference_cursor?: string;
          cargo_features?: string[];
          cargo_package_features?: Record<string, string[]>;
          rust_cfg?: string[];
        };
        requests.push(request);
        return Effect.succeed(
          JSON.stringify({
            result: [{ name: "Lantern" }],
            measurement: { queries: 1, answer_bytes: 10, baseline_bytes: 100 },
          }),
        );
      },
    });
    const service = yield* ProwlEngine.make("/state").pipe(
      Effect.provideService(ProwlWorker.ProwlWorker, worker),
    );
    const first = yield* service.query({ root: "/repo", operation: "find", query: "Lantern" });
    yield* service.query({ root: "/repo-worktree", operation: "find", query: "Lantern" });
    yield* service.query({
      root: "/repo",
      operation: "references",
      query: "Lantern",
      reference_offset: 40,
      reference_limit: 20,
      cargo_features: [],
      reference_generation: "generation-1",
    });
    assert.equal(requests[2]?.reference_offset, 40);
    assert.equal(requests[2]?.reference_limit, 20);
    assert.equal(requests[2]?.reference_generation, "generation-1");
    yield* service.query({
      root: "/repo",
      operation: "references",
      query: "Lantern",
      reference_cursor: "cursor-1",
      reference_limit: 20,
    });
    assert.equal(requests[3]?.reference_cursor, "cursor-1");
    yield* service.query({
      root: "/repo",
      operation: "references",
      query: "Lantern",
      cargo_package_features: { "lib/Cargo.toml": ["extra"] },
      rust_cfg: ["unix", 'target_os="linux"'],
    });
    assert.deepEqual(requests[4]?.cargo_package_features, { "lib/Cargo.toml": ["extra"] });
    assert.deepEqual(requests[4]?.rust_cfg, ["unix", 'target_os="linux"']);
    assert.deepEqual(requests[2]?.cargo_features, []);
    assert.deepEqual(first.result, [{ name: "Lantern" }]);
    assert.equal(first.measurement.baseline_bytes, 100);
    assert.notEqual(requests[0]?.state, requests[1]?.state);
  }).pipe(Effect.provide(Layer.merge(Digest.layerWebCrypto, NodeServices.layer))),
);

it.effect("preserves actionable worker errors and hides unexpected internal details", () =>
  Effect.gen(function* () {
    let response = "invalid reference cursor";
    const worker = ProwlWorker.ProwlWorker.of({
      request: () => Effect.succeed(JSON.stringify({ error: response, measurement: {} })),
    });
    const service = yield* ProwlEngine.make("/state").pipe(
      Effect.provideService(ProwlWorker.ProwlWorker, worker),
    );
    const known = yield* Effect.flip(
      service.query({ root: "/repo", operation: "references", query: "x" }),
    );
    assert.instanceOf(known, ProwlEngine.ProwlRequestError);
    assert.equal((known as ProwlEngine.ProwlRequestError).detail, response);
    response = "a target and a candidate of at most 48 KiB are required";
    const oversizedKnowledge = yield* Effect.flip(
      service.query({ root: "/repo", operation: "knowledge-propose", query: "" }),
    );
    assert.instanceOf(oversizedKnowledge, ProwlEngine.ProwlRequestError);
    assert.equal((oversizedKnowledge as ProwlEngine.ProwlRequestError).detail, response);
    response = "managed proposal decision required";
    const externalDecision = yield* Effect.flip(
      service.query({ root: "/repo", operation: "knowledge-decide", query: "" }),
    );
    assert.instanceOf(externalDecision, ProwlEngine.ProwlRequestError);
    assert.equal((externalDecision as ProwlEngine.ProwlRequestError).detail, response);
    for (const conflict of [
      "invalid proposal decision request",
      "proposal version conflict",
      "idempotency key conflict",
      "proposal decision is in progress",
    ]) {
      response = conflict;
      const decisionError = yield* Effect.flip(
        service.query({ root: "/repo", operation: "knowledge-decide", query: "" }),
      );
      assert.instanceOf(decisionError, ProwlEngine.ProwlRequestError);
      assert.equal((decisionError as ProwlEngine.ProwlRequestError).detail, conflict);
    }
    response = 'no symbol named "missing" (try prowl find)';
    const missingSymbol = yield* Effect.flip(
      service.query({ root: "/repo", operation: "definition", query: "missing" }),
    );
    assert.instanceOf(missingSymbol, ProwlEngine.ProwlRequestError);
    assert.equal(
      (missingSymbol as ProwlEngine.ProwlRequestError).detail,
      "Symbol not found; try code find.",
    );
    response = "file not indexed: missing.ts";
    const missingFile = yield* Effect.flip(
      service.query({ root: "/repo", operation: "outline", query: "missing.ts" }),
    );
    assert.instanceOf(missingFile, ProwlEngine.ProwlRequestError);
    assert.equal((missingFile as ProwlEngine.ProwlRequestError).detail, "File not indexed.");
    response = "private internal path /secret";
    const unknown = yield* Effect.flip(
      service.query({ root: "/repo", operation: "find", query: "x" }),
    );
    assert.instanceOf(unknown, ProwlEngine.ProwlEngineError);
  }).pipe(Effect.provide(Layer.merge(Digest.layerWebCrypto, NodeServices.layer))),
);

it.effect("reports incomplete indexing without exposing an inaccessible path", () =>
  Effect.gen(function* () {
    const worker = ProwlWorker.ProwlWorker.of({
      request: () =>
        Effect.succeed(JSON.stringify({ error: "access denied", error_code: "access_denied" })),
    });
    const service = yield* ProwlEngine.make("/state").pipe(
      Effect.provideService(ProwlWorker.ProwlWorker, worker),
    );
    const error = yield* Effect.flip(
      service.query({ root: "/repo", operation: "find", query: "x" }),
    );
    assert.instanceOf(error, ProwlEngine.ProwlRequestError);
    assert.equal(
      (error as ProwlEngine.ProwlRequestError).detail,
      "Code intelligence could not read required files because access was denied. No results were returned.",
    );
  }).pipe(Effect.provide(Layer.merge(Digest.layerWebCrypto, NodeServices.layer))),
);
