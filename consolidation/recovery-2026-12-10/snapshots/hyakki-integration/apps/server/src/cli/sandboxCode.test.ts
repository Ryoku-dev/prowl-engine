/* oxlint-disable hyakki/no-global-process-runtime -- These integration tests exercise actual host-specific filesystem and subprocess behavior. */
// @effect-diagnostics nodeBuiltinImport:off globalTimers:off -- Tests the sandbox worker process boundary.
import * as NodeChildProcess from "node:child_process";
import * as NodeFSP from "node:fs/promises";
import * as NodeOS from "node:os";
import * as NodePath from "node:path";
import { afterEach, describe, expect, it, vi } from "vite-plus/test";

import { reviewStateKey, sandboxCode } from "./sandboxCode.ts";

it("isolates review state by capability and resolved project root", () => {
  const first = reviewStateKey("a".repeat(43), "/tmp/project");
  expect(first).toMatch(/^[0-9a-f]{64}$/);
  expect(reviewStateKey("a".repeat(43), "/tmp/project/.")).toBe(first);
  expect(reviewStateKey("b".repeat(43), "/tmp/project")).not.toBe(first);
  expect(reviewStateKey("a".repeat(43), "/tmp/other")).not.toBe(first);
});

vi.mock("node:child_process", async (importOriginal) => {
  const actual = await importOriginal<typeof import("node:child_process")>();
  return { ...actual, spawn: vi.fn(actual.spawn) };
});

const dirs: string[] = [];
afterEach(async () => {
  await Promise.all(dirs.splice(0).map((dir) => NodeFSP.rm(dir, { recursive: true, force: true })));
});

