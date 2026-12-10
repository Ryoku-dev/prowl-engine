// @effect-diagnostics nodeBuiltinImport:off globalTimers:off - persistent child-process lifecycle uses unref'd idle cleanup.
import * as NodeChildProcess from "node:child_process";
import * as NodeFSP from "node:fs/promises";

import * as Context from "effect/Context";
import * as Effect from "effect/Effect";
import * as Layer from "effect/Layer";
import * as Schema from "effect/Schema";
import * as Semaphore from "effect/Semaphore";

import * as ProwlBinary from "./ProwlBinary.ts";

const MAX_RESPONSE_BYTES = 2 * 1024 * 1024;
const IDLE_TIMEOUT_MS = 60_000;
const isBinaryNotFound = Schema.is(ProwlBinary.ProwlBinaryNotFound);

export class ProwlWorkerError extends Schema.TaggedError<ProwlWorkerError>()("ProwlWorkerError", {
  cause: Schema.Defect(),
}) {}

export class ProwlWorker extends Context.Service<
  ProwlWorker,
  {
    readonly request: (
      input: string,
      maxResponseBytes?: number,
    ) => Effect.Effect<string, ProwlWorkerError | ProwlBinary.ProwlBinaryNotFound>;
  }
>()("hyakki/prowl/ProwlWorker") {}

export const make = Effect.gen(function* () {
  const binary = yield* ProwlBinary.ProwlBinary;
  const mutex = yield* Semaphore.make(1);
  let child: NodeChildProcess.ChildProcessWithoutNullStreams | undefined;
  let childCommand: string | undefined;
  let childIdentity: string | undefined;
  let idleTimer: ReturnType<typeof setTimeout> | undefined;

  const stop = () => {
    if (idleTimer !== undefined) clearTimeout(idleTimer);
    idleTimer = undefined;
    const previous = child;
    child = undefined;
    childCommand = undefined;
    childIdentity = undefined;
    if (previous !== undefined) {
      previous.stdin.destroy();
      previous.kill();
    }
  };
  yield* Effect.addFinalizer(() => Effect.sync(stop));

  const request = (input: string, maxResponseBytes = MAX_RESPONSE_BYTES) =>
    mutex.withPermits(1)(
      Effect.gen(function* () {
        if (idleTimer !== undefined) clearTimeout(idleTimer);
        idleTimer = undefined;
        const command = yield* binary.resolve.pipe(Effect.tapError(() => Effect.sync(stop)));
        const identity = yield* Effect.tryPromise({
          try: async () => {
            const stat = await NodeFSP.stat(command, { bigint: true });
            return `${stat.dev}:${stat.ino}:${stat.size}:${stat.mtimeNs}:${stat.ctimeNs}`;
          },
          catch: (cause) => new ProwlWorkerError({ cause }),
        }).pipe(Effect.tapError(() => Effect.sync(stop)));
        if (child !== undefined && (childCommand !== command || childIdentity !== identity)) stop();
        return yield* Effect.tryPromise({
          try: (signal) =>
            new Promise<string>((resolve, reject) => {
              if (signal.aborted) return reject(new Error("request interrupted"));
              if (child === undefined) {
                child = NodeChildProcess.spawn(command, ["--worker"], {
                  stdio: "pipe",
                  windowsHide: true,
                });
                childCommand = command;
                childIdentity = identity;
                child.stderr.resume();
                const started = child;
                started.on("error", () => {
                  if (child === started) stop();
                });
                started.on("exit", () => {
                  if (child === started) stop();
                });
                started.stdin.on("error", () => {});
              }
              const current = child;
              const chunks: Buffer[] = [];
              let responseLength = 0;
              let settled = false;
              const cleanup = () => {
                current.stdout.off("data", onData);
                current.off("error", onError);
                current.off("exit", onExit);
                current.stdin.off("error", onError);
                signal.removeEventListener("abort", onAbort);
              };
              const fail = (error: unknown) => {
                if (settled) return;
                settled = true;
                cleanup();
                if (child === current) stop();
                reject(error);
              };
              const onError = (error: Error) => fail(error);
              const onExit = () => fail(new Error("code intelligence worker exited"));
              const onAbort = () => fail(new Error("request interrupted"));
              const onData = (chunk: Buffer) => {
                responseLength += chunk.length;
                const newline = chunk.indexOf(10);
                if (newline < 0) {
                  if (responseLength > maxResponseBytes)
                    return fail(new Error("response too large"));
                  chunks.push(chunk);
                  return;
                }
                if (newline !== chunk.length - 1)
                  return fail(new Error("unexpected worker output"));
                if (responseLength - 1 > maxResponseBytes)
                  return fail(new Error("response too large"));
                chunks.push(chunk);
                const response = Buffer.concat(chunks, responseLength);
                settled = true;
                cleanup();
                idleTimer = setTimeout(stop, IDLE_TIMEOUT_MS);
                idleTimer.unref();
                resolve(response.subarray(0, responseLength - 1).toString("utf8"));
              };
              current.stdout.on("data", onData);
              current.on("error", onError);
              current.on("exit", onExit);
              current.stdin.on("error", onError);
              signal.addEventListener("abort", onAbort, { once: true });
              current.stdin.write(`${input}\n`, (error) => {
                if (error) fail(error);
              });
            }),
          catch: (cause) => new ProwlWorkerError({ cause }),
        });
      }).pipe(
        Effect.timeout("5 minutes"),
        Effect.mapError((cause) =>
          isBinaryNotFound(cause) ? cause : new ProwlWorkerError({ cause }),
        ),
      ),
    );
  return ProwlWorker.of({ request });
});

export const layer = Layer.effect(ProwlWorker, make);
