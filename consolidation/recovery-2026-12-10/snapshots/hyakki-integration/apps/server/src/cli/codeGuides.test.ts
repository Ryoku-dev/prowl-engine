/* oxlint-disable hyakki/no-global-process-runtime -- These integration tests exercise actual host-specific filesystem and subprocess behavior. */
import * as NodeOS from "node:os";
import * as NodeServices from "@effect/platform-node/NodeServices";
import * as NodeCrypto from "@effect/platform-node/NodeCrypto";
import { it } from "@effect/vitest";
import * as NetService from "@hyakki/shared/Net";
import * as HostProcess from "@hyakki/shared/HostProcess";
import * as FileSystem from "effect/FileSystem";
import * as Path from "effect/Path";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import { Command } from "effect/cli";

import { codeCommand } from "./code.ts";

it.effect.each(["review-guide", "knowledge-guide"])(
  "%s accepts the thread routing flags given to provider harnesses",
  (guide) =>
    Command.runWith(codeCommand, { version: "0.0.0" })([
      guide,
      "--thread",
      "thread:test",
      "--base-dir",
      "/tmp/test-hyakki",
    ]).pipe(Effect.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer, NetService.layer))),
);

const testPath = process.env.PATH;

it.effect("routes network-enabled Codex shells to the in-sandbox code worker", () =>
  Effect.gen(function* () {
    if (NodeOS.platform() === "win32") return;
    const fs = yield* FileSystem.FileSystem;
    const path = yield* Path.Path;
    const dir = yield* fs.makeTempDirectoryScoped({ prefix: "codex-code-cli-" });
    const worker = path.join(dir, "worker");
    const token = path.join(dir, "capability");
    const workspace = path.join(dir, "workspace.json");
    yield* fs.writeFileString(token, "a".repeat(43));
    yield* fs.writeFileString(
      workspace,
      JSON.stringify({ folders: [{ name: "project", path: dir }] }),
    );
    yield* fs.writeFileString(
      worker,
      '#!/usr/bin/env node\nprocess.stdin.resume(); process.stdin.on("end", () => process.stdout.write(JSON.stringify({result:{marker:"sandbox"}})));\n',
    );
    yield* fs.chmod(worker, 0o700);
    yield* Command.runWith(codeCommand, { version: "0.0.0" })(["find", "Foo"]).pipe(
      Effect.provideService(HostProcess.Environment, {
        PATH: testPath,
        HYAKKI_THREAD_ID: "thread:test",
        HYAKKI_PROWL_SANDBOX_REQUIRED: "1",
        HYAKKI_PROWL_SANDBOX_WORKER: worker,
        HYAKKI_PROWL_RUN_CAPABILITY_FILE: token,
        HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE: workspace,
      }),
    );
  }).pipe(
    Effect.scoped,
    Effect.provide(Layer.mergeAll(NodeServices.layer, NodeCrypto.layer, NetService.layer)),
  ),
);