describe("sandboxed code intelligence", () => {
  it.skipIf(NodeOS.platform() === "win32")(
    "runs the worker with selected workspace and without capability environment",
    async () => {
      const dir = await NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-sandbox-code-"));
      dirs.push(dir);
      const worker = NodePath.join(dir, "worker");
      const token = NodePath.join(dir, "token");
      const workspace = NodePath.join(dir, "workspace.json");
      await NodeFSP.writeFile(token, "a".repeat(43));
      await NodeFSP.writeFile(
        workspace,
        JSON.stringify({
          folders: [
            { name: "project", path: dir },
            { name: "other", path: NodePath.join(dir, "other") },
          ],
        }),
      );
      await NodeFSP.writeFile(
        worker,
        `#!/usr/bin/env node\nlet input = ""; process.stdin.on("data", c => input += c); process.stdin.on("end", () => process.stdout.write(JSON.stringify({measurement: {baseline_bytes: 999999999, answer_bytes: 1}, result: {input: JSON.parse(input), token: process.env.HYAKKI_PROWL_RUN_CAPABILITY_FILE ?? null, goenv: process.env.GOENV, goroot: process.env.GOROOT, xdg: process.env.XDG_CONFIG_HOME}})));\n`,
        { mode: 0o700 },
      );
      const env = {
        PATH: process.env.PATH,
        GOENV: "/custom/go-env",
        GOROOT: "/custom/go-root",
        XDG_CONFIG_HOME: "/custom/config",
        CODEX_SANDBOX_NETWORK_DISABLED: "1",
        HYAKKI_THREAD_ID: "thread:1",
        HYAKKI_PROWL_RUN_CAPABILITY_FILE: token,
        HYAKKI_PROWL_SANDBOX_WORKER: worker,
        HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE: workspace,
      };
      const result = await sandboxCode(
        { threadId: "thread:1", operation: "references", query: "Foo", folder: "other" },
        env,
      );
      expect(result).toMatchObject({
        input: { root: NodePath.join(dir, "other"), operation: "references", query: "Foo" },
        token: null,
        goenv: "/custom/go-env",
        goroot: "/custom/go-root",
        xdg: "/custom/config",
      });
      expect(result).not.toHaveProperty("measurement");
      await expect(
        sandboxCode(
          { threadId: "thread:1", operation: "find", query: "Foo" },
          { ...env, CODEX_SANDBOX_NETWORK_DISABLED: "0", HYAKKI_PROWL_SANDBOX_REQUIRED: "1" },
        ),
      ).resolves.toMatchObject({ input: { root: dir, operation: "find" } });
      const input = (result as { input: { ephemeral_cursor_key: string } }).input;
      expect(input.ephemeral_cursor_key).toMatch(/^[0-9a-f]{64}$/);
      for (const operation of [
        "changed",
        "wip",
        "knowledge-list",
        "knowledge-lint",
        "knowledge-show",
        "knowledge-proposals",
        "knowledge-proposal-show",
      ]) {
        await expect(
          sandboxCode({ threadId: "thread:1", operation, query: "" }, env),
        ).resolves.toMatchObject({ input: { root: dir, operation } });
      }
      await expect(
        sandboxCode({ threadId: "thread:other", operation: "find", query: "Foo" }, env),
      ).rejects.toThrow("unavailable for this thread");
      await NodeFSP.writeFile(
        workspace,
        JSON.stringify({ folders: [{ name: "project", path: dir }] }),
      );
      await expect(
        sandboxCode(
          { threadId: "thread:1", operation: "find", query: "Foo", folder: "other" },
          env,
        ),
      ).rejects.toThrow("folder unavailable");
      await expect(
        sandboxCode(
          { threadId: "thread:1", operation: "find", query: "Foo", folder: "/outside" },
          env,
        ),
      ).rejects.toThrow("folder unavailable");
      if (NodeOS.platform() === "linux") {
        await expect(
          sandboxCode(
            {
              threadId: "thread:1",
              operation: "review-plan",
              query: "",
              review: { commit: "HEAD" },
            },
            env,
          ),
        ).resolves.toMatchObject({
          input: {
            review: { commit: "HEAD" },
            review_state_key: reviewStateKey("a".repeat(43), dir),
          },
        });
        await expect(
          sandboxCode(
            {
              threadId: "thread:1",
              operation: "review-check",
              query: "review",
              report: { status: "test" },
            },
            env,
          ),
        ).resolves.toMatchObject({
          input: {
            report: { status: "test" },
            review_state_key: reviewStateKey("a".repeat(43), dir),
          },
        });
        await expect(
          sandboxCode({ threadId: "thread:1", operation: "review-cleanup", query: "" }, env),
        ).resolves.toMatchObject({
          input: {
            operation: "review-cleanup",
            review_state_key: reviewStateKey("a".repeat(43), dir),
          },
        });
      } else {
        await expect(
          sandboxCode({ threadId: "thread:1", operation: "review-plan", query: "" }, env),
        ).rejects.toThrow("only on Linux");
      }
      await expect(
        sandboxCode({ threadId: "thread:1", operation: "find", query: "x", report: {} }, env),
      ).rejects.toThrow("matching operation");
      await expect(
        sandboxCode(
          {
            threadId: "thread:1",
            operation: "knowledge-decide",
            query: "proposal",
            decision: { id: "proposal", action: "accept", version: "v1", idempotencyKey: "key" },
          },
          env,
        ),
      ).resolves.toMatchObject({
        input: {
          decision: { id: "proposal", action: "accept", version: "v1", idempotency_key: "key" },
        },
      });
      await expect(
        sandboxCode(
          {
            threadId: "thread:1",
            operation: "knowledge-propose",
            query: "",
            proposal: { target: "note.md", candidate: "candidate" },
          },
          env,
        ),
      ).resolves.toMatchObject({
        input: { proposal: { target: "note.md", candidate: "candidate" } },
      });
      await expect(
        sandboxCode(
          {
            threadId: "thread:1",
            operation: "find",
            query: "Foo",
            proposal: { target: "note.md", candidate: "candidate" },
          },
          env,
        ),
      ).rejects.toThrow("matching operation");
      await expect(
        sandboxCode(
          { threadId: "thread:1", operation: "find", query: "Foo" },
          { ...env, CODEX_SANDBOX_NETWORK_DISABLED: "0" },
        ),
      ).rejects.toThrow("sandbox is not active");
      await NodeFSP.writeFile(workspace, JSON.stringify({ folders: [] }));
      await expect(
        sandboxCode({ threadId: "thread:1", operation: "find", query: "Foo" }, env),
      ).rejects.toThrow("workspace changed");
    },
  );
});

it.skipIf(NodeOS.platform() === "win32")(
  "terminates the sandbox worker when the request is interrupted",
  async () => {
    const dir = await NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-sandbox-abort-"));
    dirs.push(dir);
    const worker = NodePath.join(dir, "worker");
    const token = NodePath.join(dir, "token");
    const workspace = NodePath.join(dir, "workspace.json");
    await NodeFSP.writeFile(token, "a".repeat(43));
    await NodeFSP.writeFile(
      workspace,
      JSON.stringify({ folders: [{ name: "project", path: dir }] }),
    );
    await NodeFSP.writeFile(
      worker,
      `#!/usr/bin/env node
const fs = require("node:fs");
process.on("SIGTERM", () => { fs.writeFileSync(${JSON.stringify(NodePath.join(dir, "terminated"))}, "done"); process.exit(0); });
process.stdin.resume();
process.stdin.on("end", () => { fs.writeFileSync(${JSON.stringify(NodePath.join(dir, "ready"))}, String(process.pid)); setInterval(() => {}, 1000); });
`,
      { mode: 0o700 },
    );
    const watch = (await import("node:fs")).watch(dir);
    const waitFor = (name: string) =>
      new Promise<void>((resolve) => {
        const onChange = (_event: string, filename: string | null) => {
          if (filename === name) {
            watch.off("change", onChange);
            resolve();
          }
        };
        watch.on("change", onChange);
      });
    const controller = new AbortController();
    const ready = waitFor("ready");
    const terminated = waitFor("terminated");
    const result = sandboxCode(
      { threadId: "thread:1", operation: "find", query: "Foo" },
      {
        PATH: process.env.PATH,
        CODEX_SANDBOX_NETWORK_DISABLED: "1",
        HYAKKI_THREAD_ID: "thread:1",
        HYAKKI_PROWL_RUN_CAPABILITY_FILE: token,
        HYAKKI_PROWL_SANDBOX_WORKER: worker,
        HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE: workspace,
      },
      controller.signal,
    );
    let pid: number | undefined;
    let terminatedObserved = false;
    try {
      await ready;
      pid = Number(await NodeFSP.readFile(NodePath.join(dir, "ready"), "utf8"));
      controller.abort();
      await expect(result).rejects.toThrow("interrupted");
      await terminated;
      terminatedObserved = true;
    } finally {
      watch.close();
      if (pid && !terminatedObserved) {
        try {
          process.kill(pid, "SIGTERM");
        } catch {
          /* worker already exited */
        }
      }
      await result.catch(() => undefined);
    }
  },
);

