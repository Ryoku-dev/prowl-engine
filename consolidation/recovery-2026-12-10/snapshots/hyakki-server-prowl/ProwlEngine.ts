import * as Context from "effect/Context";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Path from "effect/Path";
import * as Schema from "effect/Schema";
import * as Digest from "effect/crypto/Digest";
import * as Hex from "effect/encoding/Hex";
import { NonNegativeInt, type CodeOperation } from "@hyakki/contracts";

import * as ServerConfig from "../config.ts";
import * as ProwlBinary from "./ProwlBinary.ts";
import * as ProwlWorker from "./ProwlWorker.ts";

const SuccessResponse = Schema.Struct({
  result: Schema.Json,
  measurement: Schema.Struct({
    queries: NonNegativeInt,
    answer_bytes: NonNegativeInt,
    baseline_bytes: NonNegativeInt,
  }),
});
const Response = Schema.Union([
  SuccessResponse,
  Schema.Struct({ error: Schema.String, error_code: Schema.optional(Schema.String) }),
]);

const actionableErrors = new Set([
  "invalid reference cursor",
  "invalid reference cursor phase",
  "reference cursor is not valid for this query; restart at offset 0",
  "reference continuation requires the generation returned by the previous page; restart at offset 0",
  "reference cursor cannot be combined with offset or generation",
  "cargo feature contexts cannot be combined",
  "knowledge document not found",
  "knowledge document is ambiguous; use its source-qualified ID",
  "knowledge proposal not found",
  "a target and a candidate of at most 48 KiB are required",
  "managed proposal decision required",
  "invalid proposal decision request",
  "proposal version conflict",
  "idempotency key conflict",
  "proposal decision is in progress",
  "review unit requires review-id/unit-id",
  "review report must be between 1 byte and 16 MiB",
  "review report must be a JSON object",
  "review report must contain one JSON object",
]);

export class ProwlRequestError extends Schema.TaggedError<ProwlRequestError>()(
  "ProwlRequestError",
  { detail: Schema.String },
) {}

const isProwlRequestError = Schema.is(ProwlRequestError);
const isBinaryNotFound = Schema.is(ProwlBinary.ProwlBinaryNotFound);
const encodeRequest = Schema.encodeEffect(Schema.fromJsonString(Schema.Unknown));
const decodeResponse = Schema.decodeEffect(Schema.fromJsonString(Response));

export class ProwlEngineError extends Schema.TaggedError<ProwlEngineError>()("ProwlEngineError", {
  cause: Schema.Defect(),
}) {
  override get message(): string {
    return "The code intelligence engine could not complete the request.";
  }
}

export class ProwlEngine extends Context.Service<
  ProwlEngine,
  {
    readonly query: (input: {
      readonly root: string;
      readonly operation: CodeOperation | "review-check" | "knowledge-propose" | "knowledge-decide";
      readonly query: string;
      readonly reference_cursor?: string | undefined;
      readonly reference_generation?: string | undefined;
      readonly reference_offset?: number | undefined;
      readonly reference_limit?: number | undefined;
      readonly cargo_features?: readonly string[] | undefined;
      readonly cargo_package_features?: Readonly<Record<string, readonly string[]>> | undefined;
      readonly rust_cfg?: readonly string[] | undefined;
      readonly review?:
        | {
            readonly commit?: string | undefined;
            readonly base?: string | undefined;
            readonly head?: string | undefined;
          }
        | undefined;
      readonly report?: Schema.Json | undefined;
      readonly proposal?: { readonly target: string; readonly candidate: string } | undefined;
      readonly decision?:
        | {
            readonly id: string;
            readonly action: "accept" | "reject";
            readonly version: string;
            readonly idempotency_key: string;
          }
        | undefined;
    }) => Effect.Effect<typeof SuccessResponse.Type, ProwlEngineError | ProwlRequestError>;
  }
>()("hyakki/prowl/ProwlEngine") {}

export const make = Effect.fn("ProwlEngine.make")(function* (stateRoot: string) {
  const worker = yield* ProwlWorker.ProwlWorker;
  const path = yield* Path.Path;
  const digest = yield* Digest.Digest;
  const query = Effect.fn("ProwlEngine.query")(
    function* (input: Parameters<ProwlEngine["Service"]["query"]>[0]) {
      const root = path.resolve(input.root);
      const key = yield* digest
        .digest(Digest.sha256, new TextEncoder().encode(root))
        .pipe(Effect.map(Hex.encode));
      const stdin = yield* encodeRequest({
        ...input,
        root,
        state: path.join(stateRoot, key),
      });
      const maxResponseBytes =
        input.operation === "review-plan"
          ? 256 * 1024 * 1024
          : input.operation === "review-unit"
            ? 48 * 1024 * 1024
            : input.operation === "wip" || input.operation === "doctor"
              ? 16 * 1024 * 1024
              : undefined;
      const output = yield* worker.request(stdin, maxResponseBytes);
      const response = yield* decodeResponse(output);
      if ("error" in response) {
        if (response.error_code === "access_denied")
          return yield* new ProwlRequestError({
            detail:
              "Code intelligence could not read required files because access was denied. No results were returned.",
          });
        if (
          input.operation === "definition" &&
          (response.error.startsWith("no symbol named ") ||
            /^no symbol with id -?\d+$/.test(response.error))
        )
          return yield* new ProwlRequestError({ detail: "Symbol not found; try code find." });
        if (input.operation === "outline" && response.error.startsWith("file not indexed: "))
          return yield* new ProwlRequestError({ detail: "File not indexed." });
        if (actionableErrors.has(response.error))
          return yield* new ProwlRequestError({ detail: response.error });
        return yield* new ProwlEngineError({ cause: response.error });
      }
      return response;
    },
    Effect.mapError((cause) => {
      if (isProwlRequestError(cause)) return cause;
      if (isBinaryNotFound(cause)) return new ProwlRequestError({ detail: cause.message });
      return new ProwlEngineError({ cause });
    }),
  );
  return ProwlEngine.of({ query });
});

const layer = (stateRoot: string) => Layer.effect(ProwlEngine, make(stateRoot));

export const layerLive = Layer.unwrap(
  Effect.gen(function* () {
    const config = yield* ServerConfig.ServerConfig;
    const path = yield* Path.Path;
    return layer(path.join(config.stateDir, "prowl"));
  }),
).pipe(Layer.provide(ProwlWorker.layer.pipe(Layer.provide(ProwlBinary.layerLive))));
