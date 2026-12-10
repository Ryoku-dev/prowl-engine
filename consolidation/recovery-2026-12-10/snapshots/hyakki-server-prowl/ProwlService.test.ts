import { ProviderInstanceId, ThreadId } from "@hyakki/contracts";
import { assert, it } from "@effect/vitest";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Schema from "effect/Schema";
import * as NodeServices from "@effect/platform-node/NodeServices";

import * as ThreadManagement from "../orchestration-v2/ThreadManagementService.ts";
import * as ProjectStore from "../orchestration-v2/ProjectStore.ts";
import * as WorkspaceFolders from "../workspace/WorkspaceFolders.ts";
import * as ServerSettings from "../serverSettings.ts";
import { liveThreadShell } from "../mcp/McpToolAccess.testkit.ts";
import * as ProwlEngine from "./ProwlEngine.ts";
import * as ProwlService from "./ProwlService.ts";
import * as ProwlSavings from "./ProwlSavings.ts";
import * as ProwlWorkspace from "./ProwlWorkspace.ts";

const isProwlRequestError = Schema.is(ProwlEngine.ProwlRequestError);

it.effect("searches the caller's worktree instead of the project root", () =>
  Effect.gen(function* () {
    const threadId = ThreadId.make("thread:prowl-test");
    let root = "";
    let features: readonly string[] | undefined;
    let packageFeatures: Readonly<Record<string, readonly string[]>> | undefined;
    let rustCfg: readonly string[] | undefined;
    let folderReads = 0;
    let projectDeletedAt: string | null = null;
    let pagination: {
      offset?: number | undefined;
      limit?: number | undefined;
      generation?: string | undefined;
    } = {};
    const saved: Array<{ readonly answer_bytes: number; readonly baseline_bytes: number }> = [];
    const service = yield* ProwlService.make.pipe(
      Effect.provide(
        ProwlWorkspace.layer.pipe(
          Layer.provideMerge(
            Layer.mergeAll(
              Layer.mock(ThreadManagement.ThreadManagementService)({
                getThreadShell: () =>
                  Effect.succeed({ ...liveThreadShell(threadId), worktreePath: "/repo-worktree" }),
              }),
              Layer.mock(ProjectStore.ProjectStoreV2)({
                get: (id) =>
                  Effect.succeedSome({
                    projectId: id,
                    title: "Project",
                    workspaceRoot: "/repo",
                    defaultModelSelection: null,
                    defaultThreadEnvMode: null,
                    hasCustomTitle: false,
                    autoPull: false,
                    faviconPath: null,
                    projectIcon: null,
                    scripts: [],
                    trackedFolders: [],
                    pinnedAt: null,
                    archivedAt: null,
                    createdAt: "2026-01-01T00:00:00.000Z",
                    updatedAt: "2026-01-01T00:00:00.000Z",
                    deletedAt: projectDeletedAt,
                  }),
              }),
              Layer.mock(WorkspaceFolders.WorkspaceFolders)({
                forThread: () =>
                  Effect.sync(() => {
                    folderReads += 1;
                    return {
                      folders: [
                        { name: "library", path: "/library-worktree", isGitRepository: true },
                      ],
                      extraRoots: ["/library-worktree"],
                    };
                  }),
              }),
              NodeServices.layer,
              ServerSettings.layerTest(),
              Layer.succeed(ProwlEngine.ProwlEngine, {
                query: (input) => {
                  if (input.query === "bad-cursor")
                    return Effect.fail(
                      new ProwlEngine.ProwlRequestError({ detail: "invalid reference cursor" }),
                    );
                  root = input.root;
                  features = input.cargo_features;
                  packageFeatures = input.cargo_package_features;
                  rustCfg = input.rust_cfg;
                  pagination = {
                    offset: input.reference_offset,
                    limit: input.reference_limit,
                    generation: input.reference_generation,
                  };
                  return Effect.succeed({
                    result: [{ name: "Lantern" }],
                    measurement: { queries: 1, answer_bytes: 10, baseline_bytes: 100 },
                  });
                },
              }),
              Layer.succeed(ProwlSavings.ProwlSavings, {
                record: (measurement) =>
                  Effect.sync(() => {
                    saved.push(measurement);
                  }),
                read: () => Effect.succeed([]),
              }),
            ),
          ),
        ),
      ),
    );
    const invalidCursor = yield* Effect.flip(
      service.query({ threadId, operation: "references", query: "bad-cursor" }),
    );
    assert.instanceOf(invalidCursor, ProwlEngine.ProwlRequestError);
    assert.equal(saved.length, 0);
    const result = yield* service.query({ threadId, operation: "find", query: "Lantern" });
    assert.equal(root, "/repo-worktree");
    assert.deepEqual(result.result, [{ name: "Lantern" }]);
    assert.equal(saved.length, 0);
    yield* service.query({
      threadId,
      operation: "find",
      query: "Lantern",
      attribution: { threadId, providerInstanceId: ProviderInstanceId.make("pi") },
    });
    assert.equal(saved.length, 1);
    assert.equal(folderReads, 0);
    yield* service.query({
      threadId,
      operation: "references",
      query: "Lantern",
      reference_offset: 40,
      reference_limit: 20,
      reference_generation: "generation-1",
      cargo_features: ["extra"],
    });
    assert.deepEqual(pagination, { offset: 40, limit: 20, generation: "generation-1" });
    assert.deepEqual(features, ["extra"]);
    yield* service.query({
      threadId,
      operation: "references",
      query: "Lantern",
      cargo_package_features: { "lib/Cargo.toml": ["extra"] },
      rust_cfg: ["unix", 'target_os="linux"'],
    });
    assert.deepEqual(packageFeatures, { "lib/Cargo.toml": ["extra"] });
    assert.deepEqual(rustCfg, ["unix", 'target_os="linux"']);
    const conflictingFeatures = yield* Effect.flip(
      service.query({
        threadId,
        operation: "references",
        query: "Lantern",
        cargo_features: [],
        cargo_package_features: {},
      }),
    );
    assert.instanceOf(conflictingFeatures, ProwlEngine.ProwlRequestError);
    if (!isProwlRequestError(conflictingFeatures)) throw conflictingFeatures;
    assert.equal(conflictingFeatures.detail, "Cargo feature contexts cannot be combined");
    const missingGeneration = yield* Effect.flip(
      service.query({ threadId, operation: "references", query: "Lantern", reference_offset: 40 }),
    );
    assert.instanceOf(missingGeneration, ProwlEngine.ProwlRequestError);
    if (!isProwlRequestError(missingGeneration)) throw missingGeneration;
    assert.equal(
      missingGeneration.detail,
      "reference continuation requires the generation returned by the previous page; restart at offset 0",
    );
    const folders = yield* service.query({ threadId, operation: "folders", query: "" });
    assert.deepEqual(folders.result, [
      { name: "project", path: "/repo-worktree" },
      { name: "library", path: "/library-worktree" },
    ]);
    yield* service.query({ threadId, operation: "find", query: "Lantern", folder: "library" });
    assert.equal(root, "/library-worktree");
    const invalid = yield* Effect.flip(
      service.query({ threadId, operation: "find", query: "Lantern", folder: "/untracked" }),
    );
    assert.instanceOf(invalid, ProwlEngine.ProwlRequestError);
    if (!isProwlRequestError(invalid)) throw invalid;
    assert.equal(
      invalid.detail,
      "folder unavailable or ambiguous; use code folders to list available folders",
    );
    assert.equal(saved.length, 1);
    const attribution = { threadId, providerInstanceId: ProviderInstanceId.make("pi") };
    yield* service.query({ threadId, operation: "status", query: "", attribution });
    assert.equal(saved.length, 1);
    yield* service.query({ threadId, operation: "knowledge-lint", query: "", attribution });
    assert.equal(saved.length, 1);
    projectDeletedAt = "2026-01-02T00:00:00.000Z";
    const deleted = yield* Effect.flip(
      service.query({ threadId, operation: "find", query: "Lantern" }),
    );
    assert.instanceOf(deleted, ProwlService.ProwlServiceError);
    assert.equal(saved.length, 1);
  }),
);