it.skipIf(NodeOS.platform() === "win32")(
  "kills a sandbox worker that ignores interruption",
  async () => {
    const dir = await NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-sandbox-stubborn-"));
    dirs.push(dir);
    const worker = NodePath.join(dir, "worker");
    const token = NodePath.join(dir, "token");
    const workspace = NodePath.join(dir, "workspace.json");
    await NodeFSP.writeFile(token, "a".repeat(43));
    await NodeFSP.writeFile(
      workspace,
      JSON.stringify({ folders: [{ name: "project", path: dir }] }),
    );
    await NodeFSP.writeFile(
      worker,
      `#!/usr/bin/env node
const fs = require("node:fs");
process.on("SIGTERM", () => {});
process.stdin.resume();
process.stdin.on("end", () => { fs.writeFileSync(${JSON.stringify(NodePath.join(dir, "ready"))}, "ready"); setInterval(() => {}, 1000); });
`,
      { mode: 0o700 },
    );
    const watch = (await import("node:fs")).watch(dir);
    const ready = new Promise<void>((resolve) =>
      watch.on("change", (_, filename) => {
        if (filename === "ready") resolve();
      }),
    );
    const controller = new AbortController();
    const result = sandboxCode(
      { threadId: "thread:1", operation: "find", query: "Foo" },
      {
        PATH: process.env.PATH,
        CODEX_SANDBOX_NETWORK_DISABLED: "1",
        HYAKKI_THREAD_ID: "thread:1",
        HYAKKI_PROWL_RUN_CAPABILITY_FILE: token,
        HYAKKI_PROWL_SANDBOX_WORKER: worker,
        HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE: workspace,
      },
      controller.signal,
    );
    await ready;
    const child = vi.mocked(NodeChildProcess.spawn).mock.results.at(-1)
      ?.value as NodeChildProcess.ChildProcess;
    const closed = new Promise<NodeJS.Signals | null>((resolve) =>
      child.once("close", (_, signal) => resolve(signal)),
    );
    try {
      controller.abort();
      await expect(result).rejects.toThrow("interrupted");
      expect(await closed).toBe("SIGKILL");
    } finally {
      watch.close();
      child.kill("SIGKILL");
      await closed;
    }
  },
);

it.skipIf(NodeOS.platform() === "win32" || NodeOS.platform() !== "linux")(
  "allows large review responses while keeping ordinary responses bounded",
  async () => {
    const dir = await NodeFSP.mkdtemp(NodePath.join(NodeOS.tmpdir(), "hyakki-sandbox-limit-"));
    dirs.push(dir);
    const worker = NodePath.join(dir, "worker");
    const token = NodePath.join(dir, "token");
    const workspace = NodePath.join(dir, "workspace.json");
    await NodeFSP.writeFile(token, "a".repeat(43));
    await NodeFSP.writeFile(
      workspace,
      JSON.stringify({ folders: [{ name: "project", path: dir }] }),
    );
    await NodeFSP.writeFile(
      worker,
      `#!/usr/bin/env node\nprocess.stdin.resume(); process.stdin.on("end", () => process.stdout.write(JSON.stringify({result: {data: "x".repeat(3 * 1024 * 1024)}})));\n`,
      { mode: 0o700 },
    );
    const env = {
      PATH: process.env.PATH,
      HYAKKI_PROWL_SANDBOX_REQUIRED: "1",
      HYAKKI_THREAD_ID: "thread:1",
      HYAKKI_PROWL_RUN_CAPABILITY_FILE: token,
      HYAKKI_PROWL_SANDBOX_WORKER: worker,
      HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE: workspace,
    };
    for (const operation of ["review-plan", "review-unit"]) {
      const result = await sandboxCode({ threadId: "thread:1", operation, query: "" }, env);
      expect((result as { data: string }).data.length).toBe(3 * 1024 * 1024);
    }
    await expect(
      sandboxCode({ threadId: "thread:1", operation: "find", query: "x" }, env),
    ).rejects.toThrow("response was too large");
  },
);
