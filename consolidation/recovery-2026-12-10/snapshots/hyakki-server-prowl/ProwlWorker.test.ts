// @effect-diagnostics nodeBuiltinImport:off - create an executable worker fixture.
import * as NodeFS from "node:fs";
import * as NodeFSP from "node:fs/promises";
import * as NodeOS from "node:os";
import * as NodePath from "node:path";
import { assert, it } from "@effect/vitest";
import * as HostProcess from "@hyakki/shared/HostProcess";
import * as Effect from "effect/Effect";
import * as Fiber from "effect/Fiber";

import * as ProwlBinary from "./ProwlBinary.ts";
import * as ProwlWorker from "./ProwlWorker.ts";

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "reuses a single bundled worker and serializes concurrent requests",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-worker-")),
          ),
          (dir) => Effect.promise(() => NodeFSP.rm(dir, { recursive: true, force: true })),
        );
        const workerPath = NodePath.join(dir, "worker");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            workerPath,
            `#!${process.execPath}\nconst readline = require('node:readline');\nlet count = 0;\nreadline.createInterface({ input: process.stdin }).on('line', line => { const input = JSON.parse(line); process.stdout.write(JSON.stringify({ pid: process.pid, count: ++count, input }) + '\\n'); });\n`,
            { mode: 0o700 },
          ),
        );
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(workerPath) }),
        );
        const result = yield* Effect.all(
          [worker.request('{"value":1}'), worker.request('{"value":2}')],
          {
            concurrency: 2,
          },
        );
        const first = JSON.parse(result[0]!) as {
          pid: number;
          count: number;
          input: { value: number };
        };
        const second = JSON.parse(result[1]!) as typeof first;
        assert.equal(first.pid, second.pid);
        assert.deepEqual([first.count, second.count], [1, 2]);
        assert.deepEqual([first.input.value, second.input.value], [1, 2]);
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "starts a new worker after a child exits unexpectedly",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-crash-")),
          ),
          (dir) => Effect.promise(() => NodeFSP.rm(dir, { recursive: true, force: true })),
        );
        const workerPath = NodePath.join(dir, "worker");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            workerPath,
            `#!${process.execPath}\nconst readline=require('node:readline');\nreadline.createInterface({input:process.stdin}).on('line',line=>{if(JSON.parse(line).crash)process.exit(17);process.stdout.write('{"ok":true}\\n')});\n`,
            { mode: 0o700 },
          ),
        );
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(workerPath) }),
        );
        assert.instanceOf(
          yield* worker.request('{"crash":true}').pipe(Effect.flip),
          ProwlWorker.ProwlWorkerError,
        );
        assert.deepEqual(JSON.parse(yield* worker.request("{}")), { ok: true });
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "bounds ordinary output while allowing explicitly bounded large review output",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-large-")),
          ),
          (dir) => Effect.promise(() => NodeFSP.rm(dir, { recursive: true, force: true })),
        );
        const workerPath = NodePath.join(dir, "worker");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            workerPath,
            `#!${process.execPath}\nconst readline = require('node:readline');\nreadline.createInterface({input:process.stdin}).on('line', () => process.stdout.write(JSON.stringify({data:'x'.repeat(3*1024*1024)})+'\\n'));\n`,
            { mode: 0o700 },
          ),
        );
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(workerPath) }),
        );
        const ordinary = yield* worker.request("{}").pipe(Effect.flip);
        assert.instanceOf(ordinary, ProwlWorker.ProwlWorkerError);
        const review = yield* worker.request("{}", 4 * 1024 * 1024);
        assert.equal((JSON.parse(review) as { data: string }).data.length, 3 * 1024 * 1024);
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "stops a retained worker if its executable can no longer be resolved",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-resolve-")),
          ),
          (path) => Effect.promise(() => NodeFSP.rm(path, { recursive: true, force: true })),
        );
        const path = NodePath.join(dir, "worker");
        const marker = NodePath.join(dir, "stopped");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            path,
            `#!${process.execPath}\nconst fs=require('node:fs');\nsetInterval(()=>{},1000);\nprocess.on('SIGTERM',()=>{fs.writeFileSync(${JSON.stringify(marker)},'stopped');process.exit(0)});\nrequire('node:readline').createInterface({input:process.stdin}).on('line',()=>process.stdout.write('{}\\n'));\n`,
            { mode: 0o700 },
          ),
        );
        let available = true;
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, {
            resolve: Effect.suspend(() =>
              available ? Effect.succeed(path) : Effect.fail(new ProwlBinary.ProwlBinaryNotFound()),
            ),
          }),
        );
        yield* worker.request("{}");
        const watcher = yield* Effect.acquireRelease(
          Effect.sync(() => NodeFS.watch(dir)),
          (value) => Effect.sync(() => value.close()),
        );
        const stopped = new Promise<void>((resolve) => {
          watcher.on("change", (_event, name) => {
            if (name === "stopped") resolve();
          });
        });
        available = false;
        yield* worker.request("{}").pipe(Effect.flip);
        yield* Effect.promise(() => stopped).pipe(Effect.timeout("3 seconds"));
        assert.equal(yield* Effect.promise(() => NodeFSP.readFile(marker, "utf8")), "stopped");
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "restarts when binary resolution selects a different worker",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-switch-")),
          ),
          (path) => Effect.promise(() => NodeFSP.rm(path, { recursive: true, force: true })),
        );
        const first = NodePath.join(dir, "first");
        const second = NodePath.join(dir, "second");
        for (const [path, version] of [
          [first, "first"],
          [second, "second"],
        ] as const) {
          yield* Effect.promise(() =>
            NodeFSP.writeFile(
              path,
              `#!${process.execPath}\nrequire('node:readline').createInterface({input:process.stdin}).on('line',()=>process.stdout.write(JSON.stringify({version:${JSON.stringify(version)}})+'\\n'));\n`,
              { mode: 0o700 },
            ),
          );
        }
        let current = first;
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.sync(() => current) }),
        );
        assert.deepEqual(JSON.parse(yield* worker.request("{}")), { version: "first" });
        current = second;
        assert.deepEqual(JSON.parse(yield* worker.request("{}")), { version: "second" });
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "restarts when the executable is atomically replaced at the same path",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-replace-")),
          ),
          (path) => Effect.promise(() => NodeFSP.rm(path, { recursive: true, force: true })),
        );
        const path = NodePath.join(dir, "worker");
        const staged = NodePath.join(dir, "new-worker");
        const write = (file: string, version: string) =>
          NodeFSP.writeFile(
            file,
            `#!${process.execPath}\nrequire('node:readline').createInterface({input:process.stdin}).on('line',()=>process.stdout.write(JSON.stringify({version:${JSON.stringify(version)}})+'\\n'));\n`,
            { mode: 0o700 },
          );
        yield* Effect.promise(() => write(path, "old"));
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(path) }),
        );
        assert.deepEqual(JSON.parse(yield* worker.request("{}")), { version: "old" });
        yield* Effect.promise(() => write(staged, "new"));
        yield* Effect.promise(() => NodeFSP.rename(staged, path));
        assert.deepEqual(JSON.parse(yield* worker.request("{}")), { version: "new" });
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "interrupts a running request and starts a fresh worker for the next request",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-cancel-")),
          ),
          (path) => Effect.promise(() => NodeFSP.rm(path, { recursive: true, force: true })),
        );
        const workerPath = NodePath.join(dir, "worker");
        const marker = NodePath.join(dir, "started");
        const stoppedMarker = NodePath.join(dir, "stopped");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            workerPath,
            `#!${process.execPath}\nconst fs=require('node:fs');\nconst mark=(path,value)=>{fs.writeFileSync(path+'.tmp',value);fs.renameSync(path+'.tmp',path)};\nprocess.on('SIGTERM',()=>{mark(${JSON.stringify(stoppedMarker)},'stopped');process.exit(0)});\nsetInterval(()=>{},1000);\nrequire('node:readline').createInterface({input:process.stdin}).on('line',line=>{if(JSON.parse(line).wait){mark(${JSON.stringify(marker)},String(process.pid));return;}process.stdout.write(JSON.stringify({pid:process.pid})+'\\n')});\n`,
            { mode: 0o700 },
          ),
        );
        const watcher = yield* Effect.acquireRelease(
          Effect.sync(() => NodeFS.watch(dir)),
          (watcher) => Effect.sync(() => watcher.close()),
        );
        const started = new Promise<void>((resolve) =>
          watcher.on("change", (_event, name) => {
            if (name === "started") resolve();
          }),
        );
        const stopped = new Promise<void>((resolve) =>
          watcher.on("change", (_event, name) => {
            if (name === "stopped") resolve();
          }),
        );
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(workerPath) }),
        );
        const fiber = yield* worker.request('{"wait":true}').pipe(Effect.forkChild);
        yield* Effect.promise(() => started).pipe(Effect.timeout("3 seconds"));
        const oldPid = Number(yield* Effect.promise(() => NodeFSP.readFile(marker, "utf8")));
        assert.isTrue(Number.isSafeInteger(oldPid) && oldPid > 0);
        yield* Fiber.interrupt(fiber);
        yield* Effect.promise(() => stopped).pipe(Effect.timeout("3 seconds"));
        const response = JSON.parse(yield* worker.request("{}")) as { pid: number };
        assert.notEqual(response.pid, oldPid);
      }),
    ),
);

it.effect.skipIf(HostProcess.Platform.defaultValue() === "win32")(
  "accepts a response exactly at the byte limit without counting its framing newline",
  () =>
    Effect.scoped(
      Effect.gen(function* () {
        const dir = yield* Effect.acquireRelease(
          Effect.promise(() =>
            NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-prowl-boundary-")),
          ),
          (path) => Effect.promise(() => NodeFSP.rm(path, { recursive: true, force: true })),
        );
        const workerPath = NodePath.join(dir, "worker");
        yield* Effect.promise(() =>
          NodeFSP.writeFile(
            workerPath,
            `#!${process.execPath}\nrequire('node:readline').createInterface({input:process.stdin}).on('line',()=>process.stdout.write('12345678\\n'));\n`,
            { mode: 0o700 },
          ),
        );
        const worker = yield* ProwlWorker.make.pipe(
          Effect.provideService(ProwlBinary.ProwlBinary, { resolve: Effect.succeed(workerPath) }),
        );
        assert.equal(yield* worker.request("{}", 8), "12345678");
        assert.instanceOf(
          yield* worker.request("{}", 7).pipe(Effect.flip),
          ProwlWorker.ProwlWorkerError,
        );
      }),
    ),
);
