import type { ProviderAdapterV2RuntimePolicy } from "@hyakki/provider-core/server/ProviderAdapter";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";
import * as Schema from "effect/Schema";

const encode = Schema.encodeEffect(Schema.fromJsonString(Schema.Json));

export const writeProwlSandboxWorkspace = Effect.fn("writeProwlSandboxWorkspace")(function* (
  destination: string,
  policy: Pick<ProviderAdapterV2RuntimePolicy, "cwd" | "workspace">,
) {
  const fs = yield* FileSystem.FileSystem;
  const path = yield* Path.Path;
  const stagingDirectory = yield* fs.makeTempDirectory({
    directory: path.dirname(destination),
    prefix: "prowl-workspace-next-",
  });
  const staging = path.join(stagingDirectory, "workspace.json");
  yield* Effect.gen(function* () {
    const folders =
      policy.cwd === null
        ? []
        : [
            { name: "project", path: policy.cwd },
            ...(policy.workspace?.folders ?? []).map(({ name, path }) => ({ name, path })),
          ];
    yield* fs.writeFileString(staging, yield* encode({ folders }), { mode: 0o600 });
    yield* fs.rename(staging, destination);
  }).pipe(
    Effect.ensuring(
      fs.remove(stagingDirectory, { recursive: true, force: true }).pipe(Effect.ignore),
    ),
  );
});