it.effect("honors Yokai folder restrictions, including ambiguous ownership", () =>
  Effect.gen(function* () {
    const threadId = ThreadId.make("thread:folder-policy");
    const folders = [
      { name: "allowed", path: "/allowed", isGitRepository: true },
      { name: "denied", path: "/denied", isGitRepository: true },
    ];
    const profile = {
      id: "kappa",
      name: "Kappa",
      role: "",
      description: "",
      instructions: "",
      projectId: liveThreadShell(threadId).projectId,
      threadId,
      modelSelection: null,
      workspaceFolderPaths: ["/allowed"],
    };
    for (const [yokais, expectedPaths] of [
      [[], ["/project", "/allowed", "/denied"]],
      [[profile], ["/project", "/allowed"]],
      [[{ ...profile, workspaceFolderPaths: [] }], ["/project"]],
      [[profile, { ...profile, id: "tengu", name: "Tengu" }], ["/project"]],
    ] as const) {
      let queriedRoot = "";
      const service = yield* ProwlService.make.pipe(
        Effect.provide(
          ProwlWorkspace.layer.pipe(
            Layer.provideMerge(
              Layer.mergeAll(
                NodeServices.layer,
                ServerSettings.layerTest({ yokais }),
                Layer.mock(ThreadManagement.ThreadManagementService)({
                  getThreadShell: () => Effect.succeed(liveThreadShell(threadId)),
                }),
                Layer.mock(ProjectStore.ProjectStoreV2)({
                  get: (id) =>
                    Effect.succeedSome({
                      projectId: id,
                      title: "Project",
                      workspaceRoot: "/project",
                      defaultModelSelection: null,
                      defaultThreadEnvMode: null,
                      hasCustomTitle: false,
                      autoPull: false,
                      faviconPath: null,
                      projectIcon: null,
                      scripts: [],
                      trackedFolders: [],
                      pinnedAt: null,
                      archivedAt: null,
                      createdAt: "2026-01-01T00:00:00.000Z",
                      updatedAt: "2026-01-01T00:00:00.000Z",
                      deletedAt: null,
                    }),
                }),
                Layer.mock(WorkspaceFolders.WorkspaceFolders)({
                  forThread: ({ allowedFolderPaths }) =>
                    Effect.succeed({
                      folders: folders.filter(
                        (folder) =>
                          allowedFolderPaths === undefined ||
                          allowedFolderPaths.includes(folder.path),
                      ),
                      extraRoots: [],
                    }),
                }),
                Layer.succeed(ProwlEngine.ProwlEngine, {
                  query: (input) => {
                    queriedRoot = input.root;
                    return Effect.succeed({
                      result: [],
                      measurement: { queries: 1, answer_bytes: 1, baseline_bytes: 10 },
                    });
                  },
                }),
              ),
            ),
          ),
        ),
      );
      const result = yield* service.query({ threadId, operation: "folders", query: "" });
      assert.deepEqual(
        (result.result as Array<{ path: string }>).map((entry) => entry.path),
        [...expectedPaths],
      );
      const denied = service.query({
        threadId,
        operation: "find",
        query: "value",
        folder: "denied",
      });
      if ((expectedPaths as readonly string[]).includes("/denied")) {
        yield* denied;
        assert.equal(queriedRoot, "/denied");
      } else {
        assert.instanceOf(yield* Effect.flip(denied), ProwlEngine.ProwlRequestError);
        assert.equal(queriedRoot, "");
      }
    }
  }),
);
