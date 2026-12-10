// @effect-diagnostics nodeBuiltinImport:off -- Nonblocking open keeps untrusted candidate files from blocking the CLI.
import * as NodeFS from "node:fs";
import * as NodeFSP from "node:fs/promises";

import {
  AuthFilesystemReadScope,
  AuthFilesystemWriteScope,
  CodeReferenceMaxOffset,
  CodeCargoPackageFeatures,
  CodeRustCfg,
  ThreadId,
  type CodeOperation,
} from "@hyakki/contracts";
import * as HostProcess from "@hyakki/shared/HostProcess";
import * as NetService from "@hyakki/shared/Net";
import * as NodeRuntime from "@effect/platform-node/NodeRuntime";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as Console from "effect/Console";
import * as ByteSize from "effect/ByteSize";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Layer from "effect/Layer";
import * as Option from "effect/Option";
import * as References from "effect/References";
import * as Schema from "effect/Schema";
import { Argument, Command, Flag, GlobalFlag } from "effect/cli";

import * as EnvironmentAuth from "../auth/EnvironmentAuth.ts";
import * as ServerConfig from "../config.ts";
import { readLiveServerRuntimeState } from "../serverRuntimeState.ts";
import { projectLocationFlags, resolveCliAuthConfig } from "./config.ts";
import * as RunningServer from "./runningServer.ts";
import { REVIEW_GUIDE } from "./reviewGuide.ts";
import { KNOWLEDGE_GUIDE } from "./knowledgeGuide.ts";
import { sandboxCode } from "./sandboxCode.ts";
import packageJson from "../../package.json" with { type: "json" };

const decodeThreadId = Schema.decodeEffect(ThreadId);
const encodeResult = Schema.encodeEffect(Schema.fromJsonString(Schema.Json));
const decodeResult = Schema.decodeUnknownEffect(Schema.Json);
const decodeCargoPackageFeatures = Schema.decodeEffect(
  Schema.fromJsonString(CodeCargoPackageFeatures),
);
const decodeRustCfg = Schema.decodeEffect(Schema.fromJsonString(CodeRustCfg));
const decodeReport = Schema.decodeEffect(Schema.fromJsonString(Schema.Json));

export class CodeCommandError extends Schema.TaggedError<CodeCommandError>()("CodeCommandError", {
  message: Schema.String,
}) {}

export const reviewResultIsComplete = (operation: string, result: unknown) =>
  operation !== "review-check" ||
  (typeof result === "object" &&
    result !== null &&
    !Array.isArray(result) &&
    "status" in result &&
    result.status === "complete");

const readBoundedCodeFile = (path: string, limit: number, message: string) =>
  Effect.tryPromise({
    try: async () => {
      const handle = await NodeFSP.open(
        path,
        NodeFS.constants.O_RDONLY | (NodeFS.constants.O_NONBLOCK ?? 0),
      );
      try {
        const info = await handle.stat();
        if (!info.isFile() || info.size > limit) throw new Error("invalid file");
        const data = Buffer.alloc(limit + 1);
        let length = 0;
        while (length < data.length) {
          const { bytesRead } = await handle.read(data, length, data.length - length, null);
          if (bytesRead === 0) break;
          length += bytesRead;
        }
        if (length > limit) throw new Error("invalid file");
        return data.subarray(0, length).toString("utf8");
      } finally {
        await handle.close();
      }
    },
    catch: () => new CodeCommandError({ message }),
  });

export const readKnowledgeCandidate = (path: string) =>
  readBoundedCodeFile(path, 48 * 1024, "Candidate must be a regular file no larger than 48 KiB.");

export const readReviewReport = (path: string) =>
  readBoundedCodeFile(
    path,
    16 * 1024 * 1024,
    "Review report must be a regular file no larger than 16 MiB.",
  );

