import type { ThreadId } from "@hyakki/contracts";
import * as Context from "effect/Context";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Option from "effect/Option";
import * as Path from "effect/Path";
import * as Schema from "effect/Schema";

import * as ThreadManagement from "../orchestration-v2/ThreadManagementService.ts";
import * as ProjectStore from "../orchestration-v2/ProjectStore.ts";
import * as ServerSettings from "../serverSettings.ts";
import * as WorkspaceFolders from "../workspace/WorkspaceFolders.ts";
import { allowedFolderPathsForThread } from "../workspace/YokaiFolderPolicy.ts";

export class ProwlWorkspaceError extends Schema.TaggedError<ProwlWorkspaceError>()(
  "ProwlWorkspaceError",
  { cause: Schema.Defect() },
) {}

export class ProwlWorkspace extends Context.Service<
  ProwlWorkspace,
  {
    readonly resolve: (input: {
      readonly threadId: ThreadId;
      readonly includeFolders: boolean;
    }) => Effect.Effect<
      {
        readonly root: string;
        readonly folders: ReadonlyArray<{ readonly name: string; readonly path: string }>;
      },
      ProwlWorkspaceError
    >;
  }
>()("hyakki/prowl/ProwlWorkspace") {}

const make = Effect.gen(function* () {
  const threads = yield* ThreadManagement.ThreadManagementService;
  const projects = yield* ProjectStore.ProjectStoreV2;
  const workspaceFolders = yield* WorkspaceFolders.WorkspaceFolders;
  const settings = yield* ServerSettings.ServerSettingsService;
  const path = yield* Path.Path;

  const resolve = Effect.fn("ProwlWorkspace.resolve")(function* (input: {
    readonly threadId: ThreadId;
    readonly includeFolders: boolean;
  }) {
    const thread = yield* threads
      .getThreadShell(input.threadId)
      .pipe(Effect.mapError((cause) => new ProwlWorkspaceError({ cause })));
    if (thread === null || thread.deletedAt !== null)
      return yield* new ProwlWorkspaceError({ cause: "thread unavailable" });
    const project = yield* projects
      .get(thread.projectId)
      .pipe(Effect.mapError((cause) => new ProwlWorkspaceError({ cause })));
    if (Option.isNone(project) || project.value.deletedAt !== null)
      return yield* new ProwlWorkspaceError({ cause: "project unavailable" });
    const root = thread.worktreePath ?? project.value.workspaceRoot;
    if (!input.includeFolders) return { root, folders: [] };
    const currentSettings = yield* settings.getSettings.pipe(
      Effect.mapError((cause) => new ProwlWorkspaceError({ cause })),
    );
    const allowedFolderPaths = allowedFolderPathsForThread(currentSettings, input.threadId);
    const workspace = yield* workspaceFolders
      .forThread({
        projectId: thread.projectId,
        worktreePath: thread.worktreePath,
        ...(allowedFolderPaths === undefined ? {} : { allowedFolderPaths }),
      })
      .pipe(Effect.mapError((cause) => new ProwlWorkspaceError({ cause })));
    const folders = [{ name: "project", path: root }, ...workspace.folders].filter(
      (entry, index, all) =>
        all.findIndex((other) => path.resolve(other.path) === path.resolve(entry.path)) === index,
    );
    return { root, folders: folders.map(({ name, path }) => ({ name, path })) };
  });
  return ProwlWorkspace.of({ resolve });
});

export const layer = Layer.effect(ProwlWorkspace, make);
