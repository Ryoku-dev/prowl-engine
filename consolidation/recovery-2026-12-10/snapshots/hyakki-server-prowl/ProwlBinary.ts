import * as HostProcess from "@hyakki/shared/HostProcess";
import * as Context from "effect/Context";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Layer from "effect/Layer";
import * as Option from "effect/Option";
import * as Path from "effect/Path";
import * as Schema from "effect/Schema";

import * as ServerConfig from "../config.ts";

export class ProwlBinaryNotFound extends Schema.TaggedError<ProwlBinaryNotFound>()(
  "ProwlBinaryNotFound",
  { development: Schema.optional(Schema.Boolean) },
) {
  override get message(): string {
    return this.development
      ? "The code intelligence engine is unavailable. Start the development server with `vp run dev`, or set HYAKKI_DEV_PROWL_ENGINE_PATH to a freshly built engine."
      : "The bundled code intelligence engine is unavailable.";
  }
}

export class ProwlBinary extends Context.Service<
  ProwlBinary,
  { readonly resolve: Effect.Effect<string, ProwlBinaryNotFound> }
>()("hyakki/prowl/ProwlBinary") {}

export const make = Effect.fn("ProwlBinary.make")(function* (
  candidates: ReadonlyArray<string>,
  development = false,
) {
  const fs = yield* FileSystem.FileSystem;
  const platform = yield* HostProcess.Platform;
  const resolve = Effect.gen(function* () {
    for (const candidate of candidates) {
      const stat = yield* fs.stat(candidate).pipe(Effect.option);
      if (
        Option.isSome(stat) &&
        stat.value.type === "File" &&
        (platform === "win32" || (stat.value.mode & 0o111) !== 0)
      )
        return candidate;
    }
    return yield* new ProwlBinaryNotFound({ development });
  });
  return ProwlBinary.of({ resolve });
});

const layer = (candidates: ReadonlyArray<string>, development = false) =>
  Layer.effect(ProwlBinary, make(candidates, development));

export const layerLive = Layer.unwrap(
  Effect.gen(function* () {
    const config = yield* ServerConfig.ServerConfig;
    const path = yield* Path.Path;
    const platform = yield* HostProcess.Platform;
    const architecture = yield* HostProcess.Architecture;
    const executable = yield* HostProcess.ExecutablePath;
    const isExecutable = yield* HostProcess.IsExecutable;
    const environment = yield* HostProcess.Environment;
    const name = platform === "win32" ? "hyakki-prowl-engine.exe" : "hyakki-prowl-engine";
    const platformKey = `${platform}-${architecture}`;
    const devWorker = environment.HYAKKI_DEV_PROWL_ENGINE_PATH?.trim();
    if (!isExecutable && config.prowlEnginePath === undefined && devWorker) {
      return layer([devWorker], true);
    }
    const candidates = [
      ...(config.prowlEnginePath === undefined ? [] : [config.prowlEnginePath]),
      ...(config.resourceMonitorPath === undefined
        ? []
        : [
            path.join(path.dirname(path.dirname(config.resourceMonitorPath)), "prowl-engine", name),
          ]),
      ...(isExecutable ? [path.join(path.dirname(executable), "prowl-engine", name)] : []),
      path.resolve(import.meta.dirname, "prowl-engine", platformKey, name),
      path.resolve(import.meta.dirname, "prowl-engine", name),
    ];
    return layer(candidates, !isExecutable && config.devUrl !== undefined);
  }),
);
