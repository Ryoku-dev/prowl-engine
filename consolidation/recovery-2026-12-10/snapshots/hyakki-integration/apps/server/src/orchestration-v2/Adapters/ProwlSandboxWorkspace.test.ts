import * as NodeServices from "@effect/platform-node/NodeServices";
import { assert, it } from "@effect/vitest";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";

import { writeProwlSandboxWorkspace } from "./ProwlSandboxWorkspace.ts";

it.effect("replaces each thread's workspace atomically as policies change", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const path = yield* Path.Path;
    const dir = yield* fs.makeTempDirectoryScoped({ prefix: "prowl-workspace-test-" });
    const one = path.join(dir, "one");
    const two = path.join(dir, "two");
    const policy = {
      runtimeMode: "auto" as const,
      interactionMode: "default" as const,
      cwd: "/project-a",
    };
    yield* writeProwlSandboxWorkspace(one, policy);
    yield* writeProwlSandboxWorkspace(two, { ...policy, cwd: "/project-b" });
    const updated = {
      ...policy,
      cwd: "/project-c",
      workspace: {
        folders: [{ name: "docs", path: "/docs", isGitRepository: false }],
        extraRoots: ["/docs"],
      },
    };
    yield* writeProwlSandboxWorkspace(one, updated);
    assert.deepEqual(JSON.parse(yield* fs.readFileString(one)), {
      folders: [
        { name: "project", path: "/project-c" },
        { name: "docs", path: "/docs" },
      ],
    });
    assert.deepEqual(JSON.parse(yield* fs.readFileString(two)), {
      folders: [{ name: "project", path: "/project-b" }],
    });
    yield* writeProwlSandboxWorkspace(one, { ...policy, cwd: null });
    assert.deepEqual(JSON.parse(yield* fs.readFileString(one)), { folders: [] });
    const targetDir = path.join(dir, "directory");
    yield* fs.makeDirectory(targetDir);
    const result = yield* Effect.exit(writeProwlSandboxWorkspace(targetDir, policy));
    assert.equal(result._tag, "Failure");
    assert.deepEqual((yield* fs.readDirectory(dir)).sort(), ["directory", "one", "two"]);
    assert.equal((yield* fs.stat(one)).mode & 0o777, 0o600);
  }).pipe(Effect.scoped, Effect.provide(NodeServices.layer)),
);

it.effect("preserves the destination parent when temporary files have no private parent", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const path = yield* Path.Path;
    const dir = yield* fs.makeTempDirectoryScoped({ prefix: "prowl-workspace-parent-" });
    const staging = path.join(dir, "direct-staging");
    const destination = path.join(dir, "workspace");
    const sentinel = path.join(dir, "keep");
    yield* fs.writeFileString(staging, "");
    yield* fs.writeFileString(sentinel, "preserve");
    yield* writeProwlSandboxWorkspace(destination, { cwd: "/project" }).pipe(
      Effect.provideService(FileSystem.FileSystem, {
        ...fs,
        makeTempFile: () => Effect.succeed(staging),
      }),
    );
    assert.equal(yield* fs.readFileString(sentinel), "preserve");
    assert.deepEqual(JSON.parse(yield* fs.readFileString(destination)), {
      folders: [{ name: "project", path: "/project" }],
    });
  }).pipe(Effect.scoped, Effect.provide(NodeServices.layer)),
);
