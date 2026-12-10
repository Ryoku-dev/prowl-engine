import {
  AuthFilesystemReadScope,
  AuthFilesystemWriteScope,
  EnvironmentCodeReportBodyLimit,
  EnvironmentCodeRequestError,
  EnvironmentHttpApi,
} from "@hyakki/contracts";
import * as ByteSize from "effect/ByteSize";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Schema from "effect/Schema";
import * as HttpServerRequest from "effect/http/HttpServerRequest";
import * as HttpApiBuilder from "effect/http-api/HttpApiBuilder";

import {
  annotateEnvironmentRequest,
  failEnvironmentInternal,
  failEnvironmentInvalidRequest,
  requireEnvironmentScope,
} from "../auth/http.ts";
import * as ProwlService from "./ProwlService.ts";
import * as ProwlRunCapabilities from "./ProwlRunCapabilities.ts";
import * as Option from "effect/Option";

const reportLimit = 16 * 1024 * 1024;
const encodeReport = Schema.encodeEffect(Schema.fromJsonString(Schema.Json));
const bodyLimit = Layer.succeed(EnvironmentCodeReportBodyLimit, (effect) =>
  effect.pipe(
    Effect.provideService(HttpServerRequest.MaxBodySize, ByteSize.bytes(reportLimit + 65536)),
  ),
);

export const layer = HttpApiBuilder.group(
  EnvironmentHttpApi,
  "code",
  Effect.fnUntraced(function* (handlers) {
    const prowl = yield* ProwlService.ProwlService;
    const capabilities = yield* Effect.serviceOption(ProwlRunCapabilities.ProwlRunCapabilities);
    return handlers
      .handle(
        "query",
        Effect.fn("environment.code.query")(function* (args) {
          yield* annotateEnvironmentRequest(args.endpoint.name);
          yield* requireEnvironmentScope(AuthFilesystemReadScope);
          if (args.payload.review !== undefined && args.payload.operation !== "review-plan")
            return yield* failEnvironmentInvalidRequest("invalid_command");
          if (
            (args.payload.reference_cursor !== undefined ||
              args.payload.reference_generation !== undefined ||
              args.payload.reference_offset !== undefined ||
              args.payload.reference_limit !== undefined ||
              args.payload.cargo_features !== undefined ||
              args.payload.cargo_package_features !== undefined ||
              args.payload.rust_cfg !== undefined) &&
            args.payload.operation !== "references"
          )
            return yield* new EnvironmentCodeRequestError({
              detail: "reference options are only available for references",
            });
          if (
            args.payload.cargo_features !== undefined &&
            args.payload.cargo_package_features !== undefined
          )
            return yield* new EnvironmentCodeRequestError({
              detail: "Cargo feature contexts cannot be combined",
            });
          if (
            args.payload.reference_cursor !== undefined &&
            (args.payload.reference_offset !== undefined ||
              args.payload.reference_generation !== undefined)
          )
            return yield* new EnvironmentCodeRequestError({
              detail: "reference cursor cannot be combined with offset or generation",
            });
          if (
            (args.payload.reference_offset ?? 0) > 0 &&
            !args.payload.reference_generation?.trim()
          )
            return yield* new EnvironmentCodeRequestError({
              detail:
                "reference continuation requires the generation returned by the previous page; restart at offset 0",
            });
          const token = args.headers["hyakki-prowl-run-token"];
          const identity =
            token === undefined || Option.isNone(capabilities)
              ? undefined
              : yield* capabilities.value.resolve(token, args.payload.threadId);
          const answer = yield* prowl
            .query({
              ...args.payload,
              ...(identity === undefined ? {} : { attribution: identity }),
            })
            .pipe(
              Effect.catchTags({
                ProwlRequestError: (cause) =>
                  Effect.fail(new EnvironmentCodeRequestError({ detail: cause.detail })),
                ProwlServiceError: (cause) => failEnvironmentInternal("internal_error", cause),
              }),
            );
          return { result: answer.result };
        }),
      )
      .handle(
        "knowledgePropose",
        Effect.fn("environment.code.knowledgePropose")(function* (args) {
          yield* annotateEnvironmentRequest(args.endpoint.name);
          yield* requireEnvironmentScope(AuthFilesystemReadScope);
          yield* requireEnvironmentScope(AuthFilesystemWriteScope);
          const answer = yield* prowl
            .query({
              threadId: args.payload.threadId,
              folder: args.payload.folder,
              operation: "knowledge-propose",
              query: "",
              proposal: { target: args.payload.target, candidate: args.payload.candidate },
            })
            .pipe(
              Effect.catchTags({
                ProwlRequestError: (cause) =>
                  Effect.fail(new EnvironmentCodeRequestError({ detail: cause.detail })),
                ProwlServiceError: (cause) => failEnvironmentInternal("internal_error", cause),
              }),
            );
          return { result: answer.result };
        }),
      )
      .handle(
        "knowledgeDecide",
        Effect.fn("environment.code.knowledgeDecide")(function* (args) {
          yield* annotateEnvironmentRequest(args.endpoint.name);
          yield* requireEnvironmentScope(AuthFilesystemReadScope);
          yield* requireEnvironmentScope(AuthFilesystemWriteScope);
          const answer = yield* prowl
            .query({
              threadId: args.payload.threadId,
              folder: args.payload.folder,
              operation: "knowledge-decide",
              query: "",
              decision: {
                id: args.payload.id,
                action: args.payload.action,
                version: args.payload.version,
                idempotency_key: args.payload.idempotencyKey,
              },
            })
            .pipe(
              Effect.catchTags({
                ProwlRequestError: (cause) =>
                  Effect.fail(new EnvironmentCodeRequestError({ detail: cause.detail })),
                ProwlServiceError: (cause) => failEnvironmentInternal("internal_error", cause),
              }),
            );
          return { result: answer.result };
        }),
      )
      .handle(
        "reviewCheck",
        Effect.fn("environment.code.reviewCheck")(function* (args) {
          yield* annotateEnvironmentRequest(args.endpoint.name);
          yield* requireEnvironmentScope(AuthFilesystemReadScope);
          const encodedReport = yield* encodeReport(args.payload.report).pipe(
            Effect.catch((cause) => failEnvironmentInternal("internal_error", cause)),
          );
          if (new TextEncoder().encode(encodedReport).byteLength > reportLimit)
            return yield* failEnvironmentInvalidRequest("invalid_command");
          const answer = yield* prowl
            .query({
              threadId: args.payload.threadId,
              operation: "review-check",
              query: args.payload.reviewId,
              report: args.payload.report,
              folder: args.payload.folder,
            })
            .pipe(
              Effect.catchTags({
                ProwlRequestError: (cause) =>
                  Effect.fail(new EnvironmentCodeRequestError({ detail: cause.detail })),
                ProwlServiceError: (cause) => failEnvironmentInternal("internal_error", cause),
              }),
            );
          return { result: answer.result };
        }),
      );
  }),
).pipe(Layer.provide(bodyLimit));
