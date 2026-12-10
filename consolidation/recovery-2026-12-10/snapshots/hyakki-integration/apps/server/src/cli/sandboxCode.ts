// @effect-diagnostics nodeBuiltinImport:off globalTimers:off -- The worker must inherit the calling shell's OS sandbox.
import * as NodeCrypto from "node:crypto";
import * as NodeFSP from "node:fs/promises";
import * as NodePath from "node:path";
import * as NodeChildProcess from "node:child_process";

import * as HostProcess from "@hyakki/shared/HostProcess";

export type SandboxCodeRequest = {
  readonly threadId: string;
  readonly operation: string;
  readonly query: string;
  readonly folder?: string | undefined;
  readonly reference_cursor?: string | undefined;
  readonly reference_generation?: string | undefined;
  readonly reference_offset?: number | undefined;
  readonly reference_limit?: number | undefined;
  readonly cargo_features?: readonly string[] | undefined;
  readonly cargo_package_features?: Readonly<Record<string, readonly string[]>> | undefined;
  readonly rust_cfg?: readonly string[] | undefined;
  readonly review?:
    | {
        readonly commit?: string | undefined;
        readonly base?: string | undefined;
        readonly head?: string | undefined;
      }
    | undefined;
  readonly report?: unknown;
  readonly proposal?: { readonly target: string; readonly candidate: string } | undefined;
  readonly decision?:
    | {
        readonly id: string;
        readonly action: "accept" | "reject";
        readonly version: string;
        readonly idempotencyKey: string;
      }
    | undefined;
};

const supported = new Set([
  "find",
  "definition",
  "references",
  "search",
  "context",
  "outline",
  "callers",
  "callees",
  "impact",
  "entrypoints",
  "tests",
  "overview",
  "status",
  "changed",
  "wip",
  "knowledge-list",
  "knowledge-lint",
  "knowledge-show",
  "knowledge-proposals",
  "knowledge-proposal-show",
  "knowledge-propose",
  "knowledge-decide",
  "review-plan",
  "review-unit",
  "review-check",
  "review-cleanup",
]);
const inherited = new Set([
  "PATH",
  "HOME",
  "TMPDIR",
  "TMP",
  "TEMP",
  "SYSTEMROOT",
  "WINDIR",
  "LANG",
  "GOOS",
  "GOARCH",
  "GOENV",
  "GOROOT",
  "GOFLAGS",
  "GOWORK",
  "CGO_ENABLED",
  "GOTOOLCHAIN",
  "PKG_CONFIG_PATH",
  "XDG_CONFIG_HOME",
]);

export const reviewStateKey = (capability: string, root: string) =>
  NodeCrypto.createHash("sha256")
    .update("hyakki-ephemeral-review-state-v1\0")
    .update(capability)
    .update("\0")
    .update(NodePath.resolve(root))
    .digest("hex");