const operation = (
  name:
    | CodeOperation
    | "review-check"
    | "review-cleanup"
    | "knowledge-propose"
    | "knowledge-decide",
  description: string,
) =>
  Command.make(name, {
    ...projectLocationFlags,
    thread: Flag.String("thread").pipe(
      Flag.withDescription("Thread ID; defaults to HYAKKI_THREAD_ID."),
      Flag.optional,
    ),
    folder: Flag.String("folder").pipe(
      Flag.withDescription("Tracked folder name or path; defaults to the project."),
      Flag.optional,
    ),
    cursor: Flag.String("cursor").pipe(
      Flag.withDescription(
        "Reference cursor from the previous page, when available (references only).",
      ),
      Flag.optional,
    ),
    generation: Flag.String("generation").pipe(
      Flag.withDescription("Reference generation from the previous page (references only)."),
      Flag.optional,
    ),
    offset: Flag.String("offset").pipe(
      Flag.withDescription("Reference result offset (references only)."),
      Flag.optional,
    ),
    limit: Flag.String("limit").pipe(
      Flag.withDescription("Maximum references per page, 1–200 (references only)."),
      Flag.optional,
    ),
    cargoPackageFeatures: Flag.String("cargo-package-features").pipe(
      Flag.withDescription(
        "JSON object mapping project-relative Cargo.toml paths to resolved enabled feature arrays (references only).",
      ),
      Flag.optional,
    ),
    cargoFeatures: Flag.String("cargo-features").pipe(
      Flag.withDescription(
        "Resolved enabled Cargo features, comma-separated; use an empty value for none (references only).",
      ),
      Flag.optional,
    ),
    rustCfg: Flag.String("rust-cfg").pipe(
      Flag.withDescription(
        "JSON array containing the complete non-feature rustc cfg for the selected build (references only).",
      ),
      Flag.optional,
    ),
    report: Flag.String("report").pipe(
      Flag.withDescription("Review report JSON file (for review-check)."),
      Flag.optional,
    ),
    file: Flag.String("file").pipe(
      Flag.withDescription("Candidate knowledge Markdown file."),
      Flag.optional,
    ),
    target: Flag.String("target").pipe(
      Flag.withDescription("Managed knowledge target path."),
      Flag.optional,
    ),
    action: Flag.String("action").pipe(
      Flag.withDescription("Proposal decision: accept or reject."),
      Flag.optional,
    ),
    version: Flag.String("version").pipe(
      Flag.withDescription("Reviewed proposal version."),
      Flag.optional,
    ),
    idempotencyKey: Flag.String("idempotency-key").pipe(
      Flag.withDescription("Unique key for this decision."),
      Flag.optional,
    ),
    commit: Flag.String("commit").pipe(
      Flag.withDescription("Commit to review (review-plan only)."),
      Flag.optional,
    ),
    base: Flag.String("base").pipe(
      Flag.withDescription("Base ref for a range review (review-plan only)."),
      Flag.optional,
    ),
    head: Flag.String("head").pipe(
      Flag.withDescription("Range head ref; defaults to HEAD."),
      Flag.optional,
    ),
    query: Argument.String("query").pipe(Argument.optional),
  }).pipe(
    Command.withDescription(description),
    Command.withHandler((flags) =>
      Effect.gen(function* () {
        const env = yield* HostProcess.Environment;
        const capabilityFile = env.HYAKKI_PROWL_RUN_CAPABILITY_FILE;
        const capability =
          capabilityFile === undefined
            ? undefined
            : yield* FileSystem.FileSystem.pipe(
                Effect.flatMap((fs) =>
                  fs
                    .stat(capabilityFile)
                    .pipe(
                      Effect.flatMap((info) =>
                        info.type === "File" && info.size <= ByteSize.bytes(43)
                          ? fs.readFileString(capabilityFile)
                          : Effect.succeed(""),
                      ),
                    ),
                ),
                Effect.map((value) => (/^[A-Za-z0-9_-]{43}$/.test(value) ? value : undefined)),
                Effect.orElseSucceed(() => undefined),
              );
        const id = Option.getOrUndefined(flags.thread) ?? env.HYAKKI_THREAD_ID;
        if (!id?.trim())
          return yield* new CodeCommandError({
            message: "Pass --thread or run inside a Hyakki thread.",
          });
        const threadId = yield* decodeThreadId(id.trim());
        const query = Option.getOrElse(flags.query, () => "");
        const cursor = Option.getOrUndefined(flags.cursor);
        const generation = Option.getOrUndefined(flags.generation);
        const offsetText = Option.getOrUndefined(flags.offset);
        const limitText = Option.getOrUndefined(flags.limit);
        const cargoFeaturesText = Option.getOrUndefined(flags.cargoFeatures);
        const cargoPackageFeaturesText = Option.getOrUndefined(flags.cargoPackageFeatures);
        const rustCfgText = Option.getOrUndefined(flags.rustCfg);
        const rustCfg = rustCfgText === undefined ? undefined : yield* decodeRustCfg(rustCfgText);
        if (cargoFeaturesText !== undefined && cargoPackageFeaturesText !== undefined)
          return yield* new CodeCommandError({
            message: "Use either --cargo-features or --cargo-package-features.",
          });
        const cargoPackageFeatures =
          cargoPackageFeaturesText === undefined
            ? undefined
            : yield* decodeCargoPackageFeatures(cargoPackageFeaturesText);
        if (
          (cursor !== undefined ||
            generation !== undefined ||
            offsetText !== undefined ||
            limitText !== undefined ||
            cargoFeaturesText !== undefined ||
            cargoPackageFeaturesText !== undefined ||
            rustCfgText !== undefined) &&
          name !== "references"
        )
          return yield* new CodeCommandError({
            message:
              "--cursor, --generation, --offset, --limit, --cargo-features, --cargo-package-features and --rust-cfg are only supported by references.",
          });
        const offset = offsetText === undefined ? undefined : Number(offsetText);
        const limit = limitText === undefined ? undefined : Number(limitText);
        if (cursor !== undefined && (generation !== undefined || offsetText !== undefined))
          return yield* new CodeCommandError({
            message: "Use --cursor without --offset or --generation.",
          });
        if (
          (offsetText !== undefined &&
            (!/^\d+$/.test(offsetText) ||
              !Number.isSafeInteger(offset) ||
              offset! > CodeReferenceMaxOffset)) ||
          (limitText !== undefined &&
            (!/^\d+$/.test(limitText) ||
              !Number.isSafeInteger(limit) ||
              limit! < 1 ||
              limit! > 200))
        )
          return yield* new CodeCommandError({
            message: `--offset must be 0–${CodeReferenceMaxOffset} and --limit must be 1–200.`,
          });
        if ((offset ?? 0) > 0 && !generation?.trim())
          return yield* new CodeCommandError({
            message:
              "Pass --generation from the previous references page, or restart at --offset 0.",
          });
        const commit = Option.getOrUndefined(flags.commit);
        const base = Option.getOrUndefined(flags.base);
        const head = Option.getOrUndefined(flags.head);
        const review = commit || base || head ? { commit, base, head } : undefined;
        if (review && (name !== "review-plan" || (commit && (base || head)) || (head && !base)))
          return yield* new CodeCommandError({
            message: "Use --commit or --base [--head] only with review-plan.",
          });
        let proposal: { target: string; candidate: string } | undefined;
        let decision:
          | { id: string; action: "accept" | "reject"; version: string; idempotencyKey: string }
          | undefined;
        if (name === "knowledge-propose") {
          const file = Option.getOrUndefined(flags.file);
          const target = Option.getOrUndefined(flags.target);
          if (!file || !target)
            return yield* new CodeCommandError({
              message: "Pass --file and --target to propose knowledge.",
            });
          proposal = { target, candidate: yield* readKnowledgeCandidate(file) };
        } else if (name === "knowledge-decide") {
          const action = Option.getOrUndefined(flags.action);
          const version = Option.getOrUndefined(flags.version);
          const idempotencyKey = Option.getOrUndefined(flags.idempotencyKey);
          if (
            !query.trim() ||
            (action !== "accept" && action !== "reject") ||
            !version ||
            !idempotencyKey
          )
            return yield* new CodeCommandError({
              message:
                "Pass a proposal ID, --action accept|reject, --version, and --idempotency-key.",
            });
          decision = { id: query, action, version, idempotencyKey };
        }
        let report: Schema.Json | undefined;
        if (name === "review-check") {
          const reportPath = Option.getOrUndefined(flags.report);
          if (!reportPath)
            return yield* new CodeCommandError({
              message: "Pass --report with a review report JSON file.",
            });
          report = yield* decodeReport(yield* readReviewReport(reportPath));
        } else if (Option.isSome(flags.report)) {
          return yield* new CodeCommandError({
            message: "--report is only supported by review-check.",
          });
        }
        if (
          name !== "overview" &&
          name !== "changed" &&
          name !== "wip" &&
          name !== "doctor" &&
          name !== "review-plan" &&
          name !== "review-cleanup" &&
          name !== "status" &&
          name !== "knowledge-list" &&
          name !== "knowledge-propose" &&
          name !== "knowledge-lint" &&
          name !== "knowledge-proposals" &&
          name !== "folders" &&
          !query.trim()
        ) {
          return yield* new CodeCommandError({
            message: `Provide a query for hyakki code ${name}.`,
          });
        }
        if (
          env.CODEX_SANDBOX_NETWORK_DISABLED === "1" ||
          env.HYAKKI_PROWL_SANDBOX_REQUIRED === "1"
        ) {
          const result = yield* Effect.tryPromise({
            try: (signal) =>
              sandboxCode(
                {
                  threadId,
                  operation: name,
                  query,
                  folder: Option.getOrUndefined(flags.folder),
                  reference_cursor: cursor,
                  reference_generation: generation,
                  reference_offset: offset,
                  reference_limit: limit,
                  cargo_package_features: cargoPackageFeatures,
                  rust_cfg: rustCfg,
                  proposal,
                  decision,
                  review,
                  report,
                  cargo_features:
                    cargoFeaturesText === undefined
                      ? undefined
                      : cargoFeaturesText
                          .split(",")
                          .map((feature) => feature.trim())
                          .filter(Boolean),
                },
                env,
                signal,
              ),
            catch: (cause) =>
              new CodeCommandError({
                message:
                  cause instanceof Error ? cause.message : "Sandboxed code intelligence failed.",
              }),
          });
          yield* Console.log(yield* encodeResult(yield* decodeResult(result)));
          if (!reviewResultIsComplete(name, result))
            return yield* new CodeCommandError({
              message: "Review validation did not complete; see the reported problems.",
            });
          return;
        }
        if (name === "review-cleanup")
          return yield* new CodeCommandError({
            message: "Sandbox review cleanup is available only inside a sandbox.",
          });
        const logLevel = yield* GlobalFlag.LogLevel;
        const config = yield* resolveCliAuthConfig(flags, logLevel, { quietLogs: true });
        const result = yield* Effect.gen(function* () {
          const runtime = yield* readLiveServerRuntimeState(config.serverRuntimeStatePath);
          if (Option.isNone(runtime))
            return yield* new CodeCommandError({
              message: "Start Hyakki before using code intelligence.",
            });
          const client = yield* RunningServer.serverClient(
            runtime.value.origin,
            proposal || decision
              ? [AuthFilesystemReadScope, AuthFilesystemWriteScope]
              : [AuthFilesystemReadScope],
          );
          if (proposal)
            return yield* client.code.knowledgePropose({
              headers: {},
              payload: { threadId, folder: Option.getOrUndefined(flags.folder), ...proposal },
            });
          if (decision)
            return yield* client.code.knowledgeDecide({
              headers: {},
              payload: { threadId, folder: Option.getOrUndefined(flags.folder), ...decision },
            });
          if (name === "knowledge-propose" || name === "knowledge-decide")
            return yield* new CodeCommandError({ message: "Knowledge request is incomplete." });
          if (name === "review-check")
            return yield* client.code.reviewCheck({
              headers: {},
              payload: {
                threadId,
                reviewId: query,
                report: report!,
                folder: Option.getOrUndefined(flags.folder),
              },
            });
          return yield* client.code.query({
            headers: capability === undefined ? {} : { "hyakki-prowl-run-token": capability },
            payload: {
              threadId,
              operation: name,
              query,
              reference_cursor: cursor,
              reference_generation: generation,
              reference_offset: offset,
              reference_limit: limit,
              cargo_package_features: cargoPackageFeatures,
              rust_cfg: rustCfg,
              cargo_features:
                cargoFeaturesText === undefined
                  ? undefined
                  : cargoFeaturesText
                      .split(",")
                      .map((feature) => feature.trim())
                      .filter(Boolean),
              folder: Option.getOrUndefined(flags.folder),
              review,
            },
          });
        }).pipe(
          Effect.catchTags({
            EnvironmentCodeRequestError: (error) =>
              Effect.fail(new CodeCommandError({ message: error.detail })),
          }),
          Effect.scoped,
          Effect.provide(
            EnvironmentAuth.layerRuntime.pipe(
              Layer.provide(ServerConfig.layer(config)),
              Layer.provide(Layer.succeed(References.MinimumLogLevel, "Error")),
            ),
          ),
        );
        yield* Console.log(yield* encodeResult(result.result));
        if (!reviewResultIsComplete(name, result.result))
          return yield* new CodeCommandError({
            message: "Review validation did not complete; see the reported problems.",
          });
      }),
    ),
  );

