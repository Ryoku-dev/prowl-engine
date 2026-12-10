import { ThreadId } from "@hyakki/contracts";
import { describe, expect, it } from "vite-plus/test";

import { codexThreadRuntimeParams } from "./CodexAdapterV2.ts";

describe("Codex sandbox workspace bootstrap", () => {
  it("sends this thread's project and permitted extra folders to its shell", () => {
    const result = codexThreadRuntimeParams({
      threadId: ThreadId.make("thread:test"),
      prowlCapabilityPath: "/private/capability",
      prowlSandboxWorkerPath: "/app/prowl-engine",
      prowlSandboxWorkspacePath: "/private/workspace",
      mcpSession: undefined,
      runtimePolicy: {
        cwd: "/work/project",
        runtimeMode: "auto",
        interactionMode: "default",
        workspace: {
          folders: [{ name: "docs", path: "/work/docs", isGitRepository: false }],
          extraRoots: ["/work/docs"],
        },
      },
    });
    expect(result.config["shell_environment_policy.set.HYAKKI_PROWL_SANDBOX_REQUIRED"]).toBe("1");
    expect(result.config["shell_environment_policy.set.HYAKKI_PROWL_SANDBOX_WORKER"]).toBe(
      "/app/prowl-engine",
    );
    expect(result.config["shell_environment_policy.set.HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE"]).toBe(
      "/private/workspace",
    );
    expect(result.config["shell_environment_policy.set.HYAKKI_PROWL_RUN_CAPABILITY_FILE"]).toBe(
      "/private/capability",
    );
  });
  it("does not invent a project when the runtime has no workspace", () => {
    const result = codexThreadRuntimeParams({
      threadId: ThreadId.make("thread:test"),
      prowlSandboxWorkerPath: "/app/prowl-engine",
      mcpSession: undefined,
    });
    expect(result.config["shell_environment_policy.set.HYAKKI_PROWL_SANDBOX_REQUIRED"]).toBe("1");
    expect(
      result.config["shell_environment_policy.set.HYAKKI_PROWL_SANDBOX_WORKSPACE_FILE"],
    ).toBeUndefined();
  });
});