export async function sandboxCode(
  request: SandboxCodeRequest,
  env: NodeJS.ProcessEnv,
  signal?: AbortSignal,
): Promise<unknown> {
  if (signal?.aborted) throw new Error("Sandboxed code intelligence was interrupted.");
  if (env.CODEX_SANDBOX_NETWORK_DISABLED !== "1" && env.HYAKKI_PROWL_SANDBOX_REQUIRED !== "1")
    throw new Error("Codex sandbox is not active");
  if (request.threadId !== env.HYAKKI_THREAD_ID)
    throw new Error("Code intelligence is unavailable for this thread.");
  let workspace: unknown;
  try {
    const path = env.HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE;
    if (!path || !NodePath.isAbsolute(path)) throw new Error("missing workspace path");
    const file = await NodeFSP.open(path, "r");
    try {
      const bytes = Buffer.alloc(64 * 1024 + 1);
      const { bytesRead } = await file.read(bytes, 0, bytes.length, 0);
      if (bytesRead > 64 * 1024) throw new Error("workspace too large");
      workspace = JSON.parse(bytes.subarray(0, bytesRead).toString("utf8"));
    } finally {
      await file.close();
    }
  } catch {
    /* rejected below */
  }
  if (
    !workspace ||
    typeof workspace !== "object" ||
    !Array.isArray(Reflect.get(workspace, "folders"))
  )
    throw new Error("Sandboxed code intelligence has no workspace configuration.");
  const folders: { name: string; path: string }[] = [];
  for (const entry of Reflect.get(workspace, "folders")) {
    if (
      !entry ||
      typeof entry !== "object" ||
      typeof entry.name !== "string" ||
      typeof entry.path !== "string" ||
      !NodePath.isAbsolute(entry.path)
    )
      throw new Error("Invalid sandboxed code intelligence workspace configuration.");
    if (!folders.some((folder) => NodePath.resolve(folder.path) === NodePath.resolve(entry.path)))
      folders.push({ name: entry.name, path: entry.path });
  }
  if (folders.length === 0)
    throw new Error(
      "Sandboxed code intelligence has no current workspace. If the workspace changed, start a new thread to use it.",
    );
  if (
    (request.proposal !== undefined && request.operation !== "knowledge-propose") ||
    (request.decision !== undefined && request.operation !== "knowledge-decide") ||
    (request.review !== undefined && request.operation !== "review-plan") ||
    (request.report !== undefined && request.operation !== "review-check")
  )
    throw new Error("Write and review options require their matching operation.");
  if (request.operation === "folders") return folders;
  if (request.operation.startsWith("review-") && HostProcess.Platform.defaultValue() !== "linux")
    throw new Error("Sandboxed structured review is available only on Linux.");
  if (!supported.has(request.operation))
    throw new Error(
      "This code intelligence operation requires the Hyakki server and is unavailable inside this sandbox.",
    );
  const matches =
    request.folder === undefined
      ? [folders[0]!]
      : folders.filter(
          (folder) =>
            folder.name === request.folder ||
            (NodePath.isAbsolute(request.folder!) &&
              NodePath.resolve(folder.path) === NodePath.resolve(request.folder!)),
        );
  if (matches.length !== 1)
    throw new Error("folder unavailable or ambiguous; use code folders to list available folders");
  const worker = env.HYAKKI_PROWL_SANDBOX_WORKER;
  const capabilityFile = env.HYAKKI_PROWL_RUN_CAPABILITY_FILE;
  if (
    !worker ||
    !NodePath.isAbsolute(worker) ||
    !capabilityFile ||
    !NodePath.isAbsolute(capabilityFile)
  )
    throw new Error("Sandboxed code intelligence is unavailable for this installation.");
  const file = await NodeFSP.open(capabilityFile, "r");
  let capability: string;
  try {
    const bytes = Buffer.alloc(44);
    const { bytesRead } = await file.read(bytes, 0, bytes.length, 0);
    if (bytesRead !== 43) throw new Error("Sandboxed code intelligence capability is unavailable.");
    capability = bytes.subarray(0, bytesRead).toString("utf8");
  } finally {
    await file.close();
  }
  if (!/^[A-Za-z0-9_-]{43}$/.test(capability))
    throw new Error("Sandboxed code intelligence capability is unavailable.");
  const key = NodeCrypto.createHash("sha256")
    .update("hyakki-ephemeral-cursor-v1\0")
    .update(capability)
    .digest("hex");
  const workerEnv = Object.fromEntries(
    Object.entries(env).filter(
      ([name]) => inherited.has(name.toUpperCase()) || name.toUpperCase().startsWith("LC_"),
    ),
  );
  const payload = JSON.stringify({
    root: matches[0]!.path,
    operation: request.operation,
    query: request.query,
    reference_cursor: request.reference_cursor,
    reference_generation: request.reference_generation,
    reference_offset: request.reference_offset,
    reference_limit: request.reference_limit,
    cargo_features: request.cargo_features,
    cargo_package_features: request.cargo_package_features,
    rust_cfg: request.rust_cfg,
    review: request.review,
    report: request.report,
    ...(request.operation.startsWith("review-")
      ? { review_state_key: reviewStateKey(capability, matches[0]!.path) }
      : {}),
    proposal: request.proposal,
    decision:
      request.decision === undefined
        ? undefined
        : {
            id: request.decision.id,
            action: request.decision.action,
            version: request.decision.version,
            idempotency_key: request.decision.idempotencyKey,
          },
    ...(request.operation === "references" ? { ephemeral_cursor_key: key } : {}),
  });
  const output = await new Promise<string>((resolve, reject) => {
    const maxResponseBytes =
      request.operation === "review-plan"
        ? 256 * 1024 * 1024
        : request.operation === "review-unit"
          ? 48 * 1024 * 1024
          : request.operation === "wip"
            ? 16 * 1024 * 1024
            : 2 * 1024 * 1024;
    const child = NodeChildProcess.spawn(worker, ["--ephemeral"], {
      env: workerEnv,
      stdio: "pipe",
      windowsHide: true,
    });
    const stdout: Buffer[] = [];
    const stderr: Buffer[] = [];
    let size = 0;
    let errorSize = 0;
    let settled = false;
    let escalation: ReturnType<typeof setTimeout> | undefined;
    child.once("exit", () => {
      if (escalation !== undefined) clearTimeout(escalation);
    });
    const timer = setTimeout(
      () => fail(new Error("Sandboxed code intelligence timed out.")),
      5 * 60_000,
    );
    const fail = (error: Error) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
      child.kill();
      if (
        HostProcess.Platform.defaultValue() !== "win32" &&
        child.pid !== undefined &&
        child.exitCode === null &&
        child.signalCode === null
      ) {
        escalation = setTimeout(() => {
          if (child.exitCode === null && child.signalCode === null) child.kill("SIGKILL");
        }, 1_000);
      }
      reject(error);
    };
    const onAbort = () => fail(new Error("Sandboxed code intelligence was interrupted."));
    signal?.addEventListener("abort", onAbort, { once: true });
    if (signal?.aborted) onAbort();
    child.on("error", fail);
    child.stdout.on("data", (chunk: Buffer) => {
      size += chunk.length;
      if (size > maxResponseBytes)
        return fail(new Error("Sandboxed code intelligence response was too large."));
      stdout.push(chunk);
    });
    child.stderr.on("data", (chunk: Buffer) => {
      errorSize += chunk.length;
      if (errorSize <= 4096) stderr.push(chunk);
    });
    child.stdin.on("error", fail);
    child.on("close", (code) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      signal?.removeEventListener("abort", onAbort);
      if (code !== 0)
        return reject(
          new Error(
            Buffer.concat(stderr).toString("utf8").trim() || "Sandboxed code intelligence failed.",
          ),
        );
      resolve(Buffer.concat(stdout).toString("utf8"));
    });
    child.stdin.end(payload);
  });
  const response: unknown = JSON.parse(output);
  if (!response || typeof response !== "object" || !("result" in response))
    throw new Error("Sandboxed code intelligence returned an invalid response.");
  return response.result;
}
