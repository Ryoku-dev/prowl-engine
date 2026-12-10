import * as HostProcess from "@hyakki/shared/HostProcess";
import * as ServerConfig from "../config.ts";
import * as NodeServices from "@effect/platform-node/NodeServices";
import { assert, it } from "@effect/vitest";
import * as Effect from "effect/Effect";
import * as FileSystem from "effect/FileSystem";
import * as Layer from "effect/Layer";

import * as ProwlBinary from "./ProwlBinary.ts";

it.effect("does not resolve an unrelated Prowl executable from PATH", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const root = yield* fs.makeTempDirectoryScoped();
    const service = yield* ProwlBinary.make([`${root}/bundled-engine`]);
    const found = yield* Effect.flip(service.resolve);
    assert.instanceOf(found, ProwlBinary.ProwlBinaryNotFound);
  }).pipe(Effect.scoped, Effect.provide(NodeServices.layer)),
);

it.effect("uses only the dev runner worker and honors packaged bootstrap precedence", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const config = yield* ServerConfig.ServerConfig;
    const root = yield* fs.makeTempDirectoryScoped();
    const dev = `${root}/dev-worker`;
    const packaged = `${root}/packaged-worker`;
    yield* fs.writeFileString(dev, "dev", { mode: 0o755 });
    yield* fs.writeFileString(packaged, "packaged", { mode: 0o755 });
    const executable = `${root}/hyakki`;
    const bundled = `${root}/prowl-engine/hyakki-prowl-engine`;
    yield* fs.makeDirectory(`${root}/prowl-engine`);
    yield* fs.writeFileString(bundled, "bundled", { mode: 0o755 });
    const resolve = (
      prowlEnginePath: string | undefined,
      devWorker: string,
      isExecutable = false,
    ) =>
      Effect.gen(function* () {
        const service = yield* ProwlBinary.ProwlBinary;
        return yield* service.resolve;
      }).pipe(
        Effect.provide(ProwlBinary.layerLive),
        Effect.provideService(ServerConfig.ServerConfig, { ...config, prowlEnginePath }),
        Effect.provideService(HostProcess.Environment, { HYAKKI_DEV_PROWL_ENGINE_PATH: devWorker }),
        Effect.provideService(HostProcess.Platform, "linux"),
        Effect.provideService(HostProcess.IsExecutable, isExecutable),
        Effect.provideService(HostProcess.ExecutablePath, executable),
      );
    assert.equal(yield* resolve(undefined, dev), dev);
    assert.equal(yield* resolve(packaged, dev), packaged);
    assert.equal(yield* resolve(undefined, dev, true), bundled);
    const missing = yield* resolve(undefined, `${root}/missing`).pipe(Effect.flip);
    assert.instanceOf(missing, ProwlBinary.ProwlBinaryNotFound);
  }).pipe(
    Effect.scoped,
    Effect.provide(
      ServerConfig.layerTest("/", { prefix: "prowl-config-" }).pipe(
        Layer.provideMerge(NodeServices.layer),
      ),
    ),
  ),
);

it.effect("does not silently discover a stale worker in a direct dev server's data directory", () =>
  Effect.gen(function* () {
    const fs = yield* FileSystem.FileSystem;
    const config = yield* ServerConfig.ServerConfig;
    const root = yield* fs.makeTempDirectoryScoped();
    yield* fs.makeDirectory(`${root}/prowl-engine`);
    yield* fs.writeFileString(`${root}/prowl-engine/hyakki-prowl-engine`, "stale", { mode: 0o755 });
    const missing = yield* Effect.gen(function* () {
      const service = yield* ProwlBinary.ProwlBinary;
      return yield* service.resolve;
    }).pipe(
      Effect.provide(ProwlBinary.layerLive),
      Effect.provideService(ServerConfig.ServerConfig, {
        ...config,
        baseDir: root,
        devUrl: new URL("http://localhost:5733"),
        prowlEnginePath: undefined,
        resourceMonitorPath: undefined,
      }),
      Effect.provideService(HostProcess.Environment, {}),
      Effect.provideService(HostProcess.Platform, "linux"),
      Effect.provideService(HostProcess.IsExecutable, false),
      Effect.flip,
    );
    assert.instanceOf(missing, ProwlBinary.ProwlBinaryNotFound);
    assert.include(missing.message, "vp run dev");
  }).pipe(
    Effect.scoped,
    Effect.provide(
      ServerConfig.layerTest("/", { prefix: "prowl-config-" }).pipe(
        Layer.provideMerge(NodeServices.layer),
      ),
    ),
  ),
);