export const codeCommand = Command.make("code").pipe(
  Command.withDescription("Search and inspect code in a Hyakki thread's project."),
  Command.withSubcommands([
    operation("folders", "List folders available to this thread."),
    operation("search", "Search code by meaning."),
    operation("find", "Find a symbol."),
    operation("definition", "Show a symbol definition."),
    operation("references", "Find symbol references."),
    operation("outline", "Show a file's structure."),
    operation("callers", "Find files that depend on a file."),
    operation("callees", "Find a file's dependencies."),
    operation("impact", "Summarize a file's change impact."),
    operation("changed", "Summarize the impact of current workspace changes."),
    operation("wip", "Inspect uncommitted work, unfinished markers, and impact."),
    operation("doctor", "Diagnose indexed project health."),
    operation("entrypoints", "Find entrypoints that reach a file."),
    operation("tests", "Find tests related to a file."),
    operation("knowledge-list", "List accepted project knowledge."),
    operation("knowledge-lint", "Check accepted knowledge and its source anchors."),
    operation("knowledge-proposals", "List knowledge proposals."),
    operation("knowledge-proposal-show", "Inspect a knowledge proposal's diff and version."),
    operation("knowledge-propose", "Propose managed knowledge from a Markdown file."),
    operation("knowledge-decide", "Accept or reject a reviewed knowledge proposal."),
    operation("knowledge-show", "Read an accepted knowledge document."),
    Command.make("knowledge-guide", {
      ...projectLocationFlags,
      thread: Flag.String("thread").pipe(Flag.optional),
    }).pipe(
      Command.withDescription("Read the durable knowledge workflow."),
      Command.withHandler(() => Console.log(KNOWLEDGE_GUIDE)),
    ),
    operation("context", "Build a compact code context packet."),
    Command.make("review-guide", {
      ...projectLocationFlags,
      thread: Flag.String("thread").pipe(Flag.optional),
    }).pipe(
      Command.withDescription("Read the structured workspace review workflow."),
      Command.withHandler(() => Console.log(REVIEW_GUIDE)),
    ),
    operation("review-plan", "Plan a structured review of the current workspace changes."),
    operation("review-unit", "Read one bounded review unit by review-id/unit-id."),
    operation("review-check", "Validate a review report against its plan."),
    operation("review-cleanup", "Clear this sandbox's temporary review state."),
    operation("overview", "Show a repository overview."),
    operation("status", "Show indexing status."),
  ]),
);

export function runCodeCliFastPath() {
  Command.run(Command.make("hyakki").pipe(Command.withSubcommands([codeCommand])), {
    version: packageJson.version,
  }).pipe(
    Effect.scoped,
    Effect.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer, NetService.layer)),
    NodeRuntime.runMain,
  );
}
