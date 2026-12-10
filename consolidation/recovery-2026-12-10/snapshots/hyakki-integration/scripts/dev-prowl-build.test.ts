import * as NodeServices from "@effect/platform-node/NodeServices";
import { assert, it } from "@effect/vitest";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";

import { installBuiltProwl } from "./dev-runner.ts";

it.layer(NodeServices.layer)("development Prowl installation", (it) => {
  it.effect("keeps unchanged binary metadata and replaces changed output", () =>
    Effect.gen(function* () {
      const fs = yield* FileSystem.FileSystem;
      const path = yield* Path.Path;
      const root = yield* fs.makeTempDirectoryScoped({ prefix: "hyakki-prowl-install-test-" });
      const destination = path.join(root, "engine");
      const staged = path.join(root, "staged");
      yield* fs.writeFileString(destination, "old engine");
      yield* fs.writeFileString(staged, "old engine");
      const before = yield* fs.stat(destination);
      assert.isFalse(yield* installBuiltProwl(staged, destination));
      const unchanged = yield* fs.stat(destination);
      assert.deepEqual(unchanged.mtime, before.mtime);
      assert.equal(yield* fs.readFileString(destination), "old engine");
      yield* fs.writeFileString(staged, "new engine");
      assert.isTrue(yield* installBuiltProwl(staged, destination));
      assert.equal(yield* fs.readFileString(destination), "new engine");
      assert.isFalse(yield* fs.exists(staged));
    }).pipe(Effect.scoped),
  );
  it.effect(
    "restores execute permission when identical output replaced a non-executable worker",
    () =>
      Effect.gen(function* () {
        const fs = yield* FileSystem.FileSystem;
        const path = yield* Path.Path;
        const root = yield* fs.makeTempDirectoryScoped({ prefix: "hyakki-prowl-mode-test-" });
        const destination = path.join(root, "engine");
        const staged = path.join(root, "staged");
        yield* fs.writeFileString(destination, "same engine");
        yield* fs.writeFileString(staged, "same engine");
        yield* fs.chmod(destination, 0o600);
        yield* fs.chmod(staged, 0o755);
        assert.isTrue(yield* installBuiltProwl(staged, destination));
        assert.notEqual((yield* fs.stat(destination)).mode & 0o100, 0);
      }).pipe(Effect.scoped),
  );
  it.effect("preserves the old executable when replacement is denied", () =>
    Effect.gen(function* () {
      const fs = yield* FileSystem.FileSystem;
      const path = yield* Path.Path;
      const root = yield* fs.makeTempDirectoryScoped({ prefix: "hyakki-prowl-install-test-" });
      const destination = path.join(root, "engine.exe");
      const staged = path.join(root, "staged.exe");
      yield* fs.writeFileString(destination, "old engine");
      yield* fs.writeFileString(staged, "new engine");
      const failure = yield* fs.rename(path.join(root, "missing"), destination).pipe(Effect.flip);
      yield* installBuiltProwl(staged, destination).pipe(
        Effect.provideService(FileSystem.FileSystem, { ...fs, rename: () => Effect.fail(failure) }),
        Effect.flip,
      );
      assert.equal(yield* fs.readFileString(destination), "old engine");
    }).pipe(Effect.scoped),
  );
});
