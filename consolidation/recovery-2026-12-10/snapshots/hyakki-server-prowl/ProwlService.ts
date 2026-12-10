import type { ThreadId } from "@hyakki/contracts";
import * as Context from "effect/Context";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Option from "effect/Option";
import * as Path from "effect/Path";
import * as Schema from "effect/Schema";

import * as ProwlWorkspace from "./ProwlWorkspace.ts";
import * as ProwlEngine from "./ProwlEngine.ts";
import * as ProwlSavings from "./ProwlSavings.ts";
import type { ProwlRunIdentity } from "./ProwlRunCapabilities.ts";

const isProwlRequestError = Schema.is(ProwlEngine.ProwlRequestError);

export class ProwlServiceError extends Schema.TaggedError<ProwlServiceError>()(
  "ProwlServiceError",
  {
    cause: Schema.Defect(),
  },
) {
  override get message(): string {
    return "Code intelligence is unavailable for this thread.";
  }
}

type EngineQuery = Parameters<ProwlEngine.ProwlEngine["Service"]["query"]>[0];
type EngineResult = Effect.Success<ReturnType<ProwlEngine.ProwlEngine["Service"]["query"]>>;
type Query = Omit<EngineQuery, "root"> & {
  readonly threadId: ThreadId;
  readonly attribution?: ProwlRunIdentity;
  readonly folder?: string | undefined;
};

export class ProwlService extends Context.Service<
  ProwlService,
  {
    readonly query: (
      input: Query,
    ) => Effect.Effect<EngineResult, ProwlServiceError | ProwlEngine.ProwlRequestError>;
  }
>()("hyakki/prowl/ProwlService") {}

export const make = Effect.gen(function* () {
  const workspace = yield* ProwlWorkspace.ProwlWorkspace;
  const path = yield* Path.Path;
  const engine = yield* ProwlEngine.ProwlEngine;
  const savings = yield* Effect.serviceOption(ProwlSavings.ProwlSavings);
  const query = Effect.fn("ProwlService.query")(function* (
    input: Query,
  ): Effect.fn.Return<EngineResult, ProwlServiceError | ProwlEngine.ProwlRequestError> {
    if (
      (input.reference_cursor !== undefined ||
        input.reference_generation !== undefined ||
        input.reference_offset !== undefined ||
        input.reference_limit !== undefined ||
        input.cargo_features !== undefined ||
        input.cargo_package_features !== undefined ||
        input.rust_cfg !== undefined) &&
      input.operation !== "references"
    )
      return yield* new ProwlEngine.ProwlRequestError({
        detail: "reference options are only available for references",
      });
    if (input.cargo_features !== undefined && input.cargo_package_features !== undefined)
      return yield* new ProwlEngine.ProwlRequestError({
        detail: "Cargo feature contexts cannot be combined",
      });
    if (
      input.reference_cursor !== undefined &&
      (input.reference_generation !== undefined || input.reference_offset !== undefined)
    )
      return yield* new ProwlEngine.ProwlRequestError({
        detail: "reference cursor cannot be combined with offset or generation",
      });
    if ((input.reference_offset ?? 0) > 0 && !input.reference_generation?.trim())
      return yield* new ProwlEngine.ProwlRequestError({
        detail:
          "reference continuation requires the generation returned by the previous page; restart at offset 0",
      });
    const { root, folders } = yield* workspace
      .resolve({
        threadId: input.threadId,
        includeFolders: input.operation === "folders" || input.folder !== undefined,
      })
      .pipe(Effect.mapError((error) => new ProwlServiceError({ cause: error.cause })));
    let selectedRoot = root;
    if (input.operation === "folders" || input.folder !== undefined) {
      if (input.operation === "folders") {
        return {
          result: folders,
          measurement: { queries: 0, answer_bytes: 0, baseline_bytes: 0 },
        };
      }
      const selector = input.folder!;
      const matches = folders.filter(
        (folder) =>
          folder.name === selector ||
          (path.isAbsolute(selector) && path.resolve(folder.path) === path.resolve(selector)),
      );
      if (matches.length !== 1)
        return yield* new ProwlEngine.ProwlRequestError({
          detail: "folder unavailable or ambiguous; use code folders to list available folders",
        });
      selectedRoot = matches[0]!.path;
    }
    const answer = yield* engine
      .query({
        root: selectedRoot,
        operation: input.operation,
        query: input.query,
        reference_cursor: input.reference_cursor,
        reference_generation: input.reference_generation,
        reference_offset: input.reference_offset,
        reference_limit: input.reference_limit,
        cargo_features: input.cargo_features,
        cargo_package_features: input.cargo_package_features,
        rust_cfg: input.rust_cfg,
        review: input.review,
        report: input.report,
        proposal: input.proposal,
        decision: input.decision,
      })
      .pipe(
        Effect.mapError((cause) =>
          isProwlRequestError(cause) ? cause : new ProwlServiceError({ cause }),
        ),
      );
    if (
      Option.isSome(savings) &&
      input.attribution !== undefined &&
      input.operation !== "status" &&
      !input.operation.startsWith("knowledge-")
    ) {
      yield* savings.value
        .record(answer.measurement, input.attribution)
        .pipe(
          Effect.catch((cause) =>
            Effect.logWarning("Could not record estimated code savings", { cause }),
          ),
        );
    }
    return answer;
  });
  return ProwlService.of({ query });
});

export const layer = Layer.effect(ProwlService, make).pipe(Layer.provide(ProwlWorkspace.layer));
