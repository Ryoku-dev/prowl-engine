// @effect-diagnostics nodeBuiltinImport:off - runs an isolated fake compiler in a temporary tree.
import * as NodeChildProcess from "node:child_process";
import * as NodeFS from "node:fs";
import * as NodeOS from "node:os";
import * as NodePath from "node:path";
import { describe, expect, it } from "vite-plus/test";
import { buildWslDevProwlScript, wslDevProwlPath } from "./DesktopWslEnvironment.ts";

describe("WSL dev Prowl build", () => {
  it("builds in the selected tree, preserves identical files, and leaves the old worker on failure", () => {
    const temp = NodeFS.mkdtempSync(NodePath.join(NodeOS.tmpdir(), "hyakki-wsl-prowl-"));
    try {
      const root = NodePath.join(temp, "repo 'with spaces'");
      const tools = NodePath.join(temp, "tools");
      NodeFS.mkdirSync(NodePath.join(root, "packages/prowl-engine"), { recursive: true });
      NodeFS.mkdirSync(tools);
      NodeFS.writeFileSync(
        NodePath.join(tools, "go"),
        `#!/bin/sh\n[ "$1" != env ] || { printf amd64; exit 0; }\n[ "$BUILD_FAIL" != 1 ] || exit 1\n[ "$GOOS" = linux ] && [ "$GOARCH" = amd64 ] || exit 2\nwhile [ "$1" != -o ]; do shift; done\nprintf %s "$BUILD_CONTENT" > "$2"\nchmod +x "$2"\n`,
        { mode: 0o755 },
      );
      const target = wslDevProwlPath(root, "Ubuntu");
      const run = (content: string, fail = false) =>
        NodeChildProcess.spawnSync("bash", ["-c", buildWslDevProwlScript(root, "Ubuntu")], {
          env: {
            ...process.env,
            PATH: `${tools}:${process.env.PATH}`,
            BUILD_CONTENT: content,
            BUILD_FAIL: fail ? "1" : "0",
          },
          encoding: "utf8",
        });
      expect(run("old").status).toBe(0);
      const before = NodeFS.statSync(target);
      expect(run("old").status).toBe(0);
      expect(NodeFS.statSync(target).ino).toBe(before.ino);
      NodeFS.chmodSync(target, 0o644);
      expect(run("old").status).toBe(0);
      expect(NodeFS.statSync(target).mode & 0o111).not.toBe(0);
      expect(run("new", true).status).not.toBe(0);
      expect(NodeFS.readFileSync(target, "utf8")).toBe("old");
      expect(run("new").status).toBe(0);
      expect(NodeFS.readFileSync(target, "utf8")).toBe("new");
      expect(NodeFS.readdirSync(NodePath.dirname(target))).toEqual(["hyakki-prowl-engine"]);
      expect(wslDevProwlPath(root, "Debian")).not.toBe(target);
      expect(
        NodePath.basename(NodePath.dirname(wslDevProwlPath(root, "x".repeat(300)))).length,
      ).toBeLessThan(255);
    } finally {
      NodeFS.rmSync(temp, { recursive: true, force: true });
    }
  });
});
